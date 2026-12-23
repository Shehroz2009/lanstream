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
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var alsaPCMLine = regexp.MustCompile(`^(\d+)-(\d+):\s*(.+)$`)

func findSU() string {
	for _, candidate := range []string{"/system/bin/su", "/sbin/su", "/system/xbin/su", "/var/jb/usr/bin/su", "/usr/bin/su"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("su"); err == nil {
		return p
	}
	return ""
}

func findBinWithJBPaths(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/var/jb/usr/bin", "/var/jb/usr/local/bin", "/usr/bin", "/usr/local/bin"} {
		full := filepath.Join(dir, name)
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return full
		}
	}
	return ""
}

func isJailbrokenOrRootIOS() bool {
	if os.Geteuid() == 0 {
		return true
	}
	for _, marker := range []string{"/var/jb", "/Applications/Sileo.app", "/Applications/Cydia.app"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return findBinWithJBPaths("sudo") != "" || findBinWithJBPaths("su") != ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func wrapWithRootIfNeeded(bin string, args []string) (string, []string) {
	if os.Geteuid() == 0 {
		return bin, args
	}
	if sudo := findBinWithJBPaths("sudo"); sudo != "" {
		out := make([]string, 0, len(args)+2)
		out = append(out, "-n", bin)
		out = append(out, args...)
		return sudo, out
	}
	if su := findSU(); su != "" {
		parts := make([]string, 0, len(args)+1)
		parts = append(parts, shellQuote(bin))
		for _, a := range args {
			parts = append(parts, shellQuote(a))
		}
		return su, []string{"-c", strings.Join(parts, " ")}
	}
	return bin, args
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
				Name:        "Termux PulseAudio (parec, без root — нужен pkg install pulseaudio)",
				IsLoopback:  false,
				Recommended: true,
			})
		}
		devs = append(devs, listRootALSACaptureDevices()...)
		if len(devs) > 0 {
			return devs, nil
		}
		return []DeviceInfo{
			{ID: "default", Name: "Termux PulseAudio (установите pulseaudio и запустите pulseaudio --start)", IsLoopback: false, Recommended: true},
		}, nil
	}

	if runtime.GOOS == "ios" {
		if !isJailbrokenOrRootIOS() {
			return []DeviceInfo{}, nil
		}
		var devs []DeviceInfo
		if p := findBinWithJBPaths("parec"); p != "" {
			devs = append(devs, DeviceInfo{ID: "default", Name: "iOS Jailbreak PulseAudio (" + p + ")", Recommended: true})
		}
		if p := findBinWithJBPaths("rec"); p != "" {
			devs = append(devs, DeviceInfo{ID: "rec", Name: "iOS Jailbreak SoX (" + p + ")"})
		}
		if p := findBinWithJBPaths("ffmpeg"); p != "" {
			devs = append(devs, DeviceInfo{ID: ":0", Name: "iOS Jailbreak FFmpeg avfoundation (" + p + ")"})
		}
		devs = append(devs, DeviceInfo{ID: "pipe:/tmp/lanstream.pcm", Name: "Raw PCM FIFO для твика mediaserverd (stereo s16le 48kHz)"})
		return devs, nil
	}

	return []DeviceInfo{}, nil
}

func startNativeCapture(parentCtx context.Context, overrideDevice string) (*nativeStream, error) {
	if runtime.GOOS == "ios" {
		return startIOSRootCapture(parentCtx, overrideDevice)
	}
	if runtime.GOOS != "android" {
		return nil, fmt.Errorf("захват системного звука не поддерживается на %s", runtime.GOOS)
	}

	// 1. Prefer Termux parec (no root required; requires `pkg install pulseaudio`)
	if !strings.Contains(overrideDevice, ":") {
		if _, err := exec.LookPath("parec"); err == nil {
			args := []string{"--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=40"}
			if overrideDevice != "" && overrideDevice != "default" {
				args = append(args, "-d", overrideDevice)
			}
			ns, err := startSubprocessPCM(parentCtx, "parec", args, "parec", "Android Termux PulseAudio (parec)", "Примечание: в Android без root PulseAudio (parec) обычно захватывает микрофон/звук Termux; для системного вывода нужен root или FIFO (pipe:<путь>).", 350*time.Millisecond, false)
			if err == nil {
				return ns, nil
			}
		}
	}

	// 2. Try root su + tinycap, then alsa_arecord / arecord
	if su := findSU(); su != "" {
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

		if err := exec.Command(su, "-c", "which tinycap").Run(); err == nil {
			shellCmd := fmt.Sprintf("tinycap - -D %s -d %s -c 2 -r 48000 -b 16", card, dev)
			display := fmt.Sprintf("Android root tinycap (%s:%s)", card, dev)
			hint := "Захват через root/tinycap. Если источник не тот, проверьте --list-devices и передайте --audio-device <card>:<dev>."
			ns, err := startSubprocessPCM(parentCtx, su, []string{"-c", shellCmd}, "tinycap-root", display, hint, 400*time.Millisecond, true)
			if err == nil {
				return ns, nil
			}
		}

		for _, arec := range []string{"alsa_arecord", "arecord"} {
			if err := exec.Command(su, "-c", "which "+arec).Run(); err == nil {
				shellCmd := fmt.Sprintf("%s -q -t raw -f S16_LE -r 48000 -c 2 -D hw:%s,%s", arec, card, dev)
				display := fmt.Sprintf("Android root %s (hw:%s,%s)", arec, card, dev)
				hint := "Захват через root/" + arec + ". Если устройство занято или нужен другой вход, укажите --audio-device <card>:<dev>."
				ns, err := startSubprocessPCM(parentCtx, su, []string{"-c", shellCmd}, arec+"-root", display, hint, 400*time.Millisecond, false)
				if err == nil {
					return ns, nil
				}
			}
		}
	}

	return nil, errors.New("в Termux не найден рабочий parec (`pkg install pulseaudio && pulseaudio --start`) или root (tinycap / arecord)")
}

func startIOSRootCapture(parentCtx context.Context, overrideDevice string) (*nativeStream, error) {
	if !isJailbrokenOrRootIOS() {
		return nil, errors.New("на не-джейлбрейкнутом iOS песочница запрещает CLI-процессам захватывать звук; стриминг файлов/папок/плейлистов работает полностью (для jailbreak с root поддерживаются parec, rec, ffmpeg и --audio-device pipe:<fifo>)")
	}

	hint := "Jailbreak iOS: для перехвата вывода других приложений (а не микрофона) направьте PCM из твика mediaserverd/AudioUnit в FIFO и укажите --audio-device pipe:/tmp/lanstream.pcm."

	if parec := findBinWithJBPaths("parec"); parec != "" {
		args := []string{"--raw", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=40"}
		if overrideDevice != "" && overrideDevice != "default" {
			args = append(args, "-d", overrideDevice)
		}
		bin, wrapped := wrapWithRootIfNeeded(parec, args)
		ns, err := startSubprocessPCM(parentCtx, bin, wrapped, "ios-root-parec", "iOS Jailbreak PulseAudio (parec)", hint, 400*time.Millisecond, false)
		if err == nil {
			return ns, nil
		}
	}

	if rec := findBinWithJBPaths("rec"); rec != "" {
		args := []string{"-q", "-t", "raw", "-r", "48000", "-c", "2", "-b", "16", "-e", "signed-integer", "-"}
		bin, wrapped := wrapWithRootIfNeeded(rec, args)
		ns, err := startSubprocessPCM(parentCtx, bin, wrapped, "ios-root-sox", "iOS Jailbreak SoX (rec)", hint, 400*time.Millisecond, false)
		if err == nil {
			return ns, nil
		}
	}

	return nil, errors.New("jailbreak/root обнаружен, но не найдены утилиты parec или rec (Procursus) — пробуем FFmpeg или укажите --audio-device pipe:/путь/к/fifo")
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

func startSubprocessPCM(parentCtx context.Context, bin string, args []string, backend, displayName, hint string, probeWait time.Duration, stripWAV bool) (*nativeStream, error) {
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
		reader = newWAVStripReader(stdout)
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

// DetectFFmpegDefault configures FFmpeg fallback capture on Android (Termux) and iOS (jailbreak / iSH / a-Shell).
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
			SetupHint:   "В Android (Termux) установите pulseaudio (`pkg install pulseaudio`) и запустите `pulseaudio --start`, либо используйте root (tinycap/arecord) или --audio-device pipe:<fifo>.",
		}, nil
	}

	if runtime.GOOS == "ios" && isJailbrokenOrRootIOS() && findBinWithJBPaths("ffmpeg") != "" {
		dev := ":0"
		if overrideDevice != "" {
			dev = overrideDevice
		}
		format := "avfoundation"
		if overrideFormat != "" {
			format = overrideFormat
		}
		return CaptureSpec{
			Format:      format,
			Input:       dev,
			DisplayName: "iOS Jailbreak Audio (" + format + ":" + dev + ")",
			SetupHint:   "В jailbreak iOS для захвата именно системного звука других приложений направьте PCM из твика mediaserverd в FIFO и запустите с --audio-device pipe:/tmp/lanstream.pcm.",
		}, nil
	}

	return CaptureSpec{
		Format:      overrideFormat,
		Input:       overrideDevice,
		DisplayName: fmt.Sprintf("%s Audio", runtime.GOOS),
		SetupHint:   "На iOS песочница запрещает CLI-процессам захватывать системный звук других приложений. Стриминг локальных файлов, папок и плейлистов работает полностью.",
	}, nil
}
