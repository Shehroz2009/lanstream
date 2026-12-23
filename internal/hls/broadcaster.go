package hls

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"lanstream/internal/media"
	"lanstream/internal/player"
)

// BuildMediaHLSArgs builds FFmpeg arguments for continuous live HLS streaming of a local track.
func BuildMediaHLSArgs(track media.Track, startSec float64, quality player.Quality, outDir string) []string {
	args := []string{
		"-hide_banner",
		"-loglevel", "warning",
		"-re",
	}
	if startSec > 0.5 {
		args = append(args, "-ss", fmt.Sprintf("%.2f", startSec))
	}
	args = append(args, "-i", track.Path)

	if track.Kind == media.KindAudio || quality == player.QualityAudio {
		audioBitrate := "192k"
		switch quality {
		case player.Quality720p:
			audioBitrate = "128k"
		case player.Quality480p, player.QualityAudio:
			audioBitrate = "96k"
		case player.Quality360p:
			audioBitrate = "64k"
		}
		args = append(args,
			"-vn",
			"-c:a", "aac",
			"-b:a", audioBitrate,
			"-ac", "2",
			"-ar", "48000",
		)
	} else {
		args = append(args,
			"-c:v", "libx264",
			"-preset", "ultrafast",
			"-tune", "zerolatency",
			"-profile:v", "main",
			"-level", "3.1",
			"-pix_fmt", "yuv420p",
			"-g", "50",
			"-sc_threshold", "0",
		)

		audioBitrate := "128k"
		switch quality {
		case player.Quality720p:
			args = append(args,
				"-vf", "scale=-2:'min(720,ih)':flags=fast_bilinear",
				"-r", "30",
				"-b:v", "2200k", "-maxrate", "2600k", "-bufsize", "4400k",
			)
			audioBitrate = "128k"
		case player.Quality480p:
			args = append(args,
				"-vf", "scale=-2:'min(480,ih)':flags=fast_bilinear",
				"-r", "30",
				"-b:v", "1000k", "-maxrate", "1200k", "-bufsize", "2000k",
			)
			audioBitrate = "96k"
		case player.Quality360p:
			args = append(args,
				"-vf", "scale=-2:'min(360,ih)':flags=fast_bilinear",
				"-r", "25",
				"-b:v", "500k", "-maxrate", "650k", "-bufsize", "1000k",
			)
			audioBitrate = "64k"
		default:
			args = append(args, "-crf", "23")
			audioBitrate = "160k"
		}

		args = append(args,
			"-c:a", "aac",
			"-ac", "2",
			"-b:a", audioBitrate,
		)
	}

	args = append(args,
		"-f", "hls",
		"-hls_time", "2",
		"-hls_list_size", "6",
		"-hls_flags", "delete_segments+append_list+omit_endlist+independent_segments",
		"-hls_segment_filename", filepath.Join(outDir, "seg_%05d.ts"),
		filepath.Join(outDir, "live.m3u8"),
	)
	return args
}

// MediaBroadcaster manages an FFmpeg HLS live pipeline synchronized with the player Engine.
type MediaBroadcaster struct {
	engine *player.Engine
	dir    string

	mu            sync.Mutex
	pipeCancel    context.CancelFunc
	pipeDone      chan struct{}
	running       bool
	trackID       int
	quality       player.Quality
	rate          float64
	startOffset   float64
	startedAt     time.Time
	watcherCancel context.CancelFunc

	loopCancel context.CancelFunc
	loopDone   chan struct{}
	closeOnce  sync.Once
}

// NewMediaBroadcaster creates a temporary HLS output directory bound to engine.
func NewMediaBroadcaster(engine *player.Engine) (*MediaBroadcaster, error) {
	dir, err := os.MkdirTemp("", "lanstream-media-hls-*")
	if err != nil {
		return nil, fmt.Errorf("create media hls temp dir: %w", err)
	}
	return &MediaBroadcaster{
		engine:  engine,
		dir:     dir,
		trackID: -1,
		rate:    1.0,
	}, nil
}

// Dir returns the temporary directory containing live.m3u8 and .ts segments.
func (m *MediaBroadcaster) Dir() string {
	return m.dir
}

// Start begins watching engine snapshots and keeping the HLS pipeline aligned with playback.
func (m *MediaBroadcaster) Start(parentCtx context.Context) {
	ctx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})

	m.mu.Lock()
	m.loopCancel = cancel
	m.loopDone = done
	m.mu.Unlock()

	sub := m.engine.Subscribe()
	go func() {
		defer close(done)
		defer m.engine.Unsubscribe(sub)
		defer m.stopPipeline()

		m.sync(ctx, m.engine.Snapshot())
		for {
			select {
			case <-ctx.Done():
				return
			case snap, ok := <-sub:
				if !ok {
					return
				}
				m.sync(ctx, snap)
			}
		}
	}()
}

func (m *MediaBroadcaster) sync(parentCtx context.Context, snap player.Snapshot) {
	if snap.Mode != player.ModeMedia || !snap.Playing || snap.CurrentTrack == nil {
		m.stopPipeline()
		m.engine.SetHLSReady(false)
		return
	}

	m.mu.Lock()
	needsRestart := !m.running ||
		m.trackID != snap.CurrentTrack.ID ||
		m.quality != snap.Quality ||
		math.Abs(m.rate-snap.Rate) > 0.01
	if !needsRestart {
		expectedPos := m.startOffset + time.Since(m.startedAt).Seconds()*m.rate
		if math.Abs(snap.Position-expectedPos) > 2.5 {
			needsRestart = true
		}
	}
	m.mu.Unlock()

	if !needsRestart {
		return
	}

	m.restartPipeline(parentCtx, *snap.CurrentTrack, snap.Position, snap.Quality, snap.Rate)
}

func (m *MediaBroadcaster) stopPipeline() {
	m.mu.Lock()
	wc := m.watcherCancel
	pc := m.pipeCancel
	pd := m.pipeDone
	m.watcherCancel = nil
	m.pipeCancel = nil
	m.pipeDone = nil
	m.running = false
	m.trackID = -1
	m.mu.Unlock()

	if wc != nil {
		wc()
	}
	if pc != nil {
		pc()
	}
	if pd != nil {
		select {
		case <-pd:
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (m *MediaBroadcaster) clearSegments() {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) == ".ts" || name == "live.m3u8" {
			_ = os.Remove(filepath.Join(m.dir, name))
		}
	}
}

func (m *MediaBroadcaster) restartPipeline(parentCtx context.Context, track media.Track, startSec float64, quality player.Quality, rate float64) {
	m.stopPipeline()
	m.clearSegments()
	m.engine.SetHLSReady(false)

	if rate <= 0 {
		rate = 1.0
	}

	pipeCtx, pipeCancel := context.WithCancel(parentCtx)
	watchCtx, watchCancel := context.WithCancel(pipeCtx)
	done := make(chan struct{})

	args := BuildMediaHLSArgs(track, startSec, quality, m.dir)
	cmd := exec.CommandContext(pipeCtx, "ffmpeg", args...)
	if err := cmd.Start(); err != nil {
		watchCancel()
		pipeCancel()
		close(done)
		return
	}

	m.mu.Lock()
	m.pipeCancel = pipeCancel
	m.watcherCancel = watchCancel
	m.pipeDone = done
	m.running = true
	m.trackID = track.ID
	m.quality = quality
	m.rate = rate
	m.startOffset = startSec
	m.startedAt = time.Now()
	m.mu.Unlock()

	go func() {
		defer close(done)
		_ = cmd.Wait()
		m.mu.Lock()
		if m.pipeDone == done {
			m.running = false
		}
		m.mu.Unlock()
	}()

	playlistPath := filepath.Join(m.dir, "live.m3u8")
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(playlistPath); err == nil {
					m.engine.SetHLSReady(true)
					return
				}
			}
		}
	}()
}

// Close terminates FFmpeg and removes the temporary HLS directory.
func (m *MediaBroadcaster) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		lc := m.loopCancel
		ld := m.loopDone
		m.mu.Unlock()

		if lc != nil {
			lc()
		}
		if ld != nil {
			select {
			case <-ld:
			case <-time.After(2 * time.Second):
			}
		} else {
			m.stopPipeline()
		}
		if m.dir != "" {
			_ = os.RemoveAll(m.dir)
		}
	})
}
