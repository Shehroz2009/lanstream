package hls

import (
	"strings"
	"testing"

	"lanstream/internal/media"
	"lanstream/internal/player"
)

func TestBuildMediaHLSArgs(t *testing.T) {
	video := media.Track{Path: "/tmp/movie.mp4", Kind: media.KindVideo}

	argsOrig := strings.Join(BuildMediaHLSArgs(video, 0, player.QualityOriginal, "/tmp/hls"), " ")
	for _, want := range []string{"-re", "-i /tmp/movie.mp4", "-crf 23", "-f hls", "/tmp/hls/live.m3u8"} {
		if !strings.Contains(argsOrig, want) {
			t.Fatalf("expected %q in original HLS args: %s", want, argsOrig)
		}
	}
	if strings.Contains(argsOrig, "-ss ") {
		t.Fatalf("did not expect -ss for startSec=0: %s", argsOrig)
	}

	args480 := strings.Join(BuildMediaHLSArgs(video, 33.5, player.Quality480p, "/tmp/hls"), " ")
	for _, want := range []string{"-ss 33.50", "min(480,ih)", "-b:v 1000k", "independent_segments"} {
		if !strings.Contains(args480, want) {
			t.Fatalf("expected %q in 480p HLS args: %s", want, args480)
		}
	}

	audio := media.Track{Path: "/tmp/song.flac", Kind: media.KindAudio}
	argsAudio := strings.Join(BuildMediaHLSArgs(audio, 12.0, player.QualityOriginal, "/tmp/hls"), " ")
	for _, want := range []string{"-ss 12.00", "-vn", "-c:a aac", "-b:a 192k", "/tmp/hls/live.m3u8"} {
		if !strings.Contains(argsAudio, want) {
			t.Fatalf("expected %q in audio HLS args: %s", want, argsAudio)
		}
	}
}
