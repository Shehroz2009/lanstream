//go:build android || ios || (!linux && !darwin && !windows)

package sysaudio

import (
	"fmt"
	"runtime"
)

// ListDevices returns available capture entries on mobile/other OSes.
func ListDevices() ([]DeviceInfo, error) {
	if runtime.GOOS == "android" {
		return []DeviceInfo{
			{ID: "default", Name: "Termux PulseAudio default", IsLoopback: false, Recommended: true},
		}, nil
	}
	return []DeviceInfo{}, nil
}

// DetectDefault configures audio capture on Android (Termux) and iOS (a-Shell / iSH).
func DetectDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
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
