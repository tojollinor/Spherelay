package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestOutputLayoutsCoverEvenVideoFrame(t *testing.T) {
	const width, height = 322, 242
	for name, tiles := range outputLayouts {
		t.Run(name, func(t *testing.T) {
			var covered int
			var rectangles []image.Rectangle
			for _, tile := range tiles {
				rect := tile.pixels(width, height)
				if rect.Empty() || !rect.In(image.Rect(0, 0, width, height)) ||
					rect.Min.X%2 != 0 || rect.Min.Y%2 != 0 || rect.Dx()%2 != 0 || rect.Dy()%2 != 0 {
					t.Fatalf("invalid YUV420p tile: %v", rect)
				}
				for _, other := range rectangles {
					if rect.Overlaps(other) {
						t.Fatalf("tiles overlap: %v and %v", rect, other)
					}
				}
				covered += rect.Dx() * rect.Dy()
				rectangles = append(rectangles, rect)
			}
			if covered != width*height {
				t.Fatalf("layout covers %d of %d pixels", covered, width*height)
			}
		})
	}
}

func TestOutputTileCopyPreservesOtherTilesAndChroma(t *testing.T) {
	dst := bytes.Repeat([]byte{1}, 8*4*3/2)
	source := append(bytes.Repeat([]byte{24}, 16), []byte{64, 64, 64, 64, 192, 192, 192, 192}...)
	copyYUVTile(dst, 8, 4, source, image.Rect(4, 0, 8, 4))
	for row := range 4 {
		if got := dst[row*8 : (row+1)*8]; !bytes.Equal(got, []byte{1, 1, 1, 1, 24, 24, 24, 24}) {
			t.Fatalf("luma row %d: %v", row, got)
		}
	}
	if got := dst[32:]; !bytes.Equal(got, []byte{1, 1, 64, 64, 1, 1, 64, 64, 1, 1, 192, 192, 1, 1, 192, 192}) {
		t.Fatalf("chroma planes: %v", got)
	}
}

func TestFFmpegOutputFeedLayouts(t *testing.T) {
	ffmpeg := os.Getenv("SPHERELAY_TEST_FFMPEG")
	if ffmpeg == "" {
		t.Skip("set SPHERELAY_TEST_FFMPEG to exercise the composite video filters")
	}
	const width, height = 322, 242
	for name, tiles := range outputLayouts {
		t.Run(name, func(t *testing.T) {
			pipe := &outputPipeline{config: Output{Layout: name, Width: width, Height: height}}
			for i := range tiles {
				camera := Camera{ID: "camera-a", Projection: "equirect"}
				if i == 1 || (i == 2 && len(tiles) == 3) {
					camera = Camera{ID: "camera-b", Projection: "fisheye"}
				}
				view := Stream{Width: 640, Height: 480, FOV: 75, FPS: 10, Yaw: float64(i * 10), OSD: &OSDConfig{}}
				pipe.sources = append(pipe.sources, outputSource{view, camera})
			}
			for _, feed := range outputFeeds(pipe) {
				args := outputFeedArgs("unused", feed, pipelineOptions{}, 10)
				first, last := slices.Index(args, "-rtsp_transport"), slices.Index(args, "-filter_complex")
				args = slices.Replace(args, first, last, "-f", "lavfi", "-i", "testsrc2=size=640x480:rate=10")
				args = slices.Insert(args, len(args)-1, "-frames:v", "1")
				frame, err := backgroundCommand(ffmpeg, args...).Output()
				if err != nil {
					t.Fatalf("FFmpeg: %v", err)
				}
				if want := feed.bounds.Dx() * feed.bounds.Dy() * 3 / 2; len(frame) != want {
					t.Fatalf("got %d bytes, want %d for %v", len(frame), want, feed.bounds)
				}
			}
		})
	}
}

func TestOutputCreationIsExplicitAndPreservesLegacyPaths(t *testing.T) {
	s, err := newServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.store.Cameras = []Camera{{ID: "cam-one", Projection: "equirect", AutoStart: true}}
	legacy := Stream{ID: "view-legacy", CameraID: "cam-one", Name: "Existing", Enabled: true}
	s.store.Streams = []Stream{legacy}

	request := func(handler http.HandlerFunc, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		handler(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	const view = `{"id":"view-new","cameraId":"cam-one","enabled":true,"name":"New","yaw":0,"pitch":0,"fov":80,"width":640,"height":480,"fps":10}`
	request(s.streamSave, "POST", "/api/streams", view, 200)
	if !s.store.Streams[1].ViewOnly || len(s.store.Outputs) != 0 {
		t.Fatalf("saving a view also created an output: %+v", s.store)
	}
	statuses := s.collectStreamStatuses(context.Background())
	if len(statuses) != 1 || statuses[0].ID != legacy.ID {
		t.Fatalf("legacy path changed or new view published: %+v", statuses)
	}
	request(s.outputAPI, "POST", "/api/outputs", `{"name":"Bad","layout":"full","viewIds":["missing"],"width":640,"height":480,"fps":15,"paused":true}`, 400)
	request(s.outputAPI, "POST", "/api/outputs", `{"name":"Wall","layout":"columns","viewIds":["view-legacy","view-new"],"width":640,"height":480,"fps":15,"paused":true}`, 200)
	output := s.store.Outputs[0]
	if !outputIDPattern.MatchString(output.ID) || !output.Paused || !output.Enabled || s.processes[output.ID] != nil {
		t.Fatalf("stream should be saved without starting: %+v", output)
	}
	s.processes[output.ID] = &Process{LogLevel: "warn", Output: &outputPipeline{config: output, sources: s.outputSourcesLocked(output)}}
	request(s.outputRenameAPI, "POST", "/api/outputs/rename", fmt.Sprintf(`{"id":%q,"name":"Renamed wall"}`, output.ID), 200)
	if current := s.store.Outputs[0]; current.Name != "Renamed wall" || current.ID != output.ID || s.outputRestartPendingLocked(current) {
		t.Fatalf("renaming changed the stream address or requires a restart: %+v", current)
	}
	delete(s.processes, output.ID)
	request(s.outputRenameAPI, "POST", "/api/outputs/rename", `{"id":"view-new","name":"View only"}`, 404)
	request(s.outputRenameAPI, "POST", "/api/outputs/rename", `{"id":"view-legacy","name":"Renamed legacy"}`, 200)
	request(s.streamDelete, "DELETE", "/api/streams/view-new", "", 409)
	request(s.cameraDelete, "DELETE", "/api/cameras/cam-one", "", 409)
	backup := request(s.configurationBackupAPI, "GET", "/api/config/backup", "", 200)
	var saved configurationBackup
	if err := json.Unmarshal(backup.Body.Bytes(), &saved); err != nil || len(saved.Outputs) != 1 || saved.Outputs[0].ID != output.ID {
		t.Fatalf("missing output in backup: %s", backup.Body)
	}
	request(s.outputAPI, "DELETE", "/api/outputs", fmt.Sprintf(`{"id":%q}`, output.ID), 200)
	s.store.Cameras[0].AutoStart = false
	request(s.outputAPI, "POST", "/api/outputs", `{"id":"view-legacy","name":"Existing","layout":"columns","viewIds":["view-legacy","view-new"],"width":640,"height":480,"fps":15}`, 200)
	converted := s.store.Outputs[0]
	if converted.ID != legacy.ID || !converted.Paused || !s.store.Streams[0].ViewOnly {
		t.Fatalf("conversion changed the address or started a stopped stream: %+v", converted)
	}
	if statuses := s.collectStreamStatuses(context.Background()); len(statuses) != 1 || statuses[0].ID != legacy.ID {
		t.Fatalf("conversion created duplicate stream status: %+v", statuses)
	}
	request(s.outputAPI, "DELETE", "/api/outputs", fmt.Sprintf(`{"id":%q}`, converted.ID), 200)
	request(s.streamDelete, "DELETE", "/api/streams/view-new", "", 200)
}
