//go:build windows

package sysaudio

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

var dshowQuoted = regexp.MustCompile(`"([^"]+)"\s*\(audio\)`)

// ListDevices enumerates native WASAPI Loopback render endpoints first, then optional FFmpeg DirectShow inputs.
func ListDevices() ([]DeviceInfo, error) {
	var devices []DeviceInfo
	if wasapiDevs, err := listWASAPIRenderDevices(); err == nil {
		devices = append(devices, wasapiDevs...)
	}

	if HasFFmpeg() {
		cmd := exec.Command("ffmpeg", "-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy")
		out, _ := cmd.CombinedOutput()
		for _, d := range parseDShowAudioDevices(string(out)) {
			d.Name = d.Name + " [DirectShow / FFmpeg]"
			devices = append(devices, d)
		}
	}
	return devices, nil
}

func startNativeCapture(ctx context.Context, overrideDevice string) (*nativeStream, error) {
	return startWASAPILoopback(ctx, overrideDevice)
}

func parseDShowAudioDevices(output string) []DeviceInfo {
	var devices []DeviceInfo
	loopbackKeywords := []string{
		"stereo mix", "стерео микшер", "virtual-audio-capturer",
		"cable output", "voicemeeter", "wave out", "what u hear", "loopback",
	}

	inAudioSection := false
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.Contains(line, "DirectShow audio devices") {
			inAudioSection = true
			continue
		}
		if strings.Contains(line, "DirectShow video devices") {
			inAudioSection = false
			continue
		}
		if strings.Contains(line, "Alternative name") {
			continue
		}

		name := ""
		if m := dshowQuoted.FindStringSubmatch(line); len(m) == 2 {
			name = m[1]
		} else if inAudioSection {
			first := strings.Index(line, `"`)
			last := strings.LastIndex(line, `"`)
			if first >= 0 && last > first {
				name = line[first+1 : last]
			}
		}
		if name == "" {
			continue
		}

		lower := strings.ToLower(name)
		isLoop := false
		for _, kw := range loopbackKeywords {
			if strings.Contains(lower, kw) {
				isLoop = true
				break
			}
		}
		devices = append(devices, DeviceInfo{
			ID:          "audio=" + name,
			Name:        name,
			IsLoopback:  isLoop,
			Recommended: isLoop,
		})
	}
	return devices
}

// DetectFFmpegDefault returns the best Windows FFmpeg DirectShow capture spec (used by --use-ffmpeg / fallback).
func DetectFFmpegDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
	if overrideFormat != "" && overrideDevice != "" {
		return ParseCustomSpec(overrideFormat, overrideDevice), nil
	}

	format := "dshow"
	if overrideFormat != "" {
		format = overrideFormat
	}

	if overrideDevice != "" && !strings.HasPrefix(strings.ToLower(overrideDevice), "wasapi:") {
		input := overrideDevice
		if format == "dshow" && !strings.HasPrefix(strings.ToLower(input), "audio=") {
			input = "audio=" + input
		}
		return CaptureSpec{
			Format:      format,
			Input:       input,
			DisplayName: fmt.Sprintf("Windows Audio (%s)", overrideDevice),
		}, nil
	}

	cmd := exec.Command("ffmpeg", "-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy")
	out, _ := cmd.CombinedOutput()
	devices := parseDShowAudioDevices(string(out))
	for _, d := range devices {
		if d.IsLoopback {
			return CaptureSpec{
				Format:      format,
				Input:       d.ID,
				DisplayName: "Windows System Audio (" + d.Name + ")",
			}, nil
		}
	}

	if len(devices) > 0 {
		return CaptureSpec{
			Format:      format,
			Input:       devices[0].ID,
			DisplayName: "Windows Audio (" + devices[0].Name + ")",
			SetupHint:   "Для захвата всех звуков системы через FFmpeg включите «Стерео микшер» (Stereo Mix) или используйте штатный WASAPI Loopback (без флага --use-ffmpeg).",
		}, nil
	}

	return CaptureSpec{
		Format:      format,
		Input:       "audio=virtual-audio-capturer",
		DisplayName: "Windows Virtual Audio",
		SetupHint:   "Установите VB-Cable или включите Stereo Mix в Windows, либо запустите без --use-ffmpeg для нативного WASAPI Loopback.",
	}, nil
}
