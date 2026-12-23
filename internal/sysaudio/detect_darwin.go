//go:build darwin && !ios

package sysaudio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var avfDeviceLine = regexp.MustCompile(`\[(\d+)\]\s+(.+)$`)

// coreAudioTapSwift captures macOS 14.2+ global system audio using Core Audio Process Tap
// without BlackHole, FFmpeg, or root privileges. Emits @RATE <n> and @READY on stderr and
// interleaved stereo s16le PCM on stdout.
const coreAudioTapSwift = `
import Foundation
import CoreAudio
import Darwin

func logErr(_ s: String) {
    let data = (s + "\n").data(using: .utf8)!
    FileHandle.standardError.write(data)
}

if #available(macOS 14.2, *) {
    let tapDesc = CATapDescription(stereoGlobalTapButExcludeProcesses: [])
    tapDesc.isPrivate = true
    tapDesc.muteBehavior = .unmuted
    tapDesc.name = "LANStream System Audio Tap"

    var tapID = AudioObjectID(kAudioObjectUnknown)
    var err = AudioHardwareCreateProcessTap(tapDesc, &tapID)
    if err != noErr {
        logErr("@ERR AudioHardwareCreateProcessTap failed: \(err)")
        exit(2)
    }

    let aggDesc: [String: Any] = [
        kAudioAggregateDeviceNameKey: "LANStreamTapAggregate",
        kAudioAggregateDeviceUIDKey: UUID().uuidString,
        kAudioAggregateDeviceIsPrivateKey: true,
        kAudioAggregateDeviceTapAutoStartKey: true,
        kAudioAggregateDeviceTapListKey: [
            [
                kAudioSubTapUIDKey: tapDesc.uuid.uuidString,
                kAudioSubTapDriftCompensationKey: true
            ]
        ]
    ]

    var aggID = AudioObjectID(kAudioObjectUnknown)
    err = AudioHardwareCreateAggregateDevice(aggDesc as CFDictionary, &aggID)
    if err != noErr {
        AudioHardwareDestroyProcessTap(tapID)
        logErr("@ERR AudioHardwareCreateAggregateDevice failed: \(err)")
        exit(3)
    }

    var rate: Float64 = 48000.0
    var rateSize = UInt32(MemoryLayout<Float64>.size)
    var rateAddr = AudioObjectPropertyAddress(
        mSelector: kAudioDevicePropertyNominalSampleRate,
        mScope: kAudioObjectPropertyScopeGlobal,
        mElement: kAudioObjectPropertyElementMain
    )
    if AudioObjectGetPropertyData(aggID, &rateAddr, 0, nil, &rateSize, &rate) != noErr || rate <= 0 {
        rate = 48000.0
    }
    logErr("@RATE \(Int(rate.rounded()))")

    let queue = DispatchQueue(label: "lanstream.tap", qos: .userInteractive)
    var ioProcID: AudioDeviceIOProcID?
    let outFD = STDOUT_FILENO

    err = AudioDeviceCreateIOProcIDWithBlock(&ioProcID, aggID, queue) { _, inInputData, _, _, _ in
        let abl = UnsafeMutableAudioBufferListPointer(UnsafeMutablePointer(mutating: inInputData))
        if abl.isEmpty { return }

        var frameCount = 0
        var stereo = [Int16]()

        if abl.count >= 2, let lPtr = abl[0].mData?.assumingMemoryBound(to: Float32.self),
           let rPtr = abl[1].mData?.assumingMemoryBound(to: Float32.self) {
            frameCount = Int(abl[0].mDataByteSize) / MemoryLayout<Float32>.size
            stereo.reserveCapacity(frameCount * 2)
            for i in 0..<frameCount {
                let lv = max(-1.0, min(1.0, lPtr[i]))
                let rv = max(-1.0, min(1.0, rPtr[i]))
                stereo.append(Int16((lv * 32767.0).rounded()))
                stereo.append(Int16((rv * 32767.0).rounded()))
            }
        } else if let ptr = abl[0].mData?.assumingMemoryBound(to: Float32.self) {
            let ch = max(1, Int(abl[0].mNumberChannels))
            let totalFloats = Int(abl[0].mDataByteSize) / MemoryLayout<Float32>.size
            frameCount = totalFloats / ch
            stereo.reserveCapacity(frameCount * 2)
            for i in 0..<frameCount {
                let lv = max(-1.0, min(1.0, ptr[i * ch]))
                let rv = max(-1.0, min(1.0, ch > 1 ? ptr[i * ch + 1] : lv))
                stereo.append(Int16((lv * 32767.0).rounded()))
                stereo.append(Int16((rv * 32767.0).rounded()))
            }
        }

        if !stereo.isEmpty {
            stereo.withUnsafeBytes { raw in
                guard let base = raw.baseAddress else { return }
                var written = 0
                while written < raw.count {
                    let n = Darwin.write(outFD, base.advanced(by: written), raw.count - written)
                    if n <= 0 {
                        exit(0)
                    }
                    written += n
                }
            }
        }
    }

    if err != noErr || ioProcID == nil {
        AudioHardwareDestroyAggregateDevice(aggID)
        AudioHardwareDestroyProcessTap(tapID)
        logErr("@ERR AudioDeviceCreateIOProcIDWithBlock failed: \(err)")
        exit(4)
    }

    err = AudioDeviceStart(aggID, ioProcID)
    if err != noErr {
        AudioDeviceDestroyIOProcID(aggID, ioProcID!)
        AudioHardwareDestroyAggregateDevice(aggID)
        AudioHardwareDestroyProcessTap(tapID)
        logErr("@ERR AudioDeviceStart failed: \(err)")
        exit(5)
    }

    signal(SIGINT, SIG_IGN)
    signal(SIGTERM, SIG_IGN)
    let cleanup = {
        AudioDeviceStop(aggID, ioProcID!)
        AudioDeviceDestroyIOProcID(aggID, ioProcID!)
        AudioHardwareDestroyAggregateDevice(aggID)
        AudioHardwareDestroyProcessTap(tapID)
        exit(0)
    }
    let sigInt = DispatchSource.makeSignalSource(signal: SIGINT, queue: .main)
    sigInt.setEventHandler(handler: cleanup)
    sigInt.resume()
    let sigTerm = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
    sigTerm.setEventHandler(handler: cleanup)
    sigTerm.resume()

    logErr("@READY")
    dispatchMain()
} else {
    logErr("@ERR macOS 14.2+ required for Core Audio Process Tap")
    exit(1)
}
`

func macOSVersionAtLeast14_2() bool {
	out, err := exec.Command("sw_vers", "-productVersion").Output()
	if err != nil {
		return false
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ".")
	if len(parts) < 1 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) >= 2 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major > 14 || (major == 14 && minor >= 2)
}

// ListDevices lists native Core Audio Process Tap (macOS 14.2+) and optional FFmpeg AVFoundation devices.
func ListDevices() ([]DeviceInfo, error) {
	var devices []DeviceInfo
	if _, err := exec.LookPath("swift"); err == nil && macOSVersionAtLeast14_2() {
		devices = append(devices, DeviceInfo{
			ID:          "coreaudio-tap",
			Name:        "Core Audio System Tap (macOS 14.2+, без BlackHole и FFmpeg)",
			IsLoopback:  true,
			Recommended: true,
		})
	}
	if HasFFmpeg() {
		cmd := exec.Command("ffmpeg", "-hide_banner", "-f", "avfoundation", "-list_devices", "true", "-i", "")
		out, _ := cmd.CombinedOutput()
		devices = append(devices, parseAVFoundationAudioDevices(string(out))...)
	}
	return devices, nil
}

func startNativeCapture(parentCtx context.Context, overrideDevice string) (*nativeStream, error) {
	if overrideDevice != "" && overrideDevice != "coreaudio-tap" {
		return nil, fmt.Errorf("явно задано устройство %q — передаём в FFmpeg AVFoundation", overrideDevice)
	}
	if !macOSVersionAtLeast14_2() {
		return nil, errors.New("для нативного Core Audio Process Tap требуется macOS 14.2+")
	}
	swiftPath, err := exec.LookPath("swift")
	if err != nil {
		return nil, errors.New("swift не найден (установите Xcode Command Line Tools или используйте BlackHole + FFmpeg)")
	}

	ctx, cancel := context.WithCancel(parentCtx)
	cmd := exec.CommandContext(ctx, swiftPath, "-")
	cmd.Stdin = strings.NewReader(coreAudioTapSwift)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("swift start failed: %w", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	rate := 48000
	readyCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		var lastLine string
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			lastLine = line
			if strings.HasPrefix(line, "@RATE ") {
				if r, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "@RATE "))); err == nil && r > 0 {
					rate = r
				}
			} else if line == "@READY" {
				readyCh <- nil
				return
			} else if strings.HasPrefix(line, "@ERR ") {
				readyCh <- errors.New(strings.TrimPrefix(line, "@ERR "))
				return
			}
		}
		if lastLine != "" {
			readyCh <- fmt.Errorf("core audio tap exited: %s", lastLine)
		} else {
			readyCh <- errors.New("core audio tap exited before ready")
		}
	}()

	select {
	case err := <-readyCh:
		if err != nil {
			cancel()
			_ = stdout.Close()
			select {
			case <-waitDone:
			case <-time.After(1 * time.Second):
			}
			return nil, err
		}
	case <-time.After(15 * time.Second):
		cancel()
		_ = stdout.Close()
		return nil, errors.New("таймаут запуска Core Audio Process Tap (проверьте разрешение System Audio Recording в Настройках macOS)")
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			_ = stdout.Close()
			select {
			case <-waitDone:
			case <-time.After(1500 * time.Millisecond):
			}
		})
	}

	return &nativeStream{
		Reader:      stdout,
		SampleRate:  rate,
		Channels:    2,
		BackendName: "coreaudio-tap",
		DisplayName: fmt.Sprintf("macOS Core Audio Tap (%dHz, без BlackHole)", rate),
		SetupHint:   "Если звука нет, разрешите доступ терминалу в Системные настройки → Конфиденциальность и безопасность → Запись экрана и системного аудио.",
		Cleanup:     cleanup,
	}, nil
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
			Name:        name + " [AVFoundation / FFmpeg]",
			IsLoopback:  isLoop,
			Recommended: isLoop,
		})
	}
	return devices
}

// DetectFFmpegDefault returns the best macOS FFmpeg AVFoundation capture spec (used by --use-ffmpeg / fallback).
func DetectFFmpegDefault(overrideDevice, overrideFormat string) (CaptureSpec, error) {
	if overrideFormat != "" && overrideDevice != "" {
		return ParseCustomSpec(overrideFormat, overrideDevice), nil
	}

	format := "avfoundation"
	if overrideFormat != "" {
		format = overrideFormat
	}

	if overrideDevice != "" && overrideDevice != "coreaudio-tap" {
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

	cmd := exec.Command("ffmpeg", "-hide_banner", "-f", "avfoundation", "-list_devices", "true", "-i", "")
	out, _ := cmd.CombinedOutput()
	devices := parseAVFoundationAudioDevices(string(out))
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
			SetupHint:   "На macOS без Process Tap (14.2+) для захвата всех системных звуков установите BlackHole (brew install blackhole-2ch) и создайте Multi-Output Device.",
		}, nil
	}

	return CaptureSpec{
		Format:      format,
		Input:       ":0",
		DisplayName: "macOS Audio (:0)",
		SetupHint:   "Установите BlackHole (brew install blackhole-2ch) или укажите устройство через --audio-device.",
	}, nil
}
