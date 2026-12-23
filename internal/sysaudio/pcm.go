package sysaudio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

type wavStripReader struct {
	r       io.ReadCloser
	checked bool
	pending []byte
}

func newWAVStripReader(r io.ReadCloser) io.ReadCloser {
	return &wavStripReader{r: r}
}

func (w *wavStripReader) Read(p []byte) (int, error) {
	if len(w.pending) > 0 {
		n := copy(p, w.pending)
		w.pending = w.pending[n:]
		return n, nil
	}
	if !w.checked {
		buf := make([]byte, 4096)
		n, err := w.r.Read(buf)
		if n > 0 {
			w.checked = true
			stripped := StripWAVHeaderIfPresent(buf[:n])
			copied := copy(p, stripped)
			if copied < len(stripped) {
				w.pending = append(w.pending[:0], stripped[copied:]...)
			}
			return copied, err
		}
		return 0, err
	}
	return w.r.Read(p)
}

func (w *wavStripReader) Close() error {
	return w.r.Close()
}

var (
	ksSubtypePCM = []byte{
		0x01, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x10, 0x00,
		0x80, 0x00, 0x00, 0xaa,
		0x00, 0x38, 0x9b, 0x71,
	}
	ksSubtypeIEEEFloat = []byte{
		0x03, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x10, 0x00,
		0x80, 0x00, 0x00, 0xaa,
		0x00, 0x38, 0x9b, 0x71,
	}
)

// MakeStreamingWAVHeader builds a 44-byte RIFF/WAVE PCM header with unknown/infinite chunk sizes
// suitable for live HTTP audio/wav streaming.
func MakeStreamingWAVHeader(sampleRate, channels, bitsPerSample int) []byte {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	if channels <= 0 {
		channels = 2
	}
	if bitsPerSample <= 0 {
		bitsPerSample = 16
	}
	blockAlign := channels * (bitsPerSample / 8)
	byteRate := sampleRate * blockAlign

	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 0xFFFFFFFF)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(hdr[34:36], uint16(bitsPerSample))
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], 0xFFFFFFFF)
	return hdr
}

// ParseWaveFormat decodes a Windows WAVEFORMATEX or WAVEFORMATEXTENSIBLE byte slice
// using exact wire offsets to avoid struct alignment padding issues.
func ParseWaveFormat(buf []byte) (sampleRate, channels, bitsPerSample int, isFloat bool, err error) {
	if len(buf) < 16 {
		return 0, 0, 0, false, errors.New("WAVEFORMATEX buffer too short")
	}
	formatTag := binary.LittleEndian.Uint16(buf[0:2])
	channels = int(binary.LittleEndian.Uint16(buf[2:4]))
	sampleRate = int(binary.LittleEndian.Uint32(buf[4:8]))
	bitsPerSample = int(binary.LittleEndian.Uint16(buf[14:16]))

	switch formatTag {
	case 1: // WAVE_FORMAT_PCM
		isFloat = false
	case 3: // WAVE_FORMAT_IEEE_FLOAT
		isFloat = true
	case 0xFFFE: // WAVE_FORMAT_EXTENSIBLE
		if len(buf) < 40 {
			return 0, 0, 0, false, errors.New("WAVEFORMATEXTENSIBLE buffer too short")
		}
		subFormat := buf[24:40]
		if bytes.Equal(subFormat, ksSubtypeIEEEFloat) {
			isFloat = true
		} else if bytes.Equal(subFormat, ksSubtypePCM) {
			isFloat = false
		} else {
			return 0, 0, 0, false, fmt.Errorf("unsupported WAVEFORMATEXTENSIBLE SubFormat: %x", subFormat)
		}
	default:
		return 0, 0, 0, false, fmt.Errorf("unsupported WAVEFORMATEX tag: 0x%x", formatTag)
	}

	if sampleRate <= 0 || channels <= 0 || (bitsPerSample != 16 && bitsPerSample != 24 && bitsPerSample != 32) {
		return 0, 0, 0, false, fmt.Errorf("unsupported audio format: %dHz %dch %dbit float=%v", sampleRate, channels, bitsPerSample, isFloat)
	}
	return sampleRate, channels, bitsPerSample, isFloat, nil
}

// ConvertPCMToStereoS16LE converts interleaved PCM frames (float32, int16, int24, or int32)
// into 2-channel signed 16-bit little-endian (s16le) PCM frames.
func ConvertPCMToStereoS16LE(raw []byte, srcChannels, bitsPerSample int, isFloat bool) []byte {
	if srcChannels <= 0 {
		return nil
	}
	bytesPerSample := bitsPerSample / 8
	if bytesPerSample <= 0 {
		return nil
	}
	frameBytes := srcChannels * bytesPerSample
	if frameBytes <= 0 || len(raw) < frameBytes {
		return nil
	}
	numFrames := len(raw) / frameBytes
	out := make([]byte, numFrames*4) // stereo s16le

	readSampleNorm := func(frame []byte, ch int) float32 {
		off := ch * bytesPerSample
		if off+bytesPerSample > len(frame) {
			return 0
		}
		if isFloat && bitsPerSample == 32 {
			bits := binary.LittleEndian.Uint32(frame[off : off+4])
			return math.Float32frombits(bits)
		}
		switch bitsPerSample {
		case 16:
			v := int16(binary.LittleEndian.Uint16(frame[off : off+2]))
			return float32(v) / 32768.0
		case 24:
			v := int32(frame[off]) | int32(frame[off+1])<<8 | int32(frame[off+2])<<16
			if v&0x00800000 != 0 {
				v |= ^0x00FFFFFF
			}
			return float32(v) / 8388608.0
		case 32:
			v := int32(binary.LittleEndian.Uint32(frame[off : off+4]))
			return float32(v) / 2147483648.0
		default:
			return 0
		}
	}

	readSampleInt16 := func(frame []byte, ch int) int16 {
		off := ch * bytesPerSample
		if off+bytesPerSample > len(frame) {
			return 0
		}
		if isFloat && bitsPerSample == 32 {
			bits := binary.LittleEndian.Uint32(frame[off : off+4])
			return clampFloatToInt16(math.Float32frombits(bits))
		}
		switch bitsPerSample {
		case 16:
			return int16(binary.LittleEndian.Uint16(frame[off : off+2]))
		case 24:
			v := int32(frame[off]) | int32(frame[off+1])<<8 | int32(frame[off+2])<<16
			if v&0x00800000 != 0 {
				v |= ^0x00FFFFFF
			}
			return int16(v >> 8)
		case 32:
			v := int32(binary.LittleEndian.Uint32(frame[off : off+4]))
			return int16(v >> 16)
		default:
			return 0
		}
	}

	for i := 0; i < numFrames; i++ {
		frame := raw[i*frameBytes : (i+1)*frameBytes]
		var left, right int16
		switch {
		case srcChannels == 1:
			s := readSampleInt16(frame, 0)
			left, right = s, s
		case srcChannels >= 6:
			// 5.1 / 7.1 surround downmix: FL/FR + 0.707*FC
			fl := readSampleNorm(frame, 0)
			fr := readSampleNorm(frame, 1)
			fc := readSampleNorm(frame, 2) * 0.70710678
			left = clampFloatToInt16(fl + fc)
			right = clampFloatToInt16(fr + fc)
		default:
			left = readSampleInt16(frame, 0)
			right = readSampleInt16(frame, 1)
		}
		binary.LittleEndian.PutUint16(out[i*4:i*4+2], uint16(left))
		binary.LittleEndian.PutUint16(out[i*4+2:i*4+4], uint16(right))
	}
	return out
}

func clampFloatToInt16(v float32) int16 {
	if math.IsNaN(float64(v)) {
		return 0
	}
	if v > 1.0 {
		v = 1.0
	} else if v < -1.0 {
		v = -1.0
	}
	return int16(math.Round(float64(v) * 32767.0))
}

// StripWAVHeaderIfPresent removes a leading RIFF/WAVE header (up to the start of the "data" chunk payload)
// when tools such as tinycap emit a WAV header before raw PCM on stdout.
func StripWAVHeaderIfPresent(data []byte) []byte {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return data
	}
	idx := bytes.Index(data[12:], []byte("data"))
	if idx < 0 {
		return data
	}
	start := 12 + idx + 8
	if start > len(data) {
		return nil
	}
	return data[start:]
}
