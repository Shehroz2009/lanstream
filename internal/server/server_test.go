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
	req.RemoteAddr = "192.168.1.55:54321"
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for LAN viewer without token, got %d", rec.Code)
	}

	// 3. Non-localhost with valid token succeeds
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"pause"}`))
	req.RemoteAddr = "192.168.1.55:54321"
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
	eng.RegisterViewer("viewer-1", "192.168.1.10", "iPhone · Safari", "Дима")
	eng.RegisterViewer("viewer-2", "192.168.1.11", "Android · Chrome", "Аня")

	// 1. viewer-1 cannot control initially
	req := httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"next"}`))
	req.RemoteAddr = "192.168.1.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before grant, got %d", rec.Code)
	}

	// 2. viewer-1 cannot grant themselves permission
	req = httptest.NewRequest(http.MethodPost, "/api/host/viewers/permission", bytes.NewBufferString(`{"clientId":"viewer-1","allow":true}`))
	req.RemoteAddr = "192.168.1.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for self-grant, got %d", rec.Code)
	}

	// 3. Host grants control to viewer-1
	req = httptest.NewRequest(http.MethodPost, "/api/host/viewers/permission", bytes.NewBufferString(`{"clientId":"viewer-1","allow":true}`))
	req.RemoteAddr = "192.168.1.5:50000"
	req.Header.Set("X-Control-Token", "host-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on host grant, got %d", rec.Code)
	}

	// 4. viewer-1 can now control playback
	req = httptest.NewRequest(http.MethodPost, "/api/control/action", bytes.NewBufferString(`{"action":"next"}`))
	req.RemoteAddr = "192.168.1.10:40001"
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
	req.RemoteAddr = "192.168.1.11:40002"
	req.Header.Set("X-Client-Id", "viewer-2")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ungranted viewer-2, got %d", rec.Code)
	}

	// 6. Granted viewer-1 still cannot access host-only viewer management
	req = httptest.NewRequest(http.MethodGet, "/api/host/viewers", nil)
	req.RemoteAddr = "192.168.1.10:40001"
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
	req.RemoteAddr = "192.168.1.10:40001"
	req.Header.Set("X-Client-Id", "viewer-1")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after revoke-all, got %d", rec.Code)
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
