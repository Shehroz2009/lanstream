package sysaudio

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestMakeStreamingWAVHeader(t *testing.T) {
	hdr := MakeStreamingWAVHeader(48000, 2, 16)
	if len(hdr) != 44 {
		t.Fatalf("expected 44-byte WAV header, got %d", len(hdr))
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" || string(hdr[12:16]) != "fmt " || string(hdr[36:40]) != "data" {
		t.Fatalf("invalid WAV header tags: %q", string(hdr))
	}
	if binary.LittleEndian.Uint32(hdr[4:8]) != 0xFFFFFFFF || binary.LittleEndian.Uint32(hdr[40:44]) != 0xFFFFFFFF {
		t.Fatal("expected unknown streaming sizes 0xFFFFFFFF")
	}
	if got := binary.LittleEndian.Uint16(hdr[20:22]); got != 1 {
		t.Fatalf("expected PCM format 1, got %d", got)
	}
	if got := binary.LittleEndian.Uint16(hdr[22:24]); got != 2 {
		t.Fatalf("expected 2 channels, got %d", got)
	}
	if got := binary.LittleEndian.Uint32(hdr[24:28]); got != 48000 {
		t.Fatalf("expected 48000 Hz, got %d", got)
	}
	if got := binary.LittleEndian.Uint32(hdr[28:32]); got != 192000 {
		t.Fatalf("expected byte rate 192000, got %d", got)
	}
	if got := binary.LittleEndian.Uint16(hdr[32:34]); got != 4 {
		t.Fatalf("expected block align 4, got %d", got)
	}
}

func TestParseWaveFormat(t *testing.T) {
	// 1) Plain PCM 16-bit 44100 stereo
	pcm := make([]byte, 18)
	binary.LittleEndian.PutUint16(pcm[0:2], 1)
	binary.LittleEndian.PutUint16(pcm[2:4], 2)
	binary.LittleEndian.PutUint32(pcm[4:8], 44100)
	binary.LittleEndian.PutUint16(pcm[14:16], 16)
	sr, ch, bps, isFloat, err := ParseWaveFormat(pcm)
	if err != nil || sr != 44100 || ch != 2 || bps != 16 || isFloat {
		t.Fatalf("unexpected PCM parse: sr=%d ch=%d bps=%d float=%v err=%v", sr, ch, bps, isFloat, err)
	}

	// 2) WAVEFORMATEXTENSIBLE IEEE Float 32-bit 48000 6ch (5.1)
	ext := make([]byte, 40)
	binary.LittleEndian.PutUint16(ext[0:2], 0xFFFE)
	binary.LittleEndian.PutUint16(ext[2:4], 6)
	binary.LittleEndian.PutUint32(ext[4:8], 48000)
	binary.LittleEndian.PutUint16(ext[14:16], 32)
	binary.LittleEndian.PutUint16(ext[16:18], 22)
	copy(ext[24:40], ksSubtypeIEEEFloat)
	sr, ch, bps, isFloat, err = ParseWaveFormat(ext)
	if err != nil || sr != 48000 || ch != 6 || bps != 32 || !isFloat {
		t.Fatalf("unexpected EXT float parse: sr=%d ch=%d bps=%d float=%v err=%v", sr, ch, bps, isFloat, err)
	}

	// 3) WAVEFORMATEXTENSIBLE PCM 24-bit 48000 stereo
	copy(ext[24:40], ksSubtypePCM)
	binary.LittleEndian.PutUint16(ext[2:4], 2)
	binary.LittleEndian.PutUint16(ext[14:16], 24)
	sr, ch, bps, isFloat, err = ParseWaveFormat(ext)
	if err != nil || sr != 48000 || ch != 2 || bps != 24 || isFloat {
		t.Fatalf("unexpected EXT pcm parse: sr=%d ch=%d bps=%d float=%v err=%v", sr, ch, bps, isFloat, err)
	}
}

func TestConvertPCMToStereoS16LE(t *testing.T) {
	// Float32 stereo with clipping check (>1.0 and <-1.0)
	in := make([]byte, 16)
	binary.LittleEndian.PutUint32(in[0:4], math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(in[4:8], math.Float32bits(-0.5))
	binary.LittleEndian.PutUint32(in[8:12], math.Float32bits(2.0))
	binary.LittleEndian.PutUint32(in[12:16], math.Float32bits(-2.0))

	out := ConvertPCMToStereoS16LE(in, 2, 32, true)
	if len(out) != 8 {
		t.Fatalf("expected 8 bytes, got %d", len(out))
	}
	l0 := int16(binary.LittleEndian.Uint16(out[0:2]))
	r0 := int16(binary.LittleEndian.Uint16(out[2:4]))
	l1 := int16(binary.LittleEndian.Uint16(out[4:6]))
	r1 := int16(binary.LittleEndian.Uint16(out[6:8]))
	if l0 < 16380 || l0 > 16390 || r0 > -16380 || r0 < -16390 {
		t.Fatalf("unexpected float->s16 values: %d %d", l0, r0)
	}
	if l1 != 32767 || r1 != -32767 {
		t.Fatalf("expected clipped ±32767, got %d %d", l1, r1)
	}

	// Mono int16 duplicates to both channels
	mono := make([]byte, 2)
	binary.LittleEndian.PutUint16(mono, uint16(1234))
	monoOut := ConvertPCMToStereoS16LE(mono, 1, 16, false)
	if int16(binary.LittleEndian.Uint16(monoOut[0:2])) != 1234 || int16(binary.LittleEndian.Uint16(monoOut[2:4])) != 1234 {
		t.Fatalf("mono duplicate failed: %v", monoOut)
	}

	// Int24 stereo (0x00400000 -> +16384 when >> 8)
	i24 := []byte{0x00, 0x00, 0x40, 0x00, 0x00, 0xC0}
	i24Out := ConvertPCMToStereoS16LE(i24, 2, 24, false)
	if int16(binary.LittleEndian.Uint16(i24Out[0:2])) != 16384 || int16(binary.LittleEndian.Uint16(i24Out[2:4])) != -16384 {
		t.Fatalf("int24 conversion failed: %d %d",
			int16(binary.LittleEndian.Uint16(i24Out[0:2])),
			int16(binary.LittleEndian.Uint16(i24Out[2:4])))
	}

	// Int32 stereo
	i32 := make([]byte, 8)
	binary.LittleEndian.PutUint32(i32[0:4], uint32(10000<<16))
	var neg int32 = -10000 << 16
	binary.LittleEndian.PutUint32(i32[4:8], uint32(neg))
	i32Out := ConvertPCMToStereoS16LE(i32, 2, 32, false)
	if int16(binary.LittleEndian.Uint16(i32Out[0:2])) != 10000 || int16(binary.LittleEndian.Uint16(i32Out[2:4])) != -10000 {
		t.Fatalf("int32 conversion failed: %v", i32Out)
	}

	// 5.1 surround float32 downmix: FL=0.5, FR=0.0, FC=0.5 => L=0.5+0.3536=0.8536, R=0.3536
	s51 := make([]byte, 24)
	binary.LittleEndian.PutUint32(s51[0:4], math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(s51[8:12], math.Float32bits(0.5))
	s51Out := ConvertPCMToStereoS16LE(s51, 6, 32, true)
	sl := int16(binary.LittleEndian.Uint16(s51Out[0:2]))
	sr := int16(binary.LittleEndian.Uint16(s51Out[2:4]))
	if sl < 27000 || sl > 28500 || sr < 11000 || sr > 12000 {
		t.Fatalf("unexpected 5.1 downmix: L=%d R=%d", sl, sr)
	}
}

func TestStripWAVHeaderIfPresent(t *testing.T) {
	hdr := MakeStreamingWAVHeader(48000, 2, 16)
	payload := []byte{1, 2, 3, 4, 5, 6}
	combined := append(hdr, payload...)
	if got := StripWAVHeaderIfPresent(combined); !bytes.Equal(got, payload) {
		t.Fatalf("expected stripped payload %v, got %v", payload, got)
	}
	if got := StripWAVHeaderIfPresent(payload); !bytes.Equal(got, payload) {
		t.Fatalf("expected raw payload unchanged %v, got %v", payload, got)
	}
}
