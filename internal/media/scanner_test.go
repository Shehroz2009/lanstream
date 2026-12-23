package media

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeTestWAV(t *testing.T, path string, durationSec float64) {
	t.Helper()
	sampleRate := 8000
	numSamples := int(float64(sampleRate) * durationSec)
	dataSize := numSamples * 2 // 16-bit mono

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create wav: %v", err)
	}
	defer f.Close()

	// RIFF header
	_, _ = f.Write([]byte("RIFF"))
	_ = binary.Write(f, binary.LittleEndian, uint32(36+dataSize))
	_, _ = f.Write([]byte("WAVE"))

	// fmt chunk
	_, _ = f.Write([]byte("fmt "))
	_ = binary.Write(f, binary.LittleEndian, uint32(16))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))             // PCM
	_ = binary.Write(f, binary.LittleEndian, uint16(1))             // mono
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate))    // sample rate
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate*2))  // byte rate
	_ = binary.Write(f, binary.LittleEndian, uint16(2))             // block align
	_ = binary.Write(f, binary.LittleEndian, uint16(16))            // bits per sample

	// data chunk
	_, _ = f.Write([]byte("data"))
	_ = binary.Write(f, binary.LittleEndian, uint32(dataSize))

	buf := make([]byte, dataSize)
	for i := 0; i < numSamples; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(v))
	}
	_, _ = f.Write(buf)
}

func TestLoadDirectoryAndPlaylists(t *testing.T) {
	dir := t.TempDir()
	writeTestWAV(t, filepath.Join(dir, "track10.wav"), 2.0)
	writeTestWAV(t, filepath.Join(dir, "track2.wav"), 3.5)
	writeTestWAV(t, filepath.Join(dir, "track1.wav"), 1.5)

	// Directory natural sort + WAV duration probing
	tracks, err := LoadInputs([]string{dir}, ScanOptions{Recursive: true})
	if err != nil {
		t.Fatalf("LoadInputs dir error: %v", err)
	}
	if len(tracks) != 3 {
		t.Fatalf("expected 3 tracks, got %d", len(tracks))
	}
	if tracks[0].FileName != "track1.wav" || tracks[1].FileName != "track2.wav" || tracks[2].FileName != "track10.wav" {
		t.Fatalf("unexpected natural sort order: %q, %q, %q", tracks[0].FileName, tracks[1].FileName, tracks[2].FileName)
	}
	if math.Abs(tracks[1].Duration-3.5) > 0.05 {
		t.Fatalf("expected ~3.5s duration, got %.2f", tracks[1].Duration)
	}

	// M3U playlist
	m3u := filepath.Join(dir, "list.m3u")
	_ = os.WriteFile(m3u, []byte("#EXTM3U\ntrack10.wav\ntrack1.wav\n"), 0644)
	m3uTracks, err := LoadInputs([]string{m3u}, ScanOptions{})
	if err != nil || len(m3uTracks) != 2 || m3uTracks[0].FileName != "track10.wav" {
		t.Fatalf("unexpected m3u tracks: err=%v tracks=%+v", err, m3uTracks)
	}

	// PLS playlist
	pls := filepath.Join(dir, "list.pls")
	_ = os.WriteFile(pls, []byte("[playlist]\nFile2=track1.wav\nFile1=track2.wav\nNumberOfEntries=2\n"), 0644)
	plsTracks, err := LoadInputs([]string{pls}, ScanOptions{})
	if err != nil || len(plsTracks) != 2 || plsTracks[0].FileName != "track2.wav" {
		t.Fatalf("unexpected pls tracks: err=%v tracks=%+v", err, plsTracks)
	}

	// JSON playlist
	js := filepath.Join(dir, "list.json")
	_ = os.WriteFile(js, []byte(`{"tracks":["track2.wav","track10.wav"]}`), 0644)
	jsTracks, err := LoadInputs([]string{js}, ScanOptions{})
	if err != nil || len(jsTracks) != 2 || jsTracks[1].FileName != "track10.wav" {
		t.Fatalf("unexpected json tracks: err=%v tracks=%+v", err, jsTracks)
	}

	// M3U with #EXTINF custom title and folder entry
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestWAV(t, filepath.Join(sub, "sub1.wav"), 1.0)
	extM3U := filepath.Join(dir, "ext.m3u8")
	_ = os.WriteFile(extM3U, []byte("#EXTM3U\n#EXTINF:2,My Custom Title\ntrack10.wav\nsub\n"), 0644)
	extTracks, err := LoadInputs([]string{extM3U}, ScanOptions{Recursive: true})
	if err != nil || len(extTracks) != 2 {
		t.Fatalf("unexpected ext m3u tracks: err=%v tracks=%+v", err, extTracks)
	}
	if extTracks[0].Title != "My Custom Title" {
		t.Fatalf("expected #EXTINF custom title, got %q", extTracks[0].Title)
	}
	if extTracks[1].FileName != "sub1.wav" {
		t.Fatalf("expected expanded folder track sub1.wav, got %q", extTracks[1].FileName)
	}

	// Newly added media extensions
	for _, ext := range []string{".3gp", ".mpg", ".mpeg", ".mts", ".m2ts", ".weba"} {
		if _, _, _, ok := ClassifyExtension(ext); !ok {
			t.Fatalf("expected extension %s to be supported", ext)
		}
	}
}
