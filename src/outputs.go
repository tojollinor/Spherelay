package main

import (
	"context"
	"fmt"
	"image"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Output struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Layout              string   `json:"layout"`
	ViewIDs             []string `json:"viewIds"`
	Width               int      `json:"width"`
	Height              int      `json:"height"`
	FPS                 int      `json:"fps"`
	Go1984Compatibility bool     `json:"go1984Compatibility"`
	Enabled             bool     `json:"enabled"`
	Paused              bool     `json:"paused"`
}

type layoutTile struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Coordinates use a 12×12 grid, divisible by both two and three.
var outputLayouts = map[string][]layoutTile{
	"full":       {{0, 0, 12, 12}},
	"columns":    {{0, 0, 6, 12}, {6, 0, 6, 12}},
	"rows":       {{0, 0, 12, 6}, {0, 6, 12, 6}},
	"left-two":   {{0, 0, 8, 12}, {8, 0, 4, 6}, {8, 6, 4, 6}},
	"top-two":    {{0, 0, 12, 8}, {0, 8, 6, 4}, {6, 8, 6, 4}},
	"three-wide": {{0, 0, 4, 12}, {4, 0, 4, 12}, {8, 0, 4, 12}},
	"grid":       {{0, 0, 6, 6}, {6, 0, 6, 6}, {0, 6, 6, 6}, {6, 6, 6, 6}},
	"left-three": {{0, 0, 8, 12}, {8, 0, 4, 4}, {8, 4, 4, 4}, {8, 8, 4, 4}},
}

var outputIDPattern = regexp.MustCompile(`^(out|view)-[A-Za-z0-9_-]{1,43}$`)

func (t layoutTile) pixels(width, height int) image.Rectangle {
	return image.Rect(
		width*t.X/24*2, height*t.Y/24*2,
		width*(t.X+t.W)/24*2, height*(t.Y+t.H)/24*2,
	)
}

func validOutput(output Output, views []Stream) bool {
	tiles := outputLayouts[output.Layout]
	if len(tiles) == 0 || len(tiles) != len(output.ViewIDs) ||
		strings.TrimSpace(output.Name) == "" || len(output.Name) > 80 ||
		output.Width < 320 || output.Width > 3840 || output.Width%2 != 0 ||
		output.Height < 240 || output.Height > 2160 || output.Height%2 != 0 ||
		output.FPS < 1 || output.FPS > 30 {
		return false
	}
	for _, id := range output.ViewIDs {
		if !slices.ContainsFunc(views, func(view Stream) bool { return view.ID == id }) {
			return false
		}
	}
	return true
}

func (s *Server) outputUsesViewLocked(id string) bool {
	for _, output := range s.store.Outputs {
		if slices.Contains(output.ViewIDs, id) {
			return true
		}
	}
	return false
}

func (s *Server) outputIndexLocked(id string) int {
	return slices.IndexFunc(s.store.Outputs, func(output Output) bool { return output.ID == id })
}

func (s *Server) outputAPI(w http.ResponseWriter, r *http.Request) {
	var output Output
	if !readReq(w, r, &output) || !s.beginStreamRestart(w) {
		return
	}
	defer s.endStreamRestart()
	deleting := r.Method == http.MethodDelete
	s.mu.Lock()
	index := s.outputIndexLocked(output.ID)
	legacyIndex := -1
	if !deleting && index < 0 && strings.HasPrefix(output.ID, "view-") && outputIDPattern.MatchString(output.ID) {
		legacyIndex = slices.IndexFunc(s.store.Streams, func(view Stream) bool { return view.ID == output.ID && !view.ViewOnly })
	}
	if (deleting || output.ID != "") && index < 0 && legacyIndex < 0 {
		s.mu.Unlock()
		bad(w, 404, "Ausgabestream nicht gefunden")
		return
	}
	previous := slices.Clone(s.store.Outputs)
	var legacy Stream
	var restartCamera, restartSiblings bool
	if deleting {
		s.store.Outputs = slices.Delete(s.store.Outputs, index, index+1)
	} else {
		output.Name = strings.TrimSpace(output.Name)
		if !validOutput(output, s.store.Streams) {
			s.mu.Unlock()
			bad(w, 400, "Bitte gültige Ausgabeparameter einstellen und alle Felder belegen.")
			return
		}
		if legacyIndex >= 0 {
			legacy = s.store.Streams[legacyIndex]
			output.Enabled, output.Paused = legacy.Enabled, true
			if process := s.processes[legacy.CameraID]; process != nil {
				restartCamera = slices.ContainsFunc(process.Streams, func(view Stream) bool { return view.ID == output.ID })
				output.Paused = legacy.Paused || !restartCamera
			}
			for _, camera := range s.store.Cameras {
				if camera.ID == legacy.CameraID && camera.AutoStart {
					output.Paused = legacy.Paused
					break
				}
			}
			s.store.Streams[legacyIndex].ViewOnly = true
			restartSiblings = restartCamera && s.hasActiveViewsLocked(legacy.CameraID)
			s.store.Outputs = append(s.store.Outputs, output)
		} else if index < 0 {
			output.ID = "out-" + token(8)
			output.Enabled = true
			s.store.Outputs = append(s.store.Outputs, output)
		} else {
			output.Enabled = previous[index].Enabled
			output.Paused = previous[index].Paused
			s.store.Outputs[index] = output
		}
	}
	err := s.saveLocked()
	if err != nil {
		s.store.Outputs = previous
		if legacyIndex >= 0 {
			s.store.Streams[legacyIndex] = legacy
		}
	}
	running := s.processes[output.ID] != nil
	s.mu.Unlock()
	if err != nil {
		bad(w, 500, "Ausgabestream konnte nicht gespeichert werden.")
		return
	}
	if restartCamera {
		err = waitRestartProcess(s.stopPipeline(legacy.CameraID))
		if err == nil && restartSiblings {
			_, err = s.startCamera(legacy.CameraID)
		}
	}
	if err == nil && (deleting || output.Paused || !output.Enabled) {
		if err := waitRestartProcess(s.stopPipeline(output.ID)); err != nil {
			writeJSON(w, 200, map[string]any{"id": output.ID, "startError": err.Error()})
			return
		}
	} else if err == nil && !running {
		err = s.startOutput(output.ID)
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	writeJSON(w, 200, map[string]any{"id": output.ID, "restartRequired": !deleting && running && output.Enabled && !output.Paused, "startError": message})
}

func (s *Server) outputRenameAPI(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !readReq(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 80 {
		bad(w, 400, "Bitte einen Streamnamen mit höchstens 80 Zeichen eingeben.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if index := s.outputIndexLocked(input.ID); index >= 0 {
		output := &s.store.Outputs[index]
		previous := output.Name
		output.Name = name
		if err := s.saveLocked(); err != nil {
			output.Name = previous
			bad(w, 500, "Streamname konnte nicht gespeichert werden.")
			return
		}
		writeJSON(w, 200, map[string]any{"id": output.ID})
		return
	}
	for index := range s.store.Streams {
		view := &s.store.Streams[index]
		if view.ID != input.ID || view.ViewOnly {
			continue
		}
		previous := view.Name
		view.Name = name
		if err := s.saveLocked(); err != nil {
			view.Name = previous
			bad(w, 500, "Streamname konnte nicht gespeichert werden.")
			return
		}
		writeJSON(w, 200, map[string]any{"id": view.ID, "cameraId": view.CameraID,
			"restartRequired": previous != name && s.processes[view.CameraID] != nil,
			"restartOutputs":  s.pendingOutputsLocked(view.CameraID, view.ID)})
		return
	}
	bad(w, 404, "Ausgabestream nicht gefunden.")
}

func (s *Server) outputControlAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Action  string `json:"action"`
		Enabled bool   `json:"enabled"`
	}
	if !readReq(w, r, &in) || !s.beginStreamRestart(w) {
		return
	}
	defer s.endStreamRestart()
	s.mu.Lock()
	index := s.outputIndexLocked(in.ID)
	if index < 0 {
		s.mu.Unlock()
		bad(w, 404, "Ausgabestream nicht gefunden")
		return
	}
	previous := s.store.Outputs[index]
	output := previous
	switch in.Action {
	case "enable":
		output.Enabled = in.Enabled
	case "stop":
		output.Paused = true
	case "start", "restart":
		if !output.Enabled {
			s.mu.Unlock()
			bad(w, 409, "Bitte den Ausgabestream zuerst aktivieren.")
			return
		}
		output.Paused = false
	default:
		s.mu.Unlock()
		bad(w, 400, "Unbekannte Streamaktion")
		return
	}
	s.store.Outputs[index] = output
	err := s.saveLocked()
	if err != nil {
		s.store.Outputs[index] = previous
	}
	s.mu.Unlock()
	if err != nil {
		bad(w, 500, "Streamstatus konnte nicht gespeichert werden.")
		return
	}
	if in.Action == "restart" || !output.Enabled || output.Paused {
		if err := waitRestartProcess(s.stopPipeline(in.ID)); err != nil {
			bad(w, 504, err.Error())
			return
		}
	}
	if output.Enabled && !output.Paused {
		if err := s.startOutput(in.ID); err != nil {
			bad(w, 412, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superviseOutputs() {
	s.mu.Lock()
	if s.updating || s.shuttingDown {
		s.mu.Unlock()
		return
	}
	var ids []string
	for _, output := range s.store.Outputs {
		if output.Enabled && !output.Paused && s.processes[output.ID] == nil {
			ids = append(ids, output.ID)
		}
	}
	if len(ids) == 0 {
		s.mu.Unlock()
		return
	}
	s.updating = true
	s.mu.Unlock()
	defer s.endStreamRestart()
	for _, id := range ids {
		if err := s.startOutput(id); err != nil {
			s.recordDiagnostic(diagnosticEvent{Component: "ffmpeg", Level: "warn", Stream: id, Message: err.Error()})
		}
	}
}

func (s *Server) outputSourcesLocked(output Output) []outputSource {
	sources := make([]outputSource, len(output.ViewIDs))
	for i, id := range output.ViewIDs {
		for _, view := range s.store.Streams {
			if view.ID != id {
				continue
			}
			sources[i].view = view
			for _, camera := range s.store.Cameras {
				if camera.ID == view.CameraID {
					sources[i].camera = camera
					break
				}
			}
			break
		}
	}
	return sources
}

func (s *Server) outputRestartPendingLocked(output Output) bool {
	p := s.processes[output.ID]
	if p == nil || p.Output == nil {
		return false
	}
	output.Name = p.Output.config.Name
	return !reflect.DeepEqual(p.Output.config, output) ||
		!reflect.DeepEqual(p.Output.sources, s.outputSourcesLocked(output)) ||
		p.LogLevel != configuredLogLevel(s.store.LogLevels.FFmpeg)
}

func (s *Server) pendingOutputsLocked(cameraID, viewID string) []string {
	var ids []string
	for _, output := range s.store.Outputs {
		if slices.ContainsFunc(s.outputSourcesLocked(output), func(source outputSource) bool {
			return source.camera.ID == cameraID && (viewID == "" || source.view.ID == viewID)
		}) && s.outputRestartPendingLocked(output) {
			ids = append(ids, output.ID)
		}
	}
	return ids
}

func (s *Server) startOutput(id string) error {
	s.mu.Lock()
	index := s.outputIndexLocked(id)
	if index < 0 || s.shuttingDown {
		s.mu.Unlock()
		return context.Canceled
	}
	output := s.store.Outputs[index]
	if !output.Enabled || output.Paused || s.processes[id] != nil {
		s.mu.Unlock()
		return nil
	}
	valid := validOutput(output, s.store.Streams)
	sources := s.outputSourcesLocked(output)
	level := configuredLogLevel(s.store.LogLevels.FFmpeg)
	s.mu.Unlock()
	if !outputIDPattern.MatchString(id) || !valid {
		return fmt.Errorf("Ungültige Ausgabestream-Konfiguration")
	}
	if !fileExists(s.ffmpegPath()) {
		return fmt.Errorf("FFmpeg fehlt")
	}
	if err := s.ensureMedia(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	pipeline := &outputPipeline{config: output, sources: sources}
	p := &Process{Since: time.Now(), Done: make(chan struct{}), Cancel: cancel, Output: pipeline, LogLevel: level}
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		cancel()
		return context.Canceled
	}
	s.processes[id] = p
	s.mu.Unlock()
	go func() {
		defer close(p.Done)
		err := s.runOutput(ctx, pipeline, level)
		cancel()
		s.mu.Lock()
		if s.processes[id] == p {
			delete(s.processes, id)
		}
		s.mu.Unlock()
		if err != nil {
			s.recordDiagnostic(diagnosticEvent{Component: "ffmpeg", Level: "warn", Stream: id, Message: err.Error()})
		}
	}()
	return nil
}
