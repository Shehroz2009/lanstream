package term

import (
	"testing"

	"lanstream/internal/media"
	"lanstream/internal/player"
)

func TestRawJumpSearchAndCommandModes(t *testing.T) {
	eng := player.NewEngine(player.Config{
		Mode: player.ModeMedia,
		Tracks: []media.Track{
			{ID: 0, Title: "Alpha Rock", FileName: "alpha.mp3", Kind: media.KindAudio, Duration: 100},
			{ID: 1, Title: "Beta Jazz", FileName: "beta.mp3", Kind: media.KindAudio, Duration: 120},
			{ID: 2, Title: "Gamma Rock", FileName: "gamma.mp3", Kind: media.KindAudio, Duration: 140},
		},
		AutoPlay: true,
	})
	defer eng.Close()

	// Register viewer #2 to ensure typing "go 2" never accidentally toggles viewer #2
	eng.RegisterViewer("v2", "198.51.100.2", "Phone", "Test")
	ctrl := NewController(eng, nil, nil)

	// 1. Typing "go 2\r" in raw mode enters jump mode on 'g', ignores 'o'/' ', and jumps to track #2
	for _, seq := range [][]byte{[]byte("g"), []byte("o"), []byte(" "), []byte("2"), []byte("\r")} {
		ctrl.handleKeySeq(seq)
	}
	if got := eng.Snapshot().Cursor; got != 1 {
		t.Fatalf("expected cursor 1 (track #2) after g o 2, got %d", got)
	}
	if eng.CanViewerControl("v2") {
		t.Fatal("typing 'go 2' must not toggle viewer #2 control permission")
	}

	// 2. Typing "/beta\r" finds unique match and jumps straight to track #2 ("Beta Jazz")
	ctrl.handleKeySeq([]byte("/"))
	ctrl.handleKeySeq([]byte("beta\r"))
	if got := eng.Snapshot().Cursor; got != 1 {
		t.Fatalf("expected cursor 1 after /beta, got %d", got)
	}

	// Multi-match search "/rock\r" leaves cursor intact without panic
	ctrl.handleKeySeq([]byte("/"))
	ctrl.handleKeySeq([]byte("rock\r"))
	if got := eng.Snapshot().Cursor; got != 1 {
		t.Fatalf("expected cursor unchanged after multi-match /rock, got %d", got)
	}

	// 3. Typing ":go 3\r" executes line command and jumps to track #3
	ctrl.handleKeySeq([]byte(":"))
	ctrl.handleKeySeq([]byte("go 3\r"))
	if got := eng.Snapshot().Cursor; got != 2 {
		t.Fatalf("expected cursor 2 (track #3) after :go 3, got %d", got)
	}
}
