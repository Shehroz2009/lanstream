//go:build darwin && !ios

package sysaudio

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

var avfDeviceLine = regexp.MustCompile(`\[(\d+)\]\s+(.+)$`)

// ListDevices enumerates macOS AVFoundation audio input devices via FFmpeg.
func ListDevices() ([]DeviceInfo, error) {
	cmd := exec.Command("ffmpeg", "-hide_banner", "-f", "avfoundation", "-list_devices", "true", "-i", "")
	out, _ := cmd.CombinedOutput()
	return parseAVFoundationAudioDevices(string(out)), nil
}

func parseAVFoundationAudioDevices(output string) []DeviceInfo {
	var devices []DeviceInfo
	inAudio := false
	loopbackKeywords := []string{"blackhole", "loopback", "soundflower", "vb-cable", "background music", "multi-output"}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.Contains(line, "AVFoundation audio devices:") {
			inAudio = true
			continue
		}
		if strings.Contains(line, "AVFoundation video devices:") {
			inAudio = false
			continue
		}
		if !inAudio {
			continue
		}
		m := avfDeviceLine.FindStringSubmatch(line)
		if len(m) != 3 {
			continue
		}
		id := m[1]
		name := strings.TrimSpace(m[2])
		lower := strings.ToLower(name)
		isLoop := false
		for _, kw := range loopbackKeywords {
			if strings.Contains(lower, kw) {
				isLoop = true
				break
			}
		}
		devices = append(devices, DeviceInfo{
			ID:          ":" + id,
			Name:        name,
			IsLoopback:  isLoop,
			Recommended: isLoop,
		})
	}
	return devices
}

// DetectDefault returns the best macOS system-audio capture spec.
func DetectDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
	if overrideFormat != "" && overrideDevice != "" {
		return ParseCustomSpec(overrideFormat, overrideDevice), nil
	}

	format := "avfoundation"
	if overrideFormat != "" {
		format = overrideFormat
	}

	if overrideDevice != "" {
		input := overrideDevice
		if format == "avfoundation" && !strings.HasPrefix(input, ":") {
			input = ":" + input
		}
		return CaptureSpec{
			Format:      format,
			Input:       input,
			DisplayName: fmt.Sprintf("macOS Audio (%s)", overrideDevice),
		}, nil
	}

	devices, _ := ListDevices()
	for _, d := range devices {
		if d.IsLoopback {
			return CaptureSpec{
				Format:      format,
				Input:       d.ID,
				DisplayName: "macOS System Audio (" + d.Name + ")",
			}, nil
		}
	}

	if len(devices) > 0 {
		return CaptureSpec{
			Format:      format,
			Input:       devices[0].ID,
			DisplayName: "macOS Audio (" + devices[0].Name + ")",
			SetupHint:   "На macOS для захвата всех системных звуков установите BlackHole (brew install blackhole-2ch), создайте Multi-Output Device в Audio MIDI Setup и перезапустите сервер.",
		}, nil
	}

	return CaptureSpec{
		Format:      format,
		Input:       ":0",
		DisplayName: "macOS Audio (:0)",
		SetupHint:   "Установите BlackHole (brew install blackhole-2ch) или укажите устройство через --audio-device.",
	}, nil
}
