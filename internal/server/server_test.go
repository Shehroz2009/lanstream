package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lanstream/internal/media"
	"lanstream/internal/player"
	"lanstream/web"
)

func TestServerAuthAndMediaEndpoints(t *testing.T) {
	dir := t.TempDir()
	sampleFile := filepath.Join(dir, "demo.mp3")
	payload := bytes.Repeat([]byte("A"), 2048)
	if err := os.WriteFile(sampleFile, payload, 0644); err != nil {
		t.Fatal(err)
	}

	eng := player.NewEngine(player.Config{
		Mode: ModeMediaOrDefault(),
		Tracks: []media.Track{
			{ID: 0, Path: sampleFile, FileName: "demo.mp3", Title: "Demo", Kind: media.KindAudio, MimeType: "audio/mpeg", Duration: 60},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	srv := New(Config{
		Engine:                eng,
		StaticFS:              web.StaticFS(),
		HostToken:             "secret123",
		AllowLocalhostControl: true,
		Port:                  8080,
	})

	// 1. Viewer page serves HTML
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("LANStream")) {
		t.Fatalf("expected index HTML, got %d", rec.Code)
	}

	// 2. Non-localhost control action without token must be forbidden
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"pause"}`))
	req.RemoteAddr = "198.51.100.55:54321"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for LAN viewer without token, got %d", rec.Code)
	}

	// 3. Non-localhost with valid token succeeds
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"pause"}`))
	req.RemoteAddr = "198.51.100.55:54321"
	req.Header.Set("X-Control-Token", "secret123")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d", rec.Code)
	}
	var snap player.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil || snap.Playing {
		t.Fatalf("expected paused snapshot, got err=%v snap=%+v", err, snap)
	}

	// 4. Localhost control succeeds without token when AllowLocalhostControl is true
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"play"}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for localhost host, got %d", rec.Code)
	}

	// 5. HTTP Range request for media file returns 206 Partial Content
	req = httptest.NewRequest(http.MethodGet, "/api/media/0", nil)
	req.Header.Set("Range", "bytes=0-127")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 128 {
		t.Fatalf("expected 206 with 128 bytes, got %d len=%d", rec.Code, rec.Body.Len())
	}
}

func ModeMediaOrDefault() player.Mode {
	return player.ModeMedia
}

func TestViewerGrantAndRevokePermissions(t *testing.T) {
	eng := player.NewEngine(player.Config{
		Mode: player.ModeMedia,
		Tracks: []media.Track{
			{ID: 0, Title: "Track A", Kind: media.KindAudio, Duration: 120},
			{ID: 1, Title: "Track B", Kind: media.KindAudio, Duration: 120},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	srv := New(Config{
		Engine:                eng,
		StaticFS:              web.StaticFS(),
		HostToken:             "host-secret",
		AllowLocalhostControl: true,
		Port:                  8080,
	})

	// Register two LAN viewers
	eng.RegisterViewer("viewer-1", "198.51.100.10", "iPhone · Safari", "Дима")
	eng.RegisterViewer("viewer-2", "198.51.100.11", "Android · Chrome", "Аня")

	// 1. viewer-1 cannot control initially
	req := httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"next"}`))
	req.RemoteAddr = "198.51.100.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before grant, got %d", rec.Code)
	}

	// 2. viewer-1 cannot grant themselves permission
	req = httptest.NewRequest(http.MethodPost, "/api/host/viewers/permission", bytes.NewBufferString(`{"clientId":"viewer-1","allow":true}`))
	req.RemoteAddr = "198.51.100.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for self-grant, got %d", rec.Code)
	}

	// 3. Host grants control to viewer-1
	req = httptest.NewRequest(http.MethodPost, "/api/host/viewers/permission", bytes.NewBufferString(`{"clientId":"viewer-1","allow":true}`))
	req.RemoteAddr = "203.0.113.5:50000"
	req.Header.Set("X-Control-Token", "host-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on host grant, got %d", rec.Code)
	}

	// 4. viewer-1 can now control playback
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"next"}`))
	req.RemoteAddr = "198.51.100.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for granted viewer-1, got %d", rec.Code)
	}
	if eng.Snapshot().CurrentTrack.ID != 1 {
		t.Fatalf("expected track 1 after viewer-1 next")
	}

	// 5. viewer-2 is still forbidden
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"pause"}`))
	req.RemoteAddr = "198.51.100.11:40002"
	req.Header.Set("X-Client-Id", "viewer-2")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ungranted viewer-2, got %d", rec.Code)
	}

	// 6. Granted viewer-1 still cannot access host-only viewer management
	req = httptest.NewRequest(http.MethodGet, "/api/host/viewers", nil)
	req.RemoteAddr = "198.51.100.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for granted viewer accessing /api/host/viewers, got %d", rec.Code)
	}

	// 7. Host revokes all -> viewer-1 loses access immediately
	req = httptest.NewRequest(http.MethodPost, "/api/host/viewers/revoke-all", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on revoke-all, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"pause"}`))
	req.RemoteAddr = "198.51.100.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after revoke-all, got %d", rec.Code)
	}
}

func TestCORSAndTokenlessAutoRedirect(t *testing.T) {
	eng := player.NewEngine(player.Config{
		Mode: player.ModeMedia,
		Tracks: []media.Track{
			{ID: 0, Title: "Track A", Kind: media.KindAudio, Duration: 120},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	srv := New(Config{
		Engine:                eng,
		StaticFS:              web.StaticFS(),
		HostToken:             "host-secret",
		AllowLocalhostControl: true,
		Port:                  8080,
	})

	// 1. CORS headers & OPTIONS preflight
	req := httptest.NewRequest(http.MethodOptions, "/api/state", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on OPTIONS, got %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected CORS *, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. Host localhost GET / auto-redirects to /control; GET /?view=1 stays 200
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/control" {
		t.Fatalf("expected 302 -> /control for host, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	req = httptest.NewRequest(http.MethodGet, "/?view=1", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for host /?view=1, got %d", rec.Code)
	}

	// 3. Remote viewer with valid token cookie redirects to /control
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.20:40000"
	req.AddCookie(&http.Cookie{Name: tokenCookieName, Value: "host-secret"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/control" {
		t.Fatalf("expected 302 -> /control for token cookie, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// 4. Grant viewer-abc, keep tokenless=false -> no redirect yet
	eng.SetViewerControl("viewer-abc", true)
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.21:40001"
	req.AddCookie(&http.Cookie{Name: clientIDCookieName, Value: "viewer-abc"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 while tokenless=false, got %d", rec.Code)
	}

	// 5. Non-host cannot enable tokenless
	req = httptest.NewRequest(http.MethodPost, "/api/host/tokenless", bytes.NewBufferString(`{"enabled":true}`))
	req.RemoteAddr = "198.51.100.21:40001"
	req.Header.Set("X-Client-Id", "viewer-abc")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-host toggling tokenless, got %d", rec.Code)
	}

	// 6. Host enables tokenless -> granted viewer-abc redirects to /control, ungranted stays 200
	req = httptest.NewRequest(http.MethodPost, "/api/host/tokenless", bytes.NewBufferString(`{"enabled":true}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !eng.TokenlessGranted() {
		t.Fatalf("expected host tokenless toggle 200/true, got %d / %v", rec.Code, eng.TokenlessGranted())
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.21:40001"
	req.AddCookie(&http.Cookie{Name: clientIDCookieName, Value: "viewer-abc"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/control" {
		t.Fatalf("expected 302 -> /control for tokenless granted viewer, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	req = httptest.NewRequest(http.MethodGet, "/api/whoami", nil)
	req.RemoteAddr = "198.51.100.21:40001"
	req.AddCookie(&http.Cookie{Name: clientIDCookieName, Value: "viewer-abc"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var who map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &who); err != nil {
		t.Fatal(err)
	}
	if who["canOpenControl"] != true || who["tokenlessGranted"] != true || who["isHost"] != false {
		t.Fatalf("unexpected whoami for tokenless granted viewer: %+v", who)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.22:40002"
	req.AddCookie(&http.Cookie{Name: clientIDCookieName, Value: "stranger"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for ungranted viewer even when tokenless=true, got %d", rec.Code)
	}
}

func TestMediaStreamingRangeCapAndNoCache(t *testing.T) {
	dir := t.TempDir()
	// 1) Audio file: 2 MB over 40s => 50 KB/s => 5s chunk = 250 KB (256000 bytes)
	bigAudio := filepath.Join(dir, "big.mp3")
	audioSize := 2 * 1024 * 1024
	if err := os.WriteFile(bigAudio, bytes.Repeat([]byte("X"), audioSize), 0644); err != nil {
		t.Fatal(err)
	}

	// 2) High-bitrate video: 10 MB over 10s => 1 MB/s => 5s chunk = 5 MB (5242880 bytes)
	hdVideo := filepath.Join(dir, "uhd.mp4")
	videoSize := 10 * 1024 * 1024
	if err := os.WriteFile(hdVideo, bytes.Repeat([]byte("V"), videoSize), 0644); err != nil {
		t.Fatal(err)
	}

	eng := player.NewEngine(player.Config{
		Mode: player.ModeMedia,
		Tracks: []media.Track{
			{ID: 0, Path: bigAudio, FileName: "big.mp3", Title: "Big", Kind: media.KindAudio, MimeType: "audio/mpeg", Duration: 40},
			{ID: 1, Path: hdVideo, FileName: "uhd.mp4", Title: "UHD", Kind: media.KindVideo, MimeType: "video/mp4", Duration: 10},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	srv := New(Config{
		Engine:       eng,
		StaticFS:     web.StaticFS(),
		ChunkSeconds: 5.0,
		Port:         8080,
	})

	// Audio open-ended Range: bytes=0- => exact 5 seconds = 2 MB / 40s * 5s = 262144 bytes
	req := httptest.NewRequest(http.MethodGet, "/api/media/0", nil)
	req.Header.Set("Range", "bytes=0-")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", rec.Code)
	}
	expectedAudioChunk := int64(audioSize) * 5 / 40
	if int64(rec.Body.Len()) != expectedAudioChunk {
		t.Fatalf("expected 5s audio chunk %d bytes, got %d", expectedAudioChunk, rec.Body.Len())
	}
	cc := rec.Header().Get("Cache-Control")
	if !bytes.Contains([]byte(cc), []byte("no-store")) {
		t.Fatalf("expected Cache-Control no-store, got %q", cc)
	}

	// High-bitrate video open-ended Range: bytes=0- => exact 5 seconds = 10 MB / 10s * 5s = 5 MB (not stuck at 1 MB!)
	req = httptest.NewRequest(http.MethodGet, "/api/media/1", nil)
	req.Header.Set("Range", "bytes=0-")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 for video, got %d", rec.Code)
	}
	expectedVideoChunk := int64(videoSize) * 5 / 10
	if int64(rec.Body.Len()) != expectedVideoChunk {
		t.Fatalf("expected 5s video chunk %d bytes, got %d", expectedVideoChunk, rec.Body.Len())
	}

	// Suffix range bytes=-512 must return last 512 bytes (needed for MP4 moov atom)
	req = httptest.NewRequest(http.MethodGet, "/api/media/1", nil)
	req.Header.Set("Range", "bytes=-512")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 512 {
		t.Fatalf("expected 206 with 512 suffix bytes, got %d len=%d", rec.Code, rec.Body.Len())
	}
}

func TestServerVolumeMuteAndQualityPresets(t *testing.T) {
	eng := player.NewEngine(player.Config{
		Mode: player.ModeMedia,
		Tracks: []media.Track{
			{ID: 0, Path: "/tmp/movie.mp4", Title: "Movie", Kind: media.KindVideo, Duration: 600},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	srv := New(Config{
		Engine:                eng,
		StaticFS:              web.StaticFS(),
		AllowLocalhostControl: true,
		Port:                  8080,
	})

	// Set volume to 45%
	req := httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"volume","volume":45}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || eng.Snapshot().Volume != 45 {
		t.Fatalf("expected volume 45, got code=%d vol=%d", rec.Code, eng.Snapshot().Volume)
	}

	// Adjust volume by -10% -> 35%
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"volume_by","delta":-10}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || eng.Snapshot().Volume != 35 {
		t.Fatalf("expected volume 35, got code=%d vol=%d", rec.Code, eng.Snapshot().Volume)
	}

	// Toggle mute on/off
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"mute"}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !eng.Snapshot().Muted {
		t.Fatalf("expected muted=true, got code=%d muted=%v", rec.Code, eng.Snapshot().Muted)
	}

	// Set quality preset to 360p
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"quality","quality":"360p"}`))
	req.RemoteAddr = "127.0.0.1:50000"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || eng.Snapshot().Quality != player.Quality360p {
		t.Fatalf("expected quality 360p, got code=%d quality=%s", rec.Code, eng.Snapshot().Quality)
	}

	// Verify FFmpeg preset args for 360p video and audio-only mode
	videoTrack := media.Track{Path: "/tmp/movie.mp4", Kind: media.KindVideo}
	args360, ct360 := buildTranscodeArgs(videoTrack, 42.5, player.Quality360p)
	if ct360 != "video/mp4" {
		t.Fatalf("expected video/mp4 for 360p, got %s", ct360)
	}
	joined := string(bytes.Join(toByteSlices(args360), []byte(" ")))
	if !bytes.Contains([]byte(joined), []byte("min(360,ih)")) || !bytes.Contains([]byte(joined), []byte("-ss 42.50")) {
		t.Fatalf("unexpected 360p ffmpeg args: %s", joined)
	}

	argsAudio, ctAudio := buildTranscodeArgs(videoTrack, 10, player.QualityAudio)
	if ctAudio != "audio/mpeg" {
		t.Fatalf("expected audio/mpeg for audio-only preset, got %s", ctAudio)
	}
	joinedAudio := string(bytes.Join(toByteSlices(argsAudio), []byte(" ")))
	if !bytes.Contains([]byte(joinedAudio), []byte("-vn")) || !bytes.Contains([]byte(joinedAudio), []byte("96k")) {
		t.Fatalf("unexpected audio-only ffmpeg args: %s", joinedAudio)
	}
}

func toByteSlices(ss []string) [][]byte {
	out := make([][]byte, len(ss))
	for i, s := range ss {
		out[i] = []byte(s)
	}
	return out
}
