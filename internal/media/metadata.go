package media

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Kind distinguishes audio and video streams.
type Kind string

const (
	KindAudio Kind = "audio"
	KindVideo Kind = "video"
)

// Track represents a single playable local media item.
type Track struct {
	ID            int     `json:"id"`
	Path          string  `json:"-"`
	FileName      string  `json:"fileName"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist,omitempty"`
	Album         string  `json:"album,omitempty"`
	Kind          Kind    `json:"kind"`
	MimeType      string  `json:"mimeType"`
	Duration      float64 `json:"duration"` // seconds, 0 if unknown
	Size          int64   `json:"size"`
	NeedsTranscode bool   `json:"needsTranscode"`
}

var audioExts = map[string]struct {
	mime           string
	needsTranscode bool
}{
	".mp3":  {"audio/mpeg", false},
	".wav":  {"audio/wav", false},
	".ogg":  {"audio/ogg", false},
	".oga":  {"audio/ogg", false},
	".m4a":  {"audio/mp4", false},
	".aac":  {"audio/aac", false},
	".flac": {"audio/flac", false},
	".opus": {"audio/ogg", false},
	".wma":  {"audio/x-ms-wma", true},
	".aiff": {"audio/aiff", true},
	".aif":  {"audio/aiff", true},
	".weba": {"audio/webm", false},
}

var videoExts = map[string]struct {
	mime           string
	needsTranscode bool
}{
	".mp4":  {"video/mp4", false},
	".m4v":  {"video/mp4", false},
	".webm": {"video/webm", false},
	".mov":  {"video/quicktime", false},
	".ogv":  {"video/ogg", false},
	".mkv":  {"video/x-matroska", true},
	".avi":  {"video/x-msvideo", true},
	".ts":   {"video/mp2t", true},
	".flv":  {"video/x-flv", true},
	".wmv":  {"video/x-ms-wmv", true},
	".3gp":  {"video/3gpp", true},
	".mpg":  {"video/mpeg", true},
	".mpeg": {"video/mpeg", true},
	".mts":  {"video/mp2t", true},
	".m2ts": {"video/mp2t", true},
}

// ClassifyExtension returns media kind, MIME type, whether transcoding is recommended, and ok.
func ClassifyExtension(ext string) (Kind, string, bool, bool) {
	ext = strings.ToLower(ext)
	if info, ok := audioExts[ext]; ok {
		return KindAudio, info.mime, info.needsTranscode, true
	}
	if info, ok := videoExts[ext]; ok {
		return KindVideo, info.mime, info.needsTranscode, true
	}
	return "", "", false, false
}

// ProbeTrack inspects a local media file using pure-Go parsers with optional ffprobe enrichment.
func ProbeTrack(id int, fullPath string, useFFprobe bool) (Track, bool) {
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		return Track{}, false
	}

	ext := strings.ToLower(filepath.Ext(fullPath))
	kind, mime, needsTranscode, ok := ClassifyExtension(ext)
	if !ok {
		return Track{}, false
	}

	baseName := filepath.Base(fullPath)
	cleanTitle := strings.TrimSuffix(baseName, filepath.Ext(baseName))
	cleanTitle = strings.ReplaceAll(cleanTitle, "_", " ")

	t := Track{
		ID:             id,
		Path:           fullPath,
		FileName:       baseName,
		Title:          cleanTitle,
		Kind:           kind,
		MimeType:       mime,
		Size:           info.Size(),
		NeedsTranscode: needsTranscode,
	}

	// Pure-Go metadata & duration probing (works with zero external dependencies)
	switch ext {
	case ".wav":
		t.Duration = probeWAVDuration(fullPath)
	case ".flac":
		probeFLAC(fullPath, &t)
	case ".mp3":
		probeMP3(fullPath, &t)
	case ".mp4", ".m4a", ".m4v", ".mov":
		t.Duration = probeMP4Duration(fullPath)
	case ".ogg", ".oga", ".opus", ".ogv":
		t.Duration = probeOGGDuration(fullPath)
	}

	// Optional ffprobe enrichment when installed (handles MKV, AVI, VBR MP3 tags/duration, etc.)
	if useFFprobe && (t.Duration <= 0 || t.Artist == "") {
		enrichWithFFprobe(fullPath, &t)
	}

	return t, true
}

func probeWAVDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return 0
	}

	var byteRate uint32
	var dataSize uint32

	var chunkHeader [8]byte
	for {
		if _, err := io.ReadFull(f, chunkHeader[:]); err != nil {
			break
		}
		chunkID := string(chunkHeader[0:4])
		chunkSize := binary.LittleEndian.Uint32(chunkHeader[4:8])

		switch chunkID {
		case "fmt ":
			buf := make([]byte, min(int(chunkSize), 40))
			if _, err := io.ReadFull(f, buf); err != nil {
				return 0
			}
			if len(buf) >= 12 {
				byteRate = binary.LittleEndian.Uint32(buf[8:12])
			}
			if int(chunkSize) > len(buf) {
				_, _ = f.Seek(int64(int(chunkSize)-len(buf)), io.SeekCurrent)
			}
		case "data":
			dataSize = chunkSize
			if byteRate > 0 {
				return float64(dataSize) / float64(byteRate)
			}
			_, _ = f.Seek(int64(chunkSize), io.SeekCurrent)
		default:
			_, _ = f.Seek(int64(chunkSize), io.SeekCurrent)
		}
		if chunkSize%2 == 1 {
			_, _ = f.Seek(1, io.SeekCurrent)
		}
		if byteRate > 0 && dataSize > 0 {
			return float64(dataSize) / float64(byteRate)
		}
	}
	return 0
}

func probeFLAC(path string, t *Track) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "fLaC" {
		return
	}

	for {
		var hdr [4]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			break
		}
		isLast := (hdr[0] & 0x80) != 0
		blockType := hdr[0] & 0x7f
		blockLen := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])

		if blockType == 0 && blockLen >= 18 { // STREAMINFO
			buf := make([]byte, blockLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				// Bytes 10..17 contain 20-bit sample rate, 3-bit channels, 5-bit bps, 36-bit total samples
				sampleRate := uint32(buf[10])<<12 | uint32(buf[11])<<4 | uint32(buf[12])>>4
				totalSamples := uint64(buf[13]&0x0f)<<32 |
					uint64(buf[14])<<24 |
					uint64(buf[15])<<16 |
					uint64(buf[16])<<8 |
					uint64(buf[17])
				if sampleRate > 0 && totalSamples > 0 {
					t.Duration = float64(totalSamples) / float64(sampleRate)
				}
			}
		} else if blockType == 4 && blockLen > 8 && blockLen < 1<<20 { // VORBIS_COMMENT
			buf := make([]byte, blockLen)
			if _, err := io.ReadFull(f, buf); err == nil {
				parseVorbisComments(buf, t)
			}
		} else {
			if _, err := f.Seek(int64(blockLen), io.SeekCurrent); err != nil {
				break
			}
		}

		if isLast {
			break
		}
	}
}

func parseVorbisComments(buf []byte, t *Track) {
	if len(buf) < 8 {
		return
	}
	vendorLen := int(binary.LittleEndian.Uint32(buf[0:4]))
	pos := 4 + vendorLen
	if pos+4 > len(buf) {
		return
	}
	count := int(binary.LittleEndian.Uint32(buf[pos : pos+4]))
	pos += 4
	for i := 0; i < count && pos+4 <= len(buf); i++ {
		cLen := int(binary.LittleEndian.Uint32(buf[pos : pos+4]))
		pos += 4
		if cLen < 0 || pos+cLen > len(buf) {
			break
		}
		kv := string(buf[pos : pos+cLen])
		pos += cLen
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "TITLE":
			if strings.TrimSpace(v) != "" {
				t.Title = strings.TrimSpace(v)
			}
		case "ARTIST":
			t.Artist = strings.TrimSpace(v)
		case "ALBUM":
			t.Album = strings.TrimSpace(v)
		}
	}
}

func probeMP3(path string, t *Track) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	var audioStart int64
	var id3Hdr [10]byte
	if _, err := io.ReadFull(f, id3Hdr[:]); err == nil && string(id3Hdr[0:3]) == "ID3" {
		verMajor := id3Hdr[3]
		tagSize := int64(id3Hdr[6]&0x7f)<<21 | int64(id3Hdr[7]&0x7f)<<14 | int64(id3Hdr[8]&0x7f)<<7 | int64(id3Hdr[9]&0x7f)
		audioStart = 10 + tagSize
		if tagSize > 0 && tagSize < 2<<20 && (verMajor == 3 || verMajor == 4) {
			tagData := make([]byte, tagSize)
			if _, err := io.ReadFull(f, tagData); err == nil {
				parseID3v2Frames(tagData, verMajor, t)
			}
		}
	}

	if _, err := f.Seek(audioStart, io.SeekStart); err != nil {
		return
	}

	// Read first 8KB to locate first valid MPEG audio frame header
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	buf = buf[:n]

	bitrateTableV1L3 := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	bitrateTableV2L3 := [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	sampleRateV1 := [...]int{44100, 48000, 32000, 0}
	sampleRateV2 := [...]int{22050, 24000, 16000, 0}
	sampleRateV25 := [...]int{11025, 12000, 8000, 0}

	for i := 0; i+4 <= len(buf); i++ {
		if buf[i] != 0xff || (buf[i+1]&0xe0) != 0xe0 {
			continue
		}
		versionBits := (buf[i+1] >> 3) & 0x03
		layerBits := (buf[i+1] >> 1) & 0x03
		bitrateIdx := (buf[i+2] >> 4) & 0x0f
		srIdx := (buf[i+2] >> 2) & 0x03
		channelMode := (buf[i+3] >> 6) & 0x03

		if versionBits == 1 || layerBits != 1 || bitrateIdx == 0 || bitrateIdx == 15 || srIdx == 3 {
			continue
		}

		var bitrateKbps, sampleRate, samplesPerFrame int
		switch versionBits {
		case 3: // MPEG 1
			bitrateKbps = bitrateTableV1L3[bitrateIdx]
			sampleRate = sampleRateV1[srIdx]
			samplesPerFrame = 1152
		case 2: // MPEG 2
			bitrateKbps = bitrateTableV2L3[bitrateIdx]
			sampleRate = sampleRateV2[srIdx]
			samplesPerFrame = 576
		case 0: // MPEG 2.5
			bitrateKbps = bitrateTableV2L3[bitrateIdx]
			sampleRate = sampleRateV25[srIdx]
			samplesPerFrame = 576
		}
		if bitrateKbps == 0 || sampleRate == 0 {
			continue
		}

		// Check Xing / Info VBR header
		sideInfoLen := 32
		if versionBits == 3 {
			if channelMode == 3 { // mono
				sideInfoLen = 17
			}
		} else {
			if channelMode == 3 {
				sideInfoLen = 9
			} else {
				sideInfoLen = 17
			}
		}
		xingPos := i + 4 + sideInfoLen
		if xingPos+12 <= len(buf) && (string(buf[xingPos:xingPos+4]) == "Xing" || string(buf[xingPos:xingPos+4]) == "Info") {
			flags := binary.BigEndian.Uint32(buf[xingPos+4 : xingPos+8])
			if (flags & 0x01) != 0 {
				frames := binary.BigEndian.Uint32(buf[xingPos+8 : xingPos+12])
				if frames > 0 {
					t.Duration = float64(uint64(frames)*uint64(samplesPerFrame)) / float64(sampleRate)
					return
				}
			}
		}

		// Fallback to CBR duration estimate
		audioBytes := t.Size - audioStart - int64(i)
		if audioBytes > 0 {
			t.Duration = float64(audioBytes*8) / float64(bitrateKbps*1000)
		}
		return
	}
}

func parseID3v2Frames(data []byte, verMajor byte, t *Track) {
	pos := 0
	for pos+10 <= len(data) {
		frameID := string(data[pos : pos+4])
		if frameID[0] == 0 {
			break
		}
		var frameSize int
		if verMajor == 4 {
			frameSize = int(data[pos+4]&0x7f)<<21 | int(data[pos+5]&0x7f)<<14 | int(data[pos+6]&0x7f)<<7 | int(data[pos+7]&0x7f)
		} else {
			frameSize = int(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		}
		pos += 10
		if frameSize <= 0 || pos+frameSize > len(data) {
			break
		}
		payload := data[pos : pos+frameSize]
		pos += frameSize

		if frameID == "TIT2" || frameID == "TPE1" || frameID == "TALB" {
			val := decodeID3Text(payload)
			if val == "" {
				continue
			}
			switch frameID {
			case "TIT2":
				t.Title = val
			case "TPE1":
				t.Artist = val
			case "TALB":
				t.Album = val
			}
		}
	}
}

func decodeID3Text(payload []byte) string {
	if len(payload) < 2 {
		return ""
	}
	enc := payload[0]
	raw := payload[1:]
	switch enc {
	case 0, 3: // ISO-8859-1 or UTF-8
		return strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
	case 1, 2: // UTF-16 with or without BOM
		if len(raw) < 2 {
			return ""
		}
		le := false
		if raw[0] == 0xff && raw[1] == 0xfe {
			le = true
			raw = raw[2:]
		} else if raw[0] == 0xfe && raw[1] == 0xff {
			raw = raw[2:]
		}
		u16 := make([]rune, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			var v uint16
			if le {
				v = binary.LittleEndian.Uint16(raw[i : i+2])
			} else {
				v = binary.BigEndian.Uint16(raw[i : i+2])
			}
			if v == 0 {
				break
			}
			u16 = append(u16, rune(v))
		}
		return strings.TrimSpace(string(u16))
	}
	return ""
}

func probeMP4Duration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return 0
	}
	return scanMP4Boxes(f, 0, info.Size())
}

func scanMP4Boxes(f *os.File, offset, end int64) float64 {
	var hdr [8]byte
	for offset+8 <= end {
		if _, err := f.ReadAt(hdr[:], offset); err != nil {
			return 0
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		headerLen := int64(8)

		if size == 1 {
			var ext [8]byte
			if _, err := f.ReadAt(ext[:], offset+8); err != nil {
				return 0
			}
			size = int64(binary.BigEndian.Uint64(ext[:]))
			headerLen = 16
		} else if size == 0 {
			size = end - offset
		}
		if size < headerLen || offset+size > end {
			return 0
		}

		switch boxType {
		case "moov":
			if d := scanMP4Boxes(f, offset+headerLen, offset+size); d > 0 {
				return d
			}
		case "mvhd":
			buf := make([]byte, min(int(size-headerLen), 32))
			if _, err := f.ReadAt(buf, offset+headerLen); err == nil && len(buf) >= 20 {
				version := buf[0]
				if version == 0 && len(buf) >= 20 {
					timescale := binary.BigEndian.Uint32(buf[12:16])
					duration := binary.BigEndian.Uint32(buf[16:20])
					if timescale > 0 {
						return float64(duration) / float64(timescale)
					}
				} else if version == 1 && len(buf) >= 32 {
					timescale := binary.BigEndian.Uint32(buf[20:24])
					duration := binary.BigEndian.Uint64(buf[24:32])
					if timescale > 0 {
						return float64(duration) / float64(timescale)
					}
				}
			}
		}
		offset += size
	}
	return 0
}

func probeOGGDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	// Read first 4KB for sample rate (Vorbis or Opus)
	head := make([]byte, 4096)
	n, _ := f.Read(head)
	head = head[:n]

	var sampleRate uint32
	if idx := bytes.Index(head, []byte("\x01vorbis")); idx >= 0 && idx+16 <= len(head) {
		sampleRate = binary.LittleEndian.Uint32(head[idx+12 : idx+16])
	} else if bytes.Contains(head, []byte("OpusHead")) {
		sampleRate = 48000 // Opus granule position is always 48kHz
	}
	if sampleRate == 0 {
		return 0
	}

	// Read last 64KB to find the last OggS page granule position
	info, err := f.Stat()
	if err != nil {
		return 0
	}
	tailSize := min(info.Size(), int64(65536))
	tail := make([]byte, tailSize)
	if _, err := f.ReadAt(tail, info.Size()-tailSize); err != nil {
		return 0
	}

	idx := bytes.LastIndex(tail, []byte("OggS"))
	if idx < 0 || idx+14 > len(tail) {
		return 0
	}
	granule := int64(binary.LittleEndian.Uint64(tail[idx+6 : idx+14]))
	if granule <= 0 {
		return 0
	}
	return float64(granule) / float64(sampleRate)
}

type ffprobeOutput struct {
	Format struct {
		Duration string            `json:"duration"`
		Tags     map[string]string `json:"tags"`
	} `json:"format"`
}

func enrichWithFFprobe(path string, t *Track) {
	cmd := exec.Command("ffprobe",
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		path,
	)
	out, err := cmd.Output()
	if err != nil {
		return
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return
	}
	if t.Duration <= 0 && parsed.Format.Duration != "" {
		if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 {
			t.Duration = d
		}
	}
	for k, v := range parsed.Format.Tags {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		switch strings.ToLower(k) {
		case "title":
			t.Title = v
		case "artist":
			t.Artist = v
		case "album":
			t.Album = v
		}
	}
}
