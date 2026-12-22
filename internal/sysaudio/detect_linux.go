//go:build linux && !android

package sysaudio

import (
	"fmt"
	"os/exec"
	"strings"
)

// ListDevices enumerates PulseAudio/PipeWire sources on Linux.
func ListDevices() ([]DeviceInfo, error) {
	var devices []DeviceInfo

	defaultSink := ""
	if out, err := exec.Command("pactl", "get-default-sink").Output(); err == nil {
		defaultSink = strings.TrimSpace(string(out))
	}

	if out, err := exec.Command("pactl", "list", "short", "sources").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			name := fields[1]
			isMonitor := strings.Contains(name, ".monitor")
			rec := defaultSink != "" && name == defaultSink+".monitor"
			devices = append(devices, DeviceInfo{
				ID:          name,
				Name:        name,
				IsLoopback:  isMonitor,
				Recommended: rec,
			})
		}
		if len(devices) > 0 {
			return devices, nil
		}
	}

	return []DeviceInfo{
		{ID: "default", Name: "PulseAudio / ALSA default", IsLoopback: false, Recommended: true},
	}, nil
}

// DetectDefault returns the best Linux system-audio capture source (PulseAudio/PipeWire monitor).
func DetectDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
	if overrideFormat != "" && overrideDevice != "" {
		return ParseCustomSpec(overrideFormat, overrideDevice), nil
	}

	format := "pulse"
	if overrideFormat != "" {
		format = overrideFormat
	}

	if overrideDevice != "" {
		return CaptureSpec{
			Format:      format,
			Input:       overrideDevice,
			DisplayName: fmt.Sprintf("Linux %s: %s", format, overrideDevice),
		}, nil
	}

	devices, _ := ListDevices()
	for _, d := range devices {
		if d.Recommended {
			return CaptureSpec{
				Format:      format,
				Input:       d.ID,
				DisplayName: "Linux System Audio (" + d.ID + ")",
			}, nil
		}
	}
	for _, d := range devices {
		if d.IsLoopback {
			return CaptureSpec{
				Format:      format,
				Input:       d.ID,
				DisplayName: "Linux System Audio (" + d.ID + ")",
			}, nil
		}
	}

	// Fallback if pactl is unavailable
	if _, err := exec.LookPath("pactl"); err != nil {
		return CaptureSpec{
			Format:      "alsa",
			Input:       "default",
			DisplayName: "Linux ALSA default",
			SetupHint:   "Для захвата всех звуков системы рекомендуется PulseAudio/PipeWire (утилита pactl).",
		}, nil
	}

	return CaptureSpec{
		Format:      format,
		Input:       "default",
		DisplayName: "Linux PulseAudio default",
		SetupHint:   "Если захватывается микрофон вместо системного звука, запустите с --list-devices и укажите .monitor источник через --audio-device.",
	}, nil
}
