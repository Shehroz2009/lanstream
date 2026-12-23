package player

import (
	"testing"

	"lanstream/internal/media"
)

func sampleTracks() []media.Track {
	return []media.Track{
		{ID: 0, Title: "One", Kind: media.KindAudio, Duration: 100},
		{ID: 1, Title: "Two", Kind: media.KindAudio, Duration: 200},
		{ID: 2, Title: "Three", Kind: media.KindAudio, Duration: 300},
	}
}

func TestEnginePlaybackControls(t *testing.T) {
	eng := NewEngine(Config{
		Mode:     ModeMedia,
		Tracks:   sampleTracks(),
		Repeat:   RepeatAll,
		AutoPlay: true,
	})
	defer eng.Close()

	s := eng.Snapshot()
	if !s.Playing || s.CurrentTrack == nil || s.CurrentTrack.ID != 0 {
		t.Fatalf("unexpected initial snapshot: %+v", s)
	}

	// Pause & resume
	s = eng.Pause()
	if s.Playing {
		t.Fatal("expected paused")
	}
	s = eng.TogglePlay()
	if !s.Playing {
		t.Fatal("expected playing after toggle")
	}

	// Seek and SeekBy
	s = eng.Seek(40)
	if s.Position < 39.5 || s.Position > 41 {
		t.Fatalf("expected ~40s position, got %v", s.Position)
	}
	s = eng.SeekBy(15)
	if s.Position < 54 || s.Position > 56.5 {
		t.Fatalf("expected ~55s position, got %v", s.Position)
	}
	s = eng.SeekBy(-100)
	if s.Position != 0 {
		t.Fatalf("expected clamped 0s position, got %v", s.Position)
	}

	// Next / Prev wrap-around
	s = eng.Next()
	if s.CurrentTrack.ID != 1 {
		t.Fatalf("expected track 1, got %d", s.CurrentTrack.ID)
	}
	s = eng.Prev()
	if s.CurrentTrack.ID != 0 {
		t.Fatalf("expected track 0, got %d", s.CurrentTrack.ID)
	}
	s = eng.Prev()
	if s.CurrentTrack.ID != 2 {
		t.Fatalf("expected wrap to track 2, got %d", s.CurrentTrack.ID)
	}

	// Shuffle keeps current track playing at cursor 0, unshuffle restores index
	s = eng.SetShuffle(true)
	if !s.Shuffle || s.CurrentTrack.ID != 2 || s.Cursor != 0 {
		t.Fatalf("shuffle should keep track 2 at cursor 0, got %+v", s)
	}
	s = eng.SetShuffle(false)
	if s.Shuffle || s.CurrentTrack.ID != 2 || s.Cursor != 2 {
		t.Fatalf("unshuffle should restore track 2 at cursor 2, got %+v", s)
	}

	// Repeat cycle: all -> one -> off -> all
	if eng.CycleRepeat().Repeat != RepeatOne {
		t.Fatal("expected RepeatOne")
	}
	if eng.CycleRepeat().Repeat != RepeatOff {
		t.Fatal("expected RepeatOff")
	}
	if eng.CycleRepeat().Repeat != RepeatAll {
		t.Fatal("expected RepeatAll")
	}

	// Playback rate clamping
	if eng.SetRate(1.5).Rate != 1.5 {
		t.Fatal("expected 1.5x rate")
	}
	if eng.SetRate(5.0).Rate != 2.0 {
		t.Fatal("expected clamped 2.0x rate")
	}

	// Viewer counter
	if eng.AddViewer() != 1 || eng.AddViewer() != 2 || eng.RemoveViewer() != 1 {
		t.Fatal("viewer count mismatch")
	}

	// Direct queue jump
	if snap, ok := eng.SelectQueueIndex(1); !ok || snap.Cursor != 1 || snap.CurrentTrack.ID != 1 {
		t.Fatalf("expected jump to queue index 1, got ok=%v snap=%+v", ok, snap)
	}
	if _, ok := eng.SelectQueueIndex(99); ok {
		t.Fatal("expected out-of-range SelectQueueIndex to return false")
	}

	// Tokenless granted toggle
	if eng.TokenlessGranted() {
		t.Fatal("expected tokenlessGranted false by default")
	}
	if !eng.ToggleTokenlessGranted().TokenlessGranted || !eng.TokenlessGranted() {
		t.Fatal("expected tokenlessGranted true after toggle")
	}
	if eng.SetTokenlessGranted(false).TokenlessGranted {
		t.Fatal("expected tokenlessGranted false after SetTokenlessGranted(false)")
	}
}
