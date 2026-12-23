//go:build linux && !android

package sysaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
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

	if _, err := exec.LookPath("pw-record"); err == nil {
		return []DeviceInfo{
			{ID: "default", Name: "PipeWire sink monitor (pw-record)", IsLoopback: true, Recommended: true},
		}, nil
	}

	return []DeviceInfo{
		{ID: "default", Name: "PulseAudio / ALSA default", IsLoopback: false, Recommended: true},
	}, nil
}

func resolveLinuxMonitorSource(overrideDevice string) string {
	if overrideDevice != "" {
		return overrideDevice
	}
	if out, err := exec.Command("pactl", "get-default-sink").Output(); err == nil {
		sink := strings.TrimSpace(string(out))
		if sink != "" {
			return sink + ".monitor"
		}
	}
	devices, _ := ListDevices()
	for _, d := range devices {
		if d.Recommended {
			return d.ID
		}
	}
	for _, d := range devices {
		if d.IsLoopback {
			return d.ID
		}
	}
	return "default"
}

func startNativeCapture(ctx context.Context, overrideDevice string) (*nativeStream, error) {
	if _, err := exec.LookPath("parec"); err == nil {
		src := resolveLinuxMonitorSource(overrideDevice)
		args := []string{"--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=40"}
		if src != "" && src != "default" {
			args = append(args, "-d", src)
		}
		ns, err := startPCMSubprocess(ctx, "parec", args, "parec", "Linux System Audio via parec ("+src+")", "", 350*time.Millisecond)
		if err == nil {
			return ns, nil
		}
	}

	if _, err := exec.LookPath("pw-record"); err == nil {
		args := []string{"--format", "s16", "--rate", "48000", "--channels", "2", "--raw", "-P", "stream.capture.sink=true"}
		label := "default sink"
		if overrideDevice != "" {
			args = append(args, "--target", overrideDevice)
			label = overrideDevice
		}
		args = append(args, "-")
		ns, err := startPCMSubprocess(ctx, "pw-record", args, "pw-record", "Linux System Audio via pw-record ("+label+")", "", 350*time.Millisecond)
		if err == nil {
			return ns, nil
		}
	}

	if _, err := exec.LookPath("arecord"); err == nil {
		args := []string{"-q", "-t", "raw", "-f", "S16_LE", "-r", "48000", "-c", "2"}
		label := "default"
		if overrideDevice != "" {
			args = append(args, "-D", overrideDevice)
			label = overrideDevice
		}
		hint := "Используется ALSA (arecord). Для гарантированного захвата всех звуков системы рекомендуется PulseAudio/PipeWire (утилита parec)."
		ns, err := startPCMSubprocess(ctx, "arecord", args, "arecord", "Linux ALSA via arecord ("+label+")", hint, 350*time.Millisecond)
		if err == nil {
			return ns, nil
		}
	}

	return nil, errors.New("не найдены штатные утилиты захвата Linux (parec, pw-record, arecord)")
}

func startPCMSubprocess(parentCtx context.Context, bin string, args []string, backend, displayName, hint string, probeWait time.Duration) (*nativeStream, error) {
	ctx, cancel := context.WithCancel(parentCtx)
	cmd := exec.CommandContext(ctx, bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("%s start failed: %w", bin, err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	select {
	case err := <-waitDone:
		cancel()
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return nil, fmt.Errorf("%s exited early: %s", bin, msg)
		}
		return nil, fmt.Errorf("%s exited early: %v", bin, err)
	case <-time.After(probeWait):
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			_ = stdout.Close()
			select {
			case <-waitDone:
			case <-time.After(1200 * time.Millisecond):
			}
		})
	}

	return &nativeStream{
		Reader:      stdout,
		SampleRate:  48000,
		Channels:    2,
		BackendName: backend,
		DisplayName: displayName,
		SetupHint:   hint,
		Cleanup:     cleanup,
	}, nil
}

// DetectFFmpegDefault returns the best Linux FFmpeg capture spec (used by --use-ffmpeg / fallback).
func DetectFFmpegDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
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
