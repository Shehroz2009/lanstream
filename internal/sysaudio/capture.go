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

// BackendMode selects native zero-FFmpeg capture, legacy FFmpeg capture, or auto with fallback.
type BackendMode string

const (
	BackendAuto   BackendMode = "auto"
	BackendNative BackendMode = "native"
	BackendFFmpeg BackendMode = "ffmpeg"
)

// StreamFormat selects live system-audio wire format.
type StreamFormat string

const (
	FormatAuto StreamFormat = "auto"
	FormatWAV  StreamFormat = "wav"
	FormatMP3  StreamFormat = "mp3"
)

// CaptureSpec defines how FFmpeg should capture system audio on the current OS (fallback / --use-ffmpeg mode).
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

// Options configures a live system-audio Broadcaster.
type Options struct {
	Backend      BackendMode
	StreamFormat StreamFormat
	Device       string
	FFmpegFormat string
	Bitrate      string
	OnHLSReady   func(bool)
}

type nativeStream struct {
	Reader      io.ReadCloser
	SampleRate  int
	Channels    int
	BackendName string
	DisplayName string
	SetupHint   string
	Cleanup     func()
}

// HasFFmpeg checks if ffmpeg is installed and on PATH.
func HasFFmpeg() bool {
	_, err := exec.LookPath("ffmpeg")
	return err == nil
}

// Broadcaster captures live system audio (native zero-FFmpeg by default, with FFmpeg fallback)
// and fans out live WAV (PCM) or MP3 (+ optional HLS) streams to connected listeners.
type Broadcaster struct {
	opts         Options
	backendName  string
	displayName  string
	setupHint    string
	streamFormat StreamFormat
	wavHeader    []byte
	hlsDir       string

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
func NewBroadcaster(opts Options) *Broadcaster {
	if opts.Backend == "" {
		opts.Backend = BackendAuto
	}
	if opts.StreamFormat == "" {
		opts.StreamFormat = FormatAuto
	}
	if opts.Bitrate == "" {
		opts.Bitrate = "192k"
	}
	return &Broadcaster{
		opts:       opts,
		clients:    make(map[chan []byte]struct{}),
		onHLSReady: opts.OnHLSReady,
		doneCh:     make(chan struct{}),
	}
}

// HLSDir returns the directory containing live HLS .m3u8 and .ts files (empty if pure WAV).
func (b *Broadcaster) HLSDir() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.hlsDir
}

// StreamFormat returns the active output format ("wav" or "mp3").
func (b *Broadcaster) StreamFormat() StreamFormat {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.streamFormat == "" {
		return FormatMP3
	}
	return b.streamFormat
}

// StreamPath returns the primary HTTP stream endpoint path.
func (b *Broadcaster) StreamPath() string {
	if b.StreamFormat() == FormatWAV {
		return "/stream/live.wav"
	}
	return "/stream/live.mp3"
}

// ContentType returns the HTTP Content-Type for the active stream format.
func (b *Broadcaster) ContentType() string {
	if b.StreamFormat() == FormatWAV {
		return "audio/wav"
	}
	return "audio/mpeg"
}

// WAVHeader returns a copy of the 44-byte streaming RIFF/WAVE header (nil if MP3 mode).
func (b *Broadcaster) WAVHeader() []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.wavHeader) == 0 {
		return nil
	}
	cp := make([]byte, len(b.wavHeader))
	copy(cp, b.wavHeader)
	return cp
}

// DisplayName returns a human-readable description of the active capture source.
func (b *Broadcaster) DisplayName() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.displayName
}

// BackendName returns the active backend identifier (e.g. "wasapi-loopback", "parec", "ffmpeg").
func (b *Broadcaster) BackendName() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.backendName
}

// SetupHint returns an optional platform hint printed at startup.
func (b *Broadcaster) SetupHint() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.setupHint
}

// SetPaused pauses or resumes audio fan-out to connected stream listeners.
func (b *Broadcaster) SetPaused(paused bool) {
	b.paused.Store(paused)
}

// Start launches native capture by default, automatically falling back to FFmpeg when appropriate.
func (b *Broadcaster) Start(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	b.cancel = cancel

	tryNative := b.opts.Backend != BackendFFmpeg && b.opts.FFmpegFormat == ""
	var nativeErr error

	if tryNative {
		var (
			ns  *nativeStream
			err error
		)
		if pipePath, isPipe := detectPipeDevice(b.opts.Device); isPipe {
			ns, err = startPCMPipe(pipePath)
		} else {
			ns, err = startNativeCapture(ctx, b.opts.Device)
		}
		if err == nil {
			b.mu.Lock()
			b.backendName = ns.BackendName
			b.displayName = ns.DisplayName
			b.setupHint = ns.SetupHint
			b.mu.Unlock()

			// If user explicitly asked for MP3 and FFmpeg is available, encode native PCM via FFmpeg stdin.
			if b.opts.StreamFormat == FormatMP3 && HasFFmpeg() {
				if err := b.startFFmpegFromPCM(ctx, ns); err == nil {
					return nil
				} else {
					fmt.Fprintf(os.Stderr, "Кодирование нативного потока в MP3 через FFmpeg не удалось (%v) — отдаём WAV напрямую.\n", err)
				}
			}

			b.startRawPCM(ns)
			return nil
		}
		nativeErr = err
		if b.opts.Backend == BackendNative {
			cancel()
			close(b.doneCh)
			return err
		}
		fmt.Fprintf(os.Stderr, "Штатный захват аудио не запустился (%v) — пробуем запасной режим FFmpeg...\n", err)
	}

	if !HasFFmpeg() {
		cancel()
		close(b.doneCh)
		if nativeErr != nil {
			return fmt.Errorf("штатный захват не удался (%v), и FFmpeg не найден в PATH", nativeErr)
		}
		return errors.New("ffmpeg не найден в PATH — установите FFmpeg или используйте штатный захват (без --use-ffmpeg)")
	}

	spec, err := DetectFFmpegDefault(b.opts.Device, b.opts.FFmpegFormat)
	if err != nil {
		cancel()
		close(b.doneCh)
		return err
	}
	if spec.Format == "" || spec.Input == "" {
		cancel()
		close(b.doneCh)
		if spec.SetupHint != "" {
			return fmt.Errorf("источник системного звука не найден: %s", spec.SetupHint)
		}
		return errors.New("не удалось определить источник системного звука для FFmpeg")
	}

	if err := b.startFFmpegDirect(ctx, spec); err != nil {
		cancel()
		close(b.doneCh)
		return err
	}
	return nil
}

func detectPipeDevice(dev string) (string, bool) {
	trimmed := strings.TrimSpace(dev)
	if trimmed == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "pipe:") {
		p := strings.TrimSpace(trimmed[5:])
		if p != "" {
			return p, true
		}
		return "", false
	}
	if info, err := os.Stat(trimmed); err == nil && (info.Mode()&os.ModeNamedPipe) != 0 {
		return trimmed, true
	}
	return "", false
}

func startPCMPipe(path string) (*nativeStream, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть PCM FIFO %q: %w", path, err)
	}
	reader := newWAVStripReader(f)
	return &nativeStream{
		Reader:      reader,
		SampleRate:  48000,
		Channels:    2,
		BackendName: "pcm-pipe",
		DisplayName: fmt.Sprintf("Raw PCM Pipe (%s, 48kHz stereo s16le)", path),
		SetupHint:   "Поток читается как stereo s16le 48kHz PCM (либо WAV — заголовок будет снят автоматически).",
		Cleanup: func() {
			_ = reader.Close()
		},
	}, nil
}

func (b *Broadcaster) startRawPCM(ns *nativeStream) {
	hdr := MakeStreamingWAVHeader(ns.SampleRate, ns.Channels, 16)
	b.mu.Lock()
	b.streamFormat = FormatWAV
	b.wavHeader = hdr
	b.hlsDir = ""
	b.mu.Unlock()
	b.running.Store(true)

	go func() {
		defer func() {
			b.running.Store(false)
			if ns.Cleanup != nil {
				ns.Cleanup()
			}
			b.closeAllClients()
			close(b.doneCh)
		}()

		buf := make([]byte, 4096)
		for {
			n, err := ns.Reader.Read(buf)
			if n > 0 && !b.paused.Load() {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				b.fanOut(chunk)
			}
			if err != nil {
				if err != io.EOF && err != io.ErrClosedPipe {
					b.setLastError(err.Error())
				}
				return
			}
		}
	}()
}

func (b *Broadcaster) startFFmpegFromPCM(ctx context.Context, ns *nativeStream) error {
	hlsDir, err := os.MkdirTemp("", "lanstream-hls-*")
	if err != nil {
		return fmt.Errorf("create hls temp dir: %w", err)
	}
	hlsPlaylist := filepath.Join(hlsDir, "live.m3u8")
	hlsSegments := filepath.Join(hlsDir, "seg_%05d.ts")

	args := []string{
		"-hide_banner",
		"-loglevel", "warning",
		"-f", "s16le",
		"-ar", fmt.Sprintf("%d", ns.SampleRate),
		"-ac", fmt.Sprintf("%d", ns.Channels),
		"-i", "pipe:0",
		"-map", "0:a:0",
		"-c:a", "libmp3lame",
		"-b:a", b.opts.Bitrate,
		"-flush_packets", "1",
		"-f", "mp3",
		"pipe:1",
		"-map", "0:a:0",
		"-c:a", "aac",
		"-b:a", "128k",
		"-f", "hls",
		"-hls_time", "2",
		"-hls_list_size", "5",
		"-hls_flags", "delete_segments+append_list+omit_endlist",
		"-hls_segment_filename", hlsSegments,
		hlsPlaylist,
	}

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = ns.Reader
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.RemoveAll(hlsDir)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(hlsDir)
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(hlsDir)
		return err
	}

	b.mu.Lock()
	b.streamFormat = FormatMP3
	b.wavHeader = nil
	b.hlsDir = hlsDir
	b.backendName = ns.BackendName + "+ffmpeg-mp3"
	b.mu.Unlock()
	b.running.Store(true)

	b.spawnFFmpegWatchers(ctx, cmd, stdout, stderr, hlsPlaylist, ns.Cleanup)
	return nil
}

func (b *Broadcaster) startFFmpegDirect(ctx context.Context, spec CaptureSpec) error {
	hlsDir, err := os.MkdirTemp("", "lanstream-hls-*")
	if err != nil {
		return fmt.Errorf("create hls temp dir: %w", err)
	}
	hlsPlaylist := filepath.Join(hlsDir, "live.m3u8")
	hlsSegments := filepath.Join(hlsDir, "seg_%05d.ts")

	args := []string{
		"-hide_banner",
		"-loglevel", "warning",
		"-fflags", "nobuffer",
		"-flags", "low_delay",
	}
	args = append(args, spec.ExtraArgs...)
	args = append(args,
		"-f", spec.Format,
		"-i", spec.Input,
		"-map", "0:a:0",
		"-ac", "2",
		"-ar", "48000",
		"-c:a", "libmp3lame",
		"-b:a", b.opts.Bitrate,
		"-flush_packets", "1",
		"-f", "mp3",
		"pipe:1",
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
		_ = os.RemoveAll(hlsDir)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(hlsDir)
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(hlsDir)
		return fmt.Errorf("failed to start ffmpeg (%s / %s): %w", spec.Format, spec.Input, err)
	}

	b.mu.Lock()
	b.streamFormat = FormatMP3
	b.wavHeader = nil
	b.hlsDir = hlsDir
	b.backendName = "ffmpeg-" + spec.Format
	b.displayName = spec.DisplayName
	b.setupHint = spec.SetupHint
	b.mu.Unlock()
	b.running.Store(true)

	b.spawnFFmpegWatchers(ctx, cmd, stdout, stderr, hlsPlaylist, nil)
	return nil
}

func (b *Broadcaster) spawnFFmpegWatchers(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.ReadCloser, hlsPlaylist string, extraCleanup func()) {
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line != "" {
				b.setLastError(line)
			}
		}
	}()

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

	go func() {
		defer func() {
			b.running.Store(false)
			_ = cmd.Wait()
			if extraCleanup != nil {
				extraCleanup()
			}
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
					b.setLastError(err.Error())
				}
				return
			}
		}
	}()
}

func (b *Broadcaster) setLastError(msg string) {
	b.mu.Lock()
	b.lastErr = msg
	b.mu.Unlock()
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

// LastError returns the latest backend diagnostic message, if any.
func (b *Broadcaster) LastError() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lastErr
}

// Close stops capture and removes temporary HLS files.
func (b *Broadcaster) Close() {
	if b.cancel != nil {
		b.cancel()
	}
	select {
	case <-b.doneCh:
	case <-time.After(2 * time.Second):
	}
	if dir := b.HLSDir(); dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// ParseCustomSpec builds a CaptureSpec when user overrides FFmpeg format/device manually.
func ParseCustomSpec(format, device string) CaptureSpec {
	return CaptureSpec{
		Format:      format,
		Input:       device,
		DisplayName: fmt.Sprintf("%s (%s)", device, format),
	}
}
