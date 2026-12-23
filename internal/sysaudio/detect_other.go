//go:build android || ios || (!linux && !darwin && !windows)

package sysaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var alsaPCMLine = regexp.MustCompile(`^(\d+)-(\d+):\s*(.+)$`)

type wavStripReader struct {
	r       io.ReadCloser
	checked bool
	pending []byte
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

func findSU() string {
	for _, candidate := range []string{"/system/bin/su", "/sbin/su", "/system/xbin/su"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("su"); err == nil {
		return p
	}
	return ""
}

func listRootALSACaptureDevices() []DeviceInfo {
	su := findSU()
	if su == "" {
		return nil
	}
	out, err := exec.Command(su, "-c", "cat /proc/asound/pcm").Output()
	if err != nil {
		return nil
	}
	var devs []DeviceInfo
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.Contains(strings.ToLower(line), "capture") {
			continue
		}
		m := alsaPCMLine.FindStringSubmatch(line)
		if len(m) != 4 {
			continue
		}
		id := m[1] + ":" + m[2]
		desc := m[3]
		lower := strings.ToLower(desc)
		isLoop := strings.Contains(lower, "loopback") || strings.Contains(lower, "proxy") || strings.Contains(lower, "multi")
		devs = append(devs, DeviceInfo{
			ID:          id,
			Name:        fmt.Sprintf("ALSA %s — %s [root/tinycap]", id, desc),
			IsLoopback:  isLoop,
			Recommended: isLoop,
		})
	}
	return devs
}

// ListDevices returns available capture entries on mobile/other OSes.
func ListDevices() ([]DeviceInfo, error) {
	if runtime.GOOS == "android" {
		var devs []DeviceInfo
		if _, err := exec.LookPath("parec"); err == nil {
			devs = append(devs, DeviceInfo{
				ID:          "default",
				Name:        "Termux PulseAudio (parec, без root)",
				IsLoopback:  false,
				Recommended: true,
			})
		}
		devs = append(devs, listRootALSACaptureDevices()...)
		if len(devs) > 0 {
			return devs, nil
		}
		return []DeviceInfo{
			{ID: "default", Name: "Termux PulseAudio default (запустите pulseaudio --start)", IsLoopback: false, Recommended: true},
		}, nil
	}
	return []DeviceInfo{}, nil
}

func startNativeCapture(parentCtx context.Context, overrideDevice string) (*nativeStream, error) {
	if runtime.GOOS != "android" {
		return nil, errors.New("на iOS песочница запрещает CLI-процессам захватывать системный звук других приложений; стриминг файлов, папок и плейлистов работает полностью")
	}

	// 1. Prefer Termux parec (no root required)
	if !strings.Contains(overrideDevice, ":") {
		if _, err := exec.LookPath("parec"); err == nil {
			args := []string{"--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=40"}
			if overrideDevice != "" && overrideDevice != "default" {
				args = append(args, "-d", overrideDevice)
			}
			ns, err := startAndroidSubprocess(parentCtx, "parec", args, "parec", "Android Termux PulseAudio (parec)", "", 350*time.Millisecond, false)
			if err == nil {
				return ns, nil
			}
		}
	}

	// 2. Try root su + tinycap when available
	if su := findSU(); su != "" {
		if err := exec.Command(su, "-c", "which tinycap").Run(); err == nil {
			card, dev := "0", "0"
			if parts := strings.SplitN(overrideDevice, ":", 2); len(parts) == 2 {
				c, err1 := parseNonNegInt(parts[0])
				d, err2 := parseNonNegInt(parts[1])
				if err1 != nil || err2 != nil {
					return nil, fmt.Errorf("некорректный --audio-device %q (ожидается card:dev, например 0:0)", overrideDevice)
				}
				card, dev = c, d
			} else {
				alsaDevs := listRootALSACaptureDevices()
				chosen := ""
				for _, d := range alsaDevs {
					if d.Recommended {
						chosen = d.ID
						break
					}
				}
				if chosen == "" && len(alsaDevs) > 0 {
					chosen = alsaDevs[0].ID
				}
				if parts := strings.SplitN(chosen, ":", 2); len(parts) == 2 {
					card, dev = parts[0], parts[1]
				}
			}
			shellCmd := fmt.Sprintf("tinycap - -D %s -d %s -c 2 -r 48000 -b 16", card, dev)
			display := fmt.Sprintf("Android root tinycap (%s:%s)", card, dev)
			hint := "Захват через root/tinycap. Если источник не тот, проверьте --list-devices и передайте --audio-device <card>:<dev>."
			ns, err := startAndroidSubprocess(parentCtx, su, []string{"-c", shellCmd}, "tinycap-root", display, hint, 400*time.Millisecond, true)
			if err == nil {
				return ns, nil
			}
		}
	}

	return nil, errors.New("в Termux не найден рабочий parec (pulseaudio --start) или root/tinycap")
}

func parseNonNegInt(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", errors.New("not numeric")
		}
	}
	return s, nil
}

func startAndroidSubprocess(parentCtx context.Context, bin string, args []string, backend, displayName, hint string, probeWait time.Duration, stripWAV bool) (*nativeStream, error) {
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
		return nil, err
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

	var reader io.ReadCloser = stdout
	if stripWAV {
		reader = &wavStripReader{r: stdout}
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			_ = reader.Close()
			select {
			case <-waitDone:
			case <-time.After(1200 * time.Millisecond):
			}
		})
	}

	return &nativeStream{
		Reader:      reader,
		SampleRate:  48000,
		Channels:    2,
		BackendName: backend,
		DisplayName: displayName,
		SetupHint:   hint,
		Cleanup:     cleanup,
	}, nil
}

// DetectFFmpegDefault configures FFmpeg fallback capture on Android (Termux) and iOS (a-Shell / iSH).
func DetectFFmpegDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
	if overrideFormat != "" && overrideDevice != "" {
		return ParseCustomSpec(overrideFormat, overrideDevice), nil
	}

	if runtime.GOOS == "android" {
		format := "pulse"
		if overrideFormat != "" {
			format = overrideFormat
		}
		dev := "default"
		if overrideDevice != "" {
			dev = overrideDevice
		}
		return CaptureSpec{
			Format:      format,
			Input:       dev,
			DisplayName: fmt.Sprintf("Android Audio (%s:%s)", format, dev),
			SetupHint:   "В Android (Termux) для аудио-потока запустите `pulseaudio --start` или передайте локальные файлы/папки/плейлисты напрямую.",
		}, nil
	}

	return CaptureSpec{
		Format:      overrideFormat,
		Input:       overrideDevice,
		DisplayName: fmt.Sprintf("%s Audio", runtime.GOOS),
		SetupHint:   "На iOS песочница запрещает CLI-процессам захватывать системный звук других приложений. Стриминг локальных файлов, папок и плейлистов работает полностью.",
	}, nil
}
