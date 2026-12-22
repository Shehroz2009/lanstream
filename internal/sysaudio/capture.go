package sysaudio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CaptureSpec defines how FFmpeg should capture system audio on the current OS.
type CaptureSpec struct {
	Format      string
	Input       string
	ExtraArgs   []string
	DisplayName string
	SetupHint   string
}

// DeviceInfo describes a discovered audio capture input.
type DeviceInfo struct {
	ID          string
	Name        string
	IsLoopback  bool
	Recommended bool
}

// HasFFmpeg checks if ffmpeg is installed and on PATH.
func HasFFmpeg() bool {
	_, err := exec.LookPath("ffmpeg")
	return err == nil
}

// Broadcaster captures live system audio via FFmpeg and fans out MP3 + HLS streams.
type Broadcaster struct {
	spec       CaptureSpec
	bitrate    string
	hlsDir     string
	mu         sync.RWMutex
	clients    map[chan []byte]struct{}
	paused     atomic.Bool
	running    atomic.Bool
	hlsReady   atomic.Bool
	onHLSReady func(bool)
	cancel     context.CancelFunc
	doneCh     chan struct{}
	lastErr    string
}

// NewBroadcaster prepares a live system-audio broadcaster.
func NewBroadcaster(spec CaptureSpec, bitrate string, onHLSReady func(bool)) (*Broadcaster, error) {
	if !HasFFmpeg() {
		return nil, errors.New("ffmpeg не найден в PATH — для режима --system-audio установите FFmpeg (https://ffmpeg.org)")
	}
	if bitrate == "" {
		bitrate = "192k"
	}
	hlsDir, err := os.MkdirTemp("", "lanstream-hls-*")
	if err != nil {
		return nil, fmt.Errorf("create hls temp dir: %w", err)
	}
	return &Broadcaster{
		spec:       spec,
		bitrate:    bitrate,
		hlsDir:     hlsDir,
		clients:    make(map[chan []byte]struct{}),
		onHLSReady: onHLSReady,
		doneCh:     make(chan struct{}),
	}, nil
}

// HLSDir returns the directory containing live HLS .m3u8 and .ts files.
func (b *Broadcaster) HLSDir() string {
	return b.hlsDir
}

// Spec returns the active audio capture specification.
func (b *Broadcaster) Spec() CaptureSpec {
	return b.spec
}

// SetPaused pauses or resumes audio fan-out to connected stream listeners.
func (b *Broadcaster) SetPaused(paused bool) {
	b.paused.Store(paused)
}

// Start launches the FFmpeg audio capture pipeline in the background.
func (b *Broadcaster) Start(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	b.cancel = cancel

	hlsPlaylist := filepath.Join(b.hlsDir, "live.m3u8")
	hlsSegments := filepath.Join(b.hlsDir, "seg_%05d.ts")

	args := []string{
		"-hide_banner",
		"-loglevel", "warning",
		"-fflags", "nobuffer",
		"-flags", "low_delay",
	}
	args = append(args, b.spec.ExtraArgs...)
	args = append(args,
		"-f", b.spec.Format,
		"-i", b.spec.Input,
		// Output 1: continuous low-latency MP3 stream to stdout
		"-map", "0:a:0",
		"-ac", "2",
		"-ar", "48000",
		"-c:a", "libmp3lame",
		"-b:a", b.bitrate,
		"-flush_packets", "1",
		"-f", "mp3",
		"pipe:1",
		// Output 2: low-latency HLS (AAC in MPEG-TS) for native iOS/macOS Safari support
		"-map", "0:a:0",
		"-ac", "2",
		"-ar", "48000",
		"-c:a", "aac",
		"-b:a", "128k",
		"-f", "hls",
		"-hls_time", "2",
		"-hls_list_size", "5",
		"-hls_flags", "delete_segments+append_list+omit_endlist",
		"-hls_segment_filename", hlsSegments,
		hlsPlaylist,
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return err
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("failed to start ffmpeg (%s / %s): %w", b.spec.Format, b.spec.Input, err)
	}
	b.running.Store(true)

	// Monitor stderr for diagnostics
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line != "" {
				b.mu.Lock()
				b.lastErr = line
				b.mu.Unlock()
			}
		}
	}()

	// Watch for HLS playlist readiness
	go func() {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-b.doneCh:
				return
			case <-ticker.C:
				if _, err := os.Stat(hlsPlaylist); err == nil {
					if b.hlsReady.CompareAndSwap(false, true) && b.onHLSReady != nil {
						b.onHLSReady(true)
					}
					return
				}
			}
		}
	}()

	// Fan out MP3 chunks to all connected HTTP listeners
	go func() {
		defer func() {
			b.running.Store(false)
			_ = cmd.Wait()
			b.closeAllClients()
			close(b.doneCh)
		}()

		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 && !b.paused.Load() {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				b.fanOut(chunk)
			}
			if err != nil {
				if err != io.EOF {
					b.mu.Lock()
					b.lastErr = err.Error()
					b.mu.Unlock()
				}
				return
			}
		}
	}()

	return nil
}

// Subscribe attaches a live HTTP audio listener.
func (b *Broadcaster) Subscribe() chan []byte {
	ch := make(chan []byte, 64)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

// Unsubscribe removes a live HTTP audio listener.
func (b *Broadcaster) Unsubscribe(ch chan []byte) {
	b.mu.Lock()
	if _, ok := b.clients[ch]; ok {
		delete(b.clients, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *Broadcaster) fanOut(chunk []byte) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.clients {
		select {
		case ch <- chunk:
		default:
			// Drop oldest frame if client falls behind to preserve live latency
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- chunk:
			default:
			}
		}
	}
}

func (b *Broadcaster) closeAllClients() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.clients {
		delete(b.clients, ch)
		close(ch)
	}
}

// LastError returns the latest FFmpeg diagnostic message, if any.
func (b *Broadcaster) LastError() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lastErr
}

// Close stops FFmpeg and removes temporary HLS files.
func (b *Broadcaster) Close() {
	if b.cancel != nil {
		b.cancel()
	}
	select {
	case <-b.doneCh:
	case <-time.After(2 * time.Second):
	}
	if b.hlsDir != "" {
		_ = os.RemoveAll(b.hlsDir)
	}
}

// ParseCustomSpec builds a CaptureSpec when user overrides format/device manually.
func ParseCustomSpec(format, device string) CaptureSpec {
	return CaptureSpec{
		Format:      format,
		Input:       device,
		DisplayName: fmt.Sprintf("%s (%s)", device, format),
	}
}
