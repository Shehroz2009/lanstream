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
