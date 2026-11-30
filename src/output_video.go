package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type outputSource struct {
	view   Stream
	camera Camera
}

type outputPipeline struct {
	config  Output
	sources []outputSource
	offline atomic.Int32
}

type outputTile struct {
	rect image.Rectangle
	view Stream
}

type outputFeed struct {
	camera Camera
	tiles  []outputTile
	bounds image.Rectangle
	mu     sync.Mutex
	frame  []byte
	seen   time.Time
}

func outputFeeds(pipeline *outputPipeline) []*outputFeed {
	var feeds []*outputFeed
	byCamera := make(map[string]*outputFeed)
	for i, layout := range outputLayouts[pipeline.config.Layout] {
		rect := layout.pixels(pipeline.config.Width, pipeline.config.Height)
		source := pipeline.sources[i]
		feed := byCamera[source.camera.ID]
		if feed == nil {
			feed = &outputFeed{camera: source.camera}
			byCamera[source.camera.ID] = feed
			feeds = append(feeds, feed)
		}
		feed.tiles = append(feed.tiles, outputTile{rect: rect, view: source.view})
		feed.bounds = feed.bounds.Union(rect)
	}
	return feeds
}

func (s *Server) runOutput(ctx context.Context, pipeline *outputPipeline, level string) error {
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	output := pipeline.config
	if level == "warn" {
		level = "warning"
	}
	args := []string{"-hide_banner", "-nostats", "-loglevel", level, "-nostdin", "-f", "rawvideo",
		"-pixel_format", "yuv420p", "-video_size", fmt.Sprintf("%dx%d", output.Width, output.Height),
		"-framerate", strconv.Itoa(output.FPS), "-i", "pipe:0"}
	cmd := backgroundCommandContext(ctx, s.ffmpegPath(), append(args, rtspEncoderArgs(output.ID, output.FPS, output.Go1984Compatibility)...)...)
	input, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("FFmpeg-Eingabe konnte nicht geöffnet werden: %w", err)
	}
	log := &componentLogWriter{file: io.Discard, event: func(line string) {
		s.recordDiagnostic(diagnosticEvent{Component: "ffmpeg", Level: "info", Stream: output.ID, Message: line})
	}}
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		input.Close()
		return fmt.Errorf("Ausgabe-Encoder konnte nicht gestartet werden: %w", err)
	}
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	fallback := make([]byte, output.Width*output.Height*3/2)
	feeds := outputFeeds(pipeline)
	for _, feed := range feeds {
		for _, tile := range feed.tiles {
			drawOfflineTile(fallback, output.Width, output.Height, tile.rect)
		}
		feed.frame = make([]byte, feed.bounds.Dx()*feed.bounds.Dy()*3/2)
		workers.Add(1)
		go func() {
			defer workers.Done()
			s.runOutputFeed(ctx, output, feed)
		}()
	}
	frame := make([]byte, len(fallback))
	ticker := time.NewTicker(time.Second / time.Duration(output.FPS))
	defer ticker.Stop()
	timeout := time.AfterFunc(8*time.Second, cancel)
	defer timeout.Stop()
	for {
		copy(frame, fallback)
		offline := int32(0)
		for _, feed := range feeds {
			feed.mu.Lock()
			if !feed.seen.IsZero() && time.Since(feed.seen) <= 3*time.Second {
				for _, tile := range feed.tiles {
					copyYUVRegion(frame, image.Pt(output.Width, output.Height), tile.rect.Min, feed.frame,
						feed.bounds.Size(), tile.rect.Sub(feed.bounds.Min))
				}
			} else {
				offline += int32(len(feed.tiles))
			}
			feed.mu.Unlock()
		}
		pipeline.offline.Store(offline)
		if _, err = input.Write(frame); err != nil {
			break
		}
		timeout.Reset(8 * time.Second)
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
		if ctx.Err() != nil {
			break
		}
	}
	_ = input.Close()
	_ = cmd.Wait()
	_ = log.flush()
	if parent.Err() == nil {
		return fmt.Errorf("Ausgabe-Encoder wurde beendet. Details unter Diagnose.")
	}
	return nil
}

func (s *Server) runOutputFeed(ctx context.Context, output Output, feed *outputFeed) {
	address, err := unprotectSecret(feed.camera.Secret)
	if err != nil || address == "" {
		return
	}
	views := make([]Stream, 0, len(feed.tiles))
	for _, tile := range feed.tiles {
		if tile.view.Width < 2 || tile.view.Height < 2 {
			return
		}
		views = append(views, tile.view)
	}
	options, err := s.preparePipelineOptions(ctx, feed.camera, views)
	if err != nil {
		if ctx.Err() == nil {
			s.recordDiagnostic(diagnosticEvent{Component: "ffmpeg", Level: "warn", Stream: output.ID, Camera: feed.camera.ID, Message: "OSD-/Bildkreisvorbereitung fehlgeschlagen"})
		}
		return
	}
	args := outputFeedArgs(address, feed, options, output.FPS)
	frame := make([]byte, len(feed.frame))
	for ctx.Err() == nil {
		s.readOutputFeed(ctx, args, feed, frame)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func fitOutputView(view Stream, width, height, fps int) Stream {
	if width*view.Height > height*view.Width {
		view.Width, view.Height = max(2, height*view.Width/view.Height/2*2), height
	} else {
		view.Width, view.Height = width, max(2, width*view.Height/view.Width/2*2)
	}
	view.FPS = fps
	return view
}

func outputFeedArgs(address string, feed *outputFeed, options pipelineOptions, fps int) []string {
	var filter strings.Builder
	count := len(feed.tiles)
	fmt.Fprintf(&filter, "[0:v]fps=%d%s,split=%d", fps, cameraCrop(feed.camera.Projection, options.Circle), count)
	for i := range count {
		fmt.Fprintf(&filter, "[a%d]", i)
	}
	positions := make([]string, count)
	for i, tile := range feed.tiles {
		width, height := tile.rect.Dx(), tile.rect.Dy()
		view := fitOutputView(tile.view, width, height, fps)
		fmt.Fprintf(&filter, ";[a%d]%s;[v%d]pad=%d:%d:trunc((ow-iw)/4)*2:trunc((oh-ih)/4)*2,format=yuv420p[tile%d]",
			i, viewFilter(feed.camera.Projection, view, options, i), i, width, height, i)
		offset := tile.rect.Min.Sub(feed.bounds.Min)
		positions[i] = fmt.Sprintf("%d_%d", offset.X, offset.Y)
	}
	label := "[tile0]"
	if count > 1 {
		filter.WriteByte(';')
		for i := range count {
			fmt.Fprintf(&filter, "[tile%d]", i)
		}
		fmt.Fprintf(&filter, "xstack=inputs=%d:layout=%s:fill=black[feed]", count, strings.Join(positions, "|"))
		label = "[feed]"
	}
	return []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-filter_complex_threads", "2",
		"-rtsp_transport", "tcp", "-timeout", "3000000", "-threads", "2", "-i", address,
		"-filter_complex", filter.String(), "-map", label, "-an", "-c:v", "rawvideo", "-threads:v", "1", "-f", "rawvideo", "pipe:1"}
}

func (s *Server) readOutputFeed(ctx context.Context, args []string, feed *outputFeed, frame []byte) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timeout := time.AfterFunc(8*time.Second, cancel)
	defer timeout.Stop()
	cmd := backgroundCommandContext(ctx, s.ffmpegPath(), args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer pipe.Close()
	if err := cmd.Start(); err != nil {
		return
	}
	for {
		if _, err := io.ReadFull(pipe, frame); err != nil {
			break
		}
		timeout.Reset(8 * time.Second)
		feed.mu.Lock()
		copy(feed.frame, frame)
		feed.seen = time.Now()
		feed.mu.Unlock()
	}
	cancel()
	_ = cmd.Wait()
}

func copyYUVTile(dst []byte, width, height int, src []byte, rect image.Rectangle) {
	copyYUVRegion(dst, image.Pt(width, height), rect.Min, src, rect.Size(), rect.Sub(rect.Min))
}

func copyYUVRegion(dst []byte, dstSize, pos image.Point, src []byte, srcSize image.Point, rect image.Rectangle) {
	// YUV420p stores one full-size plane followed by two half-size planes.
	for plane := range 3 {
		for row := range rect.Dy() {
			target := (pos.Y+row)*dstSize.X + pos.X
			start := (rect.Min.Y+row)*srcSize.X + rect.Min.X
			copy(dst[target:target+rect.Dx()], src[start:start+rect.Dx()])
		}
		dst, src = dst[dstSize.X*dstSize.Y:], src[srcSize.X*srcSize.Y:]
		if plane == 0 {
			dstSize, srcSize, pos = dstSize.Div(2), srcSize.Div(2), pos.Div(2)
			rect = image.Rectangle{Min: rect.Min.Div(2), Max: rect.Max.Div(2)}
		}
	}
}

var offlineGlyphs = [...][5]uint8{
	{0b01110, 0b10001, 0b10001, 0b10001, 0b01110}, // O
	{0b11111, 0b10000, 0b11110, 0b10000, 0b10000}, // F
	{0b11111, 0b10000, 0b11110, 0b10000, 0b10000}, // F
	{0b10000, 0b10000, 0b10000, 0b10000, 0b11111}, // L
	{0b11111, 0b00100, 0b00100, 0b00100, 0b11111}, // I
	{0b10001, 0b11001, 0b10101, 0b10011, 0b10001}, // N
	{0b11111, 0b10000, 0b11110, 0b10000, 0b11111}, // E
}

func drawOfflineTile(dst []byte, width, height int, rect image.Rectangle) {
	size := rect.Dx() * rect.Dy()
	background := append(bytes.Repeat([]byte{28}, size), bytes.Repeat([]byte{128}, size/2)...)
	scale := max(1, min(rect.Dx()/54, rect.Dy()/16))
	textWidth := (6*len(offlineGlyphs) - 1) * scale
	left, top := (rect.Dx()-textWidth)/2, (rect.Dy()-5*scale)/2
	for i, glyph := range offlineGlyphs {
		for row := range 5 {
			for col := range 5 {
				if glyph[row]&(1<<uint(4-col)) == 0 {
					continue
				}
				x, y := left+(6*i+col)*scale, top+row*scale
				for dy := range scale {
					for dx := range scale {
						background[(y+dy)*rect.Dx()+x+dx] = 205
					}
				}
			}
		}
	}
	copyYUVTile(dst, width, height, background, rect)
}
