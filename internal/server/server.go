package server

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lanstream/internal/hls"
	"lanstream/internal/media"
	"lanstream/internal/player"
	"lanstream/internal/sysaudio"
)

const (
	tokenCookieName    = "lanstream_host_token"
	clientIDCookieName = "lanstream_client_id"
)

// Config holds HTTP server settings.
type Config struct {
	Engine                *player.Engine
	Broadcaster           *sysaudio.Broadcaster
	MediaHLS              *hls.MediaBroadcaster
	StaticFS              fs.FS
	HostToken             string
	AllowLocalhostControl bool
	ForceTranscode        bool
	ChunkSeconds          float64
	Port                  int
}

// Server exposes the viewer UI, host studio, SSE state stream, and media endpoints.
type Server struct {
	cfg        Config
	mux        *http.ServeMux
	hasFFmpeg  bool
	fileServer http.Handler
}

// New creates a configured HTTP streaming server.
func New(cfg Config) *Server {
	if cfg.ChunkSeconds <= 0 {
		cfg.ChunkSeconds = defaultChunkSeconds
	}
	s := &Server{
		cfg:        cfg,
		mux:        http.NewServeMux(),
		hasFFmpeg:  sysaudio.HasFFmpeg(),
		fileServer: http.FileServer(http.FS(cfg.StaticFS)),
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Control-Token, X-Client-Id")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/", s.handleIndex)
	s.mux.HandleFunc("/control", s.handleControlPage)
	s.mux.Handle("/assets/", http.StripPrefix("/assets/", s.fileServer))

	s.mux.HandleFunc("/api/whoami", s.handleWhoAmI)
	s.mux.HandleFunc("/api/state", s.handleState)
	s.mux.HandleFunc("/api/events", s.handleEvents)
	s.mux.HandleFunc("/api/media/", s.handleMedia)
	s.mux.HandleFunc("/api/client/metadata", s.handleClientMetadata)
	s.mux.HandleFunc("/api/client/name", s.handleClientName)
	s.mux.HandleFunc("/api/control/auth", s.handleControlAuth)
	s.mux.HandleFunc("/api/control/action", s.handleControlAction)
	s.mux.HandleFunc("/api/host/viewers", s.handleHostViewers)
	s.mux.HandleFunc("/api/host/viewers/permission", s.handleHostViewerPermission)
	s.mux.HandleFunc("/api/host/viewers/revoke-all", s.handleHostRevokeAll)
	s.mux.HandleFunc("/api/host/tokenless", s.handleHostTokenless)

	s.mux.HandleFunc("/stream/live.mp3", s.handleLiveMP3)
	s.mux.HandleFunc("/stream/live.wav", s.handleLiveWAV)
	s.mux.HandleFunc("/audio", s.handleLiveAudioAlias)
	s.mux.HandleFunc("/stream/hls/", s.handleLiveHLS)
	s.mux.HandleFunc("/hls/", s.handleLiveHLS)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("view") != "1" && s.canAccessControlPage(r) {
		target := "/control"
		if qToken := r.URL.Query().Get("token"); qToken != "" && s.validToken(qToken) {
			target = "/control?token=" + qToken
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	s.serveEmbeddedHTML(w, "index.html")
}

func (s *Server) handleControlPage(w http.ResponseWriter, r *http.Request) {
	// If valid token passed in query string, store as HttpOnly cookie for smooth API calls
	if qToken := r.URL.Query().Get("token"); qToken != "" && s.validToken(qToken) {
		http.SetCookie(w, &http.Cookie{
			Name:     tokenCookieName,
			Value:    qToken,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   86400 * 7,
		})
	}
	s.serveEmbeddedHTML(w, "index.html")
}

func (s *Server) serveEmbeddedHTML(w http.ResponseWriter, name string) {
	data, err := fs.ReadFile(s.cfg.StaticFS, name)
	if err != nil {
		http.Error(w, "UI assets not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) validToken(candidate string) bool {
	if s.cfg.HostToken == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.cfg.HostToken)) == 1
}

func (s *Server) isHostAuthorized(r *http.Request) bool {
	if s.validToken(r.Header.Get("X-Control-Token")) {
		return true
	}
	if s.validToken(r.URL.Query().Get("token")) {
		return true
	}
	if c, err := r.Cookie(tokenCookieName); err == nil && s.validToken(c.Value) {
		return true
	}
	if s.cfg.AllowLocalhostControl && IsLocalMachineRemoteAddr(r.RemoteAddr) {
		return true
	}
	return false
}

func (s *Server) extractClientID(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get("X-Client-Id"))
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("clientId"))
	}
	if id == "" {
		if c, err := r.Cookie(clientIDCookieName); err == nil {
			id = strings.TrimSpace(c.Value)
		}
	}
	if len(id) > 64 {
		id = id[:64]
	}
	return id
}

func (s *Server) canControlPlayback(r *http.Request) bool {
	if s.isHostAuthorized(r) {
		return true
	}
	return s.cfg.Engine.CanViewerControl(s.extractClientID(r))
}

func (s *Server) canAccessControlPage(r *http.Request) bool {
	if s.isHostAuthorized(r) {
		return true
	}
	return s.cfg.Engine.TokenlessGranted() && s.cfg.Engine.CanViewerControl(s.extractClientID(r))
}

func (s *Server) handleWhoAmI(w http.ResponseWriter, r *http.Request) {
	isHost := s.isHostAuthorized(r)
	clientID := s.extractClientID(r)
	canControl := isHost || s.cfg.Engine.CanViewerControl(clientID)
	tokenlessGranted := s.cfg.Engine.TokenlessGranted()
	canOpenControl := isHost || (canControl && tokenlessGranted)
	snap := s.cfg.Engine.Snapshot()
	resp := map[string]any{
		"isHost":           isHost,
		"canControl":       canControl,
		"tokenlessGranted": tokenlessGranted,
		"canOpenControl":   canOpenControl,
		"hasFFmpeg":        s.hasFFmpeg,
		"mediaHlsEnabled":  snap.MediaHLSEnabled,
		"lanUrls":          FormatLANURLs(s.cfg.Port),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.Engine.Snapshot())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	isHost := s.isHostAuthorized(r)
	isHostRole := r.URL.Query().Get("role") == "host" && isHost
	clientID := s.extractClientID(r)
	if !isHostRole {
		if clientID == "" {
			clientID = "anon-" + GenerateToken(6)
		}
		name := r.URL.Query().Get("name")
		s.cfg.Engine.RegisterViewer(clientID, ClientIP(r.RemoteAddr), SummarizeDevice(r.UserAgent()), name)
		defer s.cfg.Engine.UnregisterViewer(clientID)
	}

	ch := s.cfg.Engine.Subscribe()
	defer s.cfg.Engine.Unsubscribe(ch)

	sendEvent := func(eventName string, v any) bool {
		payload, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !sendEvent("state", s.cfg.Engine.Snapshot()) {
		return
	}

	lastCanControl := isHost || s.cfg.Engine.CanViewerControl(clientID)
	lastTokenless := s.cfg.Engine.TokenlessGranted()
	if !sendEvent("permissions", map[string]any{
		"canControl":       lastCanControl,
		"isHost":           isHost,
		"tokenlessGranted": lastTokenless,
	}) {
		return
	}

	lastViewerVersion := s.cfg.Engine.ViewerVersion()
	if isHostRole {
		if !sendEvent("viewers", s.cfg.Engine.ListViewers()) {
			return
		}
	}

	keepalive := time.NewTicker(5 * time.Second)
	defer keepalive.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case snap, ok := <-ch:
			if !ok {
				return
			}
			if !sendEvent("state", snap) {
				return
			}
			curCanControl := isHost || s.cfg.Engine.CanViewerControl(clientID)
			curTokenless := snap.TokenlessGranted
			if curCanControl != lastCanControl || curTokenless != lastTokenless {
				lastCanControl = curCanControl
				lastTokenless = curTokenless
				if !sendEvent("permissions", map[string]any{
					"canControl":       curCanControl,
					"isHost":           isHost,
					"tokenlessGranted": curTokenless,
				}) {
					return
				}
			}
			if isHostRole {
				curVV := s.cfg.Engine.ViewerVersion()
				if curVV != lastViewerVersion {
					lastViewerVersion = curVV
					if !sendEvent("viewers", s.cfg.Engine.ListViewers()) {
						return
					}
				}
			}
		case <-keepalive.C:
			if !sendEvent("ping", map[string]any{"serverTimeMs": time.Now().UnixMilli()}) {
				return
			}
		}
	}
}

const (
	defaultChunkSeconds  float64 = 5.0
	minAudioChunkBytes   int64   = 128 * 1024       // 128 KB floor for audio headers
	minVideoChunkBytes   int64   = 1024 * 1024      // 1 MB floor for video GOP/headers
	fallbackAudioChunk   int64   = 256 * 1024       // fallback when audio duration is unknown
	fallbackVideoChunk   int64   = 8 * 1024 * 1024  // 8 MB fallback for HD/4K video until duration is known
	maxChunkBytesCeiling int64   = 64 * 1024 * 1024 // 64 MB safety ceiling (~100 Mbps 4K UHD for 5s)
)

// computeChunkBytes returns the byte size corresponding to chunkSeconds of playback for this track.
func computeChunkBytes(track media.Track, fileSize int64, chunkSeconds float64) int64 {
	if chunkSeconds <= 0 {
		chunkSeconds = defaultChunkSeconds
	}
	if track.Duration > 0 && fileSize > 0 {
		bytesPerSec := float64(fileSize) / track.Duration
		chunk := int64(math.Ceil(bytesPerSec * chunkSeconds))
		floor := minAudioChunkBytes
		if track.Kind == media.KindVideo {
			floor = minVideoChunkBytes
		}
		if chunk < floor {
			chunk = floor
		}
		if chunk > maxChunkBytesCeiling {
			chunk = maxChunkBytesCeiling
		}
		return chunk
	}
	if track.Kind == media.KindVideo {
		return fallbackVideoChunk
	}
	return fallbackAudioChunk
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/api/media/")
	idStr = strings.Trim(idStr, "/")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "invalid track id", http.StatusBadRequest)
		return
	}

	track, ok := s.cfg.Engine.TrackByID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}

	qParam := strings.TrimSpace(r.URL.Query().Get("quality"))
	quality := s.cfg.Engine.Snapshot().Quality
	if parsed, ok := player.ParseQuality(qParam); ok {
		quality = parsed
	}

	wantTranscode := (track.NeedsTranscode || s.cfg.ForceTranscode || r.URL.Query().Get("transcode") == "1" || quality != player.QualityOriginal) && s.hasFFmpeg
	if wantTranscode {
		startSec, _ := strconv.ParseFloat(r.URL.Query().Get("start"), 64)
		if startSec < 0 {
			startSec = 0
		}
		s.streamTranscodedTrack(w, r, track, startSec, quality)
		return
	}

	f, err := os.Open(track.Path)
	if err != nil {
		http.Error(w, "failed to open media file", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		http.Error(w, "failed to stat media file", http.StatusInternalServerError)
		return
	}

	maxChunk := computeChunkBytes(track, info.Size(), s.cfg.ChunkSeconds)
	serveStreamingRange(w, r, f, info.Size(), track.MimeType, maxChunk)
}

// serveStreamingRange streams media in small capped HTTP 206 chunks with no browser caching.
func serveStreamingRange(w http.ResponseWriter, r *http.Request, f *os.File, size int64, mimeType string, maxChunk int64) {
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")

	if size <= 0 {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	}

	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHdr == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, f)
		}
		return
	}

	start, end, ok := parseSingleByteRange(rangeHdr, size, maxChunk)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	sendByteRange(w, r, f, start, end, size)
}

func parseSingleByteRange(rangeHdr string, size, maxChunk int64) (int64, int64, bool) {
	if !strings.HasPrefix(rangeHdr, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(rangeHdr, "bytes=")
	if comma := strings.IndexByte(spec, ','); comma >= 0 {
		spec = spec[:comma]
	}
	spec = strings.TrimSpace(spec)
	startStr, endStr, hasDash := strings.Cut(spec, "-")
	if !hasDash {
		return 0, 0, false
	}

	var start, end int64
	if startStr == "" {
		// Suffix range: bytes=-N (e.g. MP4 moov atom at EOF)
		suffixLen, err := strconv.ParseInt(strings.TrimSpace(endStr), 10, 64)
		if err != nil || suffixLen <= 0 {
			return 0, 0, false
		}
		if suffixLen > size {
			suffixLen = size
		}
		start = size - suffixLen
		end = size - 1
	} else {
		var err error
		start, err = strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
		if err != nil || start < 0 || start >= size {
			return 0, 0, false
		}
		if strings.TrimSpace(endStr) == "" {
			end = min(size-1, start+maxChunk-1)
		} else {
			end, err = strconv.ParseInt(strings.TrimSpace(endStr), 10, 64)
			if err != nil || end < start {
				return 0, 0, false
			}
			if end >= size {
				end = size - 1
			}
		}
	}

	// Cap maximum chunk size per request so the browser cannot pre-buffer whole files
	if maxChunk > 0 && end-start+1 > maxChunk {
		end = start + maxChunk - 1
	}
	return start, end, true
}

func sendByteRange(w http.ResponseWriter, r *http.Request, f *os.File, start, end, size int64) {
	length := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return
	}
	_, _ = io.CopyN(w, f, length)
}

// buildTranscodeArgs constructs fast, low-latency FFmpeg arguments for a target quality preset.
func buildTranscodeArgs(track media.Track, startSec float64, quality player.Quality) ([]string, string) {
	args := []string{"-hide_banner", "-loglevel", "error"}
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
			"-ac", "2",
			"-c:a", "libmp3lame",
			"-b:a", audioBitrate,
			"-f", "mp3", "pipe:1",
		)
		return args, "audio/mpeg"
	}

	// Video transcode presets tailored for smooth playback on weak clients
	args = append(args,
		"-c:v", "libx264",
		"-preset", "ultrafast",
		"-tune", "zerolatency",
		"-profile:v", "main",
		"-level", "3.1",
		"-pix_fmt", "yuv420p",
		"-g", "50",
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
	default: // original (container/codec remux transcode for MKV/AVI/etc.)
		args = append(args, "-crf", "23")
		audioBitrate = "160k"
	}

	args = append(args,
		"-c:a", "aac", "-ac", "2", "-b:a", audioBitrate,
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	)
	return args, "video/mp4"
}

func (s *Server) streamTranscodedTrack(w http.ResponseWriter, r *http.Request, track media.Track, startSec float64, quality player.Quality) {
	ctx := r.Context()
	args, contentType := buildTranscodeArgs(track, startSec, quality)

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "transcode pipe error", http.StatusInternalServerError)
		return
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, "failed to launch ffmpeg transcode", http.StatusInternalServerError)
		return
	}

	_, _ = io.Copy(w, stdout)
	_ = cmd.Wait()
}

func (s *Server) handleLiveAudioAlias(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Broadcaster == nil {
		http.Error(w, "system audio stream is not active", http.StatusNotFound)
		return
	}
	if s.cfg.Broadcaster.StreamFormat() == sysaudio.FormatWAV {
		s.handleLiveWAV(w, r)
		return
	}
	s.handleLiveMP3(w, r)
}

func (s *Server) handleLiveWAV(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Broadcaster == nil {
		http.Error(w, "system audio stream is not active", http.StatusNotFound)
		return
	}
	hdr := s.cfg.Broadcaster.WAVHeader()
	if len(hdr) == 0 {
		http.Error(w, "live WAV stream is not active (server is outputting MP3)", http.StatusNotFound)
		return
	}
	s.streamLiveAudio(w, r, "audio/wav", hdr)
}

func (s *Server) handleLiveMP3(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Broadcaster == nil {
		http.Error(w, "system audio stream is not active", http.StatusNotFound)
		return
	}
	s.streamLiveAudio(w, r, "audio/mpeg", nil)
}

func (s *Server) streamLiveAudio(w http.ResponseWriter, r *http.Request, contentType string, preamble []byte) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Connection", "keep-alive")

	if len(preamble) > 0 {
		if _, err := w.Write(preamble); err != nil {
			return
		}
		flusher.Flush()
	}

	ch := s.cfg.Broadcaster.Subscribe()
	defer s.cfg.Broadcaster.Unsubscribe(ch)

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleLiveHLS(w http.ResponseWriter, r *http.Request) {
	hlsDir := ""
	if s.cfg.Broadcaster != nil && s.cfg.Broadcaster.HLSDir() != "" {
		hlsDir = s.cfg.Broadcaster.HLSDir()
	} else if s.cfg.MediaHLS != nil && s.cfg.MediaHLS.Dir() != "" {
		hlsDir = s.cfg.MediaHLS.Dir()
	}
	if hlsDir == "" {
		http.NotFound(w, r)
		return
	}

	name := r.URL.Path
	switch {
	case strings.HasPrefix(name, "/stream/hls/"):
		name = strings.TrimPrefix(name, "/stream/hls/")
	case strings.HasPrefix(name, "/hls/"):
		name = strings.TrimPrefix(name, "/hls/")
	}
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		http.Error(w, "invalid hls path", http.StatusBadRequest)
		return
	}
	fullPath := filepath.Join(hlsDir, name)

	// Wait briefly for live.m3u8 right after startup or track switch
	if strings.HasSuffix(name, ".m3u8") {
		deadline := time.Now().Add(4 * time.Second)
		for {
			if _, err := os.Stat(fullPath); err == nil {
				break
			}
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	} else if strings.HasSuffix(name, ".ts") {
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Cache-Control", "public, max-age=10")
	}
	http.ServeFile(w, r, fullPath)
}

func (s *Server) handleClientMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		TrackID  int     `json:"trackId"`
		Duration float64 `json:"duration"`
		Ended    bool    `json:"ended"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if payload.Duration > 0 {
		s.cfg.Engine.ReportTrackDuration(payload.TrackID, payload.Duration)
	}
	if payload.Ended {
		s.cfg.Engine.ReportTrackEnded(payload.TrackID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleControlAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.validToken(strings.TrimSpace(payload.Token)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Неверный токен управления"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     tokenCookieName,
		Value:    strings.TrimSpace(payload.Token),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400 * 7,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "isHost": true})
}

func (s *Server) handleControlAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.canControlPlayback(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Нет доступа к управлению эфиром"})
		return
	}

	var req struct {
		Action   string  `json:"action"`
		Position float64 `json:"position"`
		Delta    float64 `json:"delta"`
		TrackID  int     `json:"trackId"`
		Enabled  *bool   `json:"enabled"`
		Mode     string  `json:"mode"`
		Rate     float64 `json:"rate"`
		Volume   *int    `json:"volume"`
		Quality  string  `json:"quality"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	var snap player.Snapshot
	switch req.Action {
	case "play":
		snap = s.cfg.Engine.Play()
	case "pause":
		snap = s.cfg.Engine.Pause()
	case "toggle":
		snap = s.cfg.Engine.TogglePlay()
	case "next":
		snap = s.cfg.Engine.Next()
	case "prev":
		snap = s.cfg.Engine.Prev()
	case "restart":
		snap = s.cfg.Engine.Restart()
	case "seek":
		snap = s.cfg.Engine.Seek(req.Position)
	case "seek_by":
		snap = s.cfg.Engine.SeekBy(req.Delta)
	case "select":
		snap = s.cfg.Engine.SelectTrack(req.TrackID)
	case "shuffle":
		if req.Enabled != nil {
			snap = s.cfg.Engine.SetShuffle(*req.Enabled)
		} else {
			snap = s.cfg.Engine.ToggleShuffle()
		}
	case "repeat":
		if req.Mode != "" {
			snap = s.cfg.Engine.SetRepeat(player.RepeatMode(req.Mode))
		} else {
			snap = s.cfg.Engine.CycleRepeat()
		}
	case "rate":
		snap = s.cfg.Engine.SetRate(req.Rate)
	case "volume":
		if req.Volume != nil {
			snap = s.cfg.Engine.SetVolume(*req.Volume)
		} else {
			snap = s.cfg.Engine.Snapshot()
		}
	case "volume_by":
		snap = s.cfg.Engine.AdjustVolume(int(req.Delta))
	case "mute":
		if req.Enabled != nil {
			snap = s.cfg.Engine.SetMuted(*req.Enabled)
		} else {
			snap = s.cfg.Engine.ToggleMute()
		}
	case "quality":
		if req.Quality != "" {
			if q, ok := player.ParseQuality(req.Quality); ok {
				snap = s.cfg.Engine.SetQuality(q)
			} else {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid quality preset"})
				return
			}
		} else {
			snap = s.cfg.Engine.CycleQuality()
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
		return
	}

	if s.cfg.Broadcaster != nil {
		s.cfg.Broadcaster.SetPaused(!snap.Playing || snap.Muted)
	}

	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleClientName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		ClientID string `json:"clientId"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cid := strings.TrimSpace(payload.ClientID)
	if cid == "" {
		cid = s.extractClientID(r)
	}
	if cid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "clientId required"})
		return
	}
	s.cfg.Engine.SetViewerName(cid, payload.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleHostViewers(w http.ResponseWriter, r *http.Request) {
	if !s.isHostAuthorized(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Доступно только хосту сервера"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"viewers": s.cfg.Engine.ListViewers(),
	})
}

func (s *Server) handleHostViewerPermission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.isHostAuthorized(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Доступно только хосту сервера"})
		return
	}
	var payload struct {
		ClientID string `json:"clientId"`
		Allow    bool   `json:"allow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if strings.TrimSpace(payload.ClientID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "clientId required"})
		return
	}
	s.cfg.Engine.SetViewerControl(payload.ClientID, payload.Allow)
	writeJSON(w, http.StatusOK, map[string]any{
		"viewers": s.cfg.Engine.ListViewers(),
	})
}

func (s *Server) handleHostRevokeAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.isHostAuthorized(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Доступно только хосту сервера"})
		return
	}
	revoked := s.cfg.Engine.RevokeAllViewers()
	writeJSON(w, http.StatusOK, map[string]any{
		"revoked": revoked,
		"viewers": s.cfg.Engine.ListViewers(),
	})
}

func (s *Server) handleHostTokenless(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.isHostAuthorized(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Доступно только хосту сервера"})
		return
	}
	var payload struct {
		Enabled *bool `json:"enabled"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload)
	}
	var snap player.Snapshot
	if payload.Enabled != nil {
		snap = s.cfg.Engine.SetTokenlessGranted(*payload.Enabled)
	} else {
		snap = s.cfg.Engine.ToggleTokenlessGranted()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tokenlessGranted": snap.TokenlessGranted,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
