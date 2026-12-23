//go:build windows

package sysaudio

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type propertyKey struct {
	FmtID comGUID
	PID   uint32
}

// PROPVARIANT layout on 64-bit Windows (24 bytes total).
type propVariant struct {
	vt    uint16
	r1    uint16
	r2    uint16
	r3    uint16
	pVal  *uint16
	extra uint64
}

type comObj struct {
	vtbl *[32]uintptr
}

func (o *comObj) call(slot int, args ...uintptr) uintptr {
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, uintptr(unsafe.Pointer(o)))
	callArgs = append(callArgs, args...)
	hr, _, _ := syscall.SyscallN(o.vtbl[slot], callArgs...)
	return hr
}

func (o *comObj) release() {
	if o != nil && o.vtbl != nil {
		o.call(2)
	}
}

var (
	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
	procPropVariantClear = ole32.NewProc("PropVariantClear")

	clsidMMDeviceEnumerator = comGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = comGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = comGUID{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = comGUID{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	pkeyDeviceFriendlyName  = propertyKey{
		FmtID: comGUID{0xA45C254E, 0xDF1C, 0x4EFD, [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}},
		PID:   14,
	}
)

const (
	coinitMultithreaded        = 0x0
	clsctxAll                  = 0x17
	eRender                    = 0
	eConsole                   = 0
	deviceStateActive          = 1
	stgmRead                   = 0
	vtLPWSTR                   = 31
	audclntShareModeShared     = 0
	audclntStreamFlagsLoopback = 0x00020000
	audclntBufferFlagsSilent   = 0x2
	hrSOK                      = 0x0
	hrSFalse                   = 0x1
	hrRPCChangedMode           = 0x80010106
	refTimeOneSecond           = 10_000_000
)

func coInit() (needUninit bool, err error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	hr32 := uint32(hr)
	switch hr32 {
	case hrSOK, hrSFalse:
		return true, nil
	case hrRPCChangedMode:
		return false, nil
	default:
		return false, fmt.Errorf("CoInitializeEx failed: 0x%08x", hr32)
	}
}

func readWideCStr(p *uint16) string {
	if p == nil {
		return ""
	}
	var u16 []uint16
	for i := 0; i < 512; i++ {
		c := *(*uint16)(unsafe.Add(unsafe.Pointer(p), i*2))
		if c == 0 {
			break
		}
		u16 = append(u16, c)
	}
	return syscall.UTF16ToString(u16)
}

func getDeviceFriendlyName(dev *comObj) string {
	var ps *comObj
	hr := uint32(dev.call(4, stgmRead, uintptr(unsafe.Pointer(&ps))))
	if hr != 0 || ps == nil {
		return ""
	}
	defer ps.release()

	var pv propVariant
	hr = uint32(ps.call(5, uintptr(unsafe.Pointer(&pkeyDeviceFriendlyName)), uintptr(unsafe.Pointer(&pv))))
	if hr != 0 {
		return ""
	}
	defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))

	if pv.vt == vtLPWSTR && pv.pVal != nil {
		return strings.TrimSpace(readWideCStr(pv.pVal))
	}
	return ""
}

func getDeviceID(dev *comObj) string {
	var idPtr *uint16
	hr := uint32(dev.call(5, uintptr(unsafe.Pointer(&idPtr))))
	if hr != 0 || idPtr == nil {
		return ""
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(idPtr)))
	return strings.TrimSpace(readWideCStr(idPtr))
}

func createDeviceEnumerator() (*comObj, error) {
	var enum *comObj
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enum)),
	)
	if uint32(hr) != 0 || enum == nil {
		return nil, fmt.Errorf("CoCreateInstance(MMDeviceEnumerator) failed: 0x%08x", uint32(hr))
	}
	return enum, nil
}

func listWASAPIRenderDevices() ([]DeviceInfo, error) {
	type result struct {
		devices []DeviceInfo
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		needUninit, err := coInit()
		if err != nil {
			ch <- result{err: err}
			return
		}
		if needUninit {
			defer procCoUninitialize.Call()
		}

		enum, err := createDeviceEnumerator()
		if err != nil {
			ch <- result{err: err}
			return
		}
		defer enum.release()

		defaultID := ""
		var defDev *comObj
		if uint32(enum.call(4, eRender, eConsole, uintptr(unsafe.Pointer(&defDev)))) == 0 && defDev != nil {
			defaultID = getDeviceID(defDev)
			defDev.release()
		}

		var coll *comObj
		hr := uint32(enum.call(3, eRender, deviceStateActive, uintptr(unsafe.Pointer(&coll))))
		if hr != 0 || coll == nil {
			ch <- result{err: fmt.Errorf("EnumAudioEndpoints failed: 0x%08x", hr)}
			return
		}
		defer coll.release()

		var count uint32
		if uint32(coll.call(3, uintptr(unsafe.Pointer(&count)))) != 0 {
			ch <- result{err: fmt.Errorf("IMMDeviceCollection.GetCount failed")}
			return
		}

		devices := make([]DeviceInfo, 0, count)
		for i := uint32(0); i < count; i++ {
			var dev *comObj
			if uint32(coll.call(4, uintptr(i), uintptr(unsafe.Pointer(&dev)))) != 0 || dev == nil {
				continue
			}
			id := getDeviceID(dev)
			name := getDeviceFriendlyName(dev)
			dev.release()
			if name == "" {
				name = fmt.Sprintf("Audio Output #%d", i+1)
			}
			rec := defaultID != "" && id == defaultID
			devices = append(devices, DeviceInfo{
				ID:          "wasapi:" + name,
				Name:        name + " [WASAPI Loopback]",
				IsLoopback:  true,
				Recommended: rec,
			})
		}
		ch <- result{devices: devices}
	}()
	res := <-ch
	return res.devices, res.err
}

func selectWASAPIRenderDevice(enum *comObj, filter string) (*comObj, string, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(filter), "wasapi:"))
	if clean == "" {
		var dev *comObj
		hr := uint32(enum.call(4, eRender, eConsole, uintptr(unsafe.Pointer(&dev))))
		if hr != 0 || dev == nil {
			return nil, "", fmt.Errorf("GetDefaultAudioEndpoint failed: 0x%08x", hr)
		}
		name := getDeviceFriendlyName(dev)
		if name == "" {
			name = "Default Output"
		}
		return dev, name, nil
	}

	needle := strings.ToLower(clean)
	var coll *comObj
	hr := uint32(enum.call(3, eRender, deviceStateActive, uintptr(unsafe.Pointer(&coll))))
	if hr != 0 || coll == nil {
		return nil, "", fmt.Errorf("EnumAudioEndpoints failed: 0x%08x", hr)
	}
	defer coll.release()

	var count uint32
	if uint32(coll.call(3, uintptr(unsafe.Pointer(&count)))) != 0 {
		return nil, "", fmt.Errorf("IMMDeviceCollection.GetCount failed")
	}

	for i := uint32(0); i < count; i++ {
		var dev *comObj
		if uint32(coll.call(4, uintptr(i), uintptr(unsafe.Pointer(&dev)))) != 0 || dev == nil {
			continue
		}
		name := getDeviceFriendlyName(dev)
		id := getDeviceID(dev)
		if strings.Contains(strings.ToLower(name), needle) || strings.Contains(strings.ToLower(id), needle) {
			if name == "" {
				name = id
			}
			return dev, name, nil
		}
		dev.release()
	}
	return nil, "", fmt.Errorf("WASAPI output device matching %q not found", clean)
}

func startWASAPILoopback(ctx context.Context, deviceFilter string) (*nativeStream, error) {
	type startRes struct {
		sampleRate  int
		displayName string
		err         error
	}

	pr, pw := io.Pipe()
	resCh := make(chan startRes, 1)
	doneCh := make(chan struct{})
	capCtx, cancel := context.WithCancel(ctx)

	go func() {
		defer close(doneCh)
		defer pw.Close()

		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		needUninit, err := coInit()
		if err != nil {
			resCh <- startRes{err: err}
			return
		}
		if needUninit {
			defer procCoUninitialize.Call()
		}

		enum, err := createDeviceEnumerator()
		if err != nil {
			resCh <- startRes{err: err}
			return
		}
		defer enum.release()

		dev, devName, err := selectWASAPIRenderDevice(enum, deviceFilter)
		if err != nil {
			resCh <- startRes{err: err}
			return
		}
		defer dev.release()

		var ac *comObj
		hr := uint32(dev.call(3, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&ac))))
		if hr != 0 || ac == nil {
			resCh <- startRes{err: fmt.Errorf("IMMDevice.Activate(IAudioClient) failed: 0x%08x", hr)}
			return
		}
		defer ac.release()

		var pwfx unsafe.Pointer
		hr = uint32(ac.call(8, uintptr(unsafe.Pointer(&pwfx))))
		if hr != 0 || pwfx == nil {
			resCh <- startRes{err: fmt.Errorf("IAudioClient.GetMixFormat failed: 0x%08x", hr)}
			return
		}
		defer procCoTaskMemFree.Call(uintptr(pwfx))

		head := unsafe.Slice((*byte)(pwfx), 18)
		fmtBytes := head
		if head[0] == 0xFE && head[1] == 0xFF {
			fmtBytes = unsafe.Slice((*byte)(pwfx), 40)
		}
		sampleRate, srcCh, bps, isFloat, err := ParseWaveFormat(fmtBytes)
		if err != nil {
			resCh <- startRes{err: err}
			return
		}

		hr = uint32(ac.call(3,
			audclntShareModeShared,
			audclntStreamFlagsLoopback,
			refTimeOneSecond,
			0,
			uintptr(pwfx),
			0,
		))
		if hr != 0 {
			resCh <- startRes{err: fmt.Errorf("IAudioClient.Initialize(loopback) failed: 0x%08x", hr)}
			return
		}

		var capClient *comObj
		hr = uint32(ac.call(14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capClient))))
		if hr != 0 || capClient == nil {
			resCh <- startRes{err: fmt.Errorf("IAudioClient.GetService(IAudioCaptureClient) failed: 0x%08x", hr)}
			return
		}
		defer capClient.release()

		hr = uint32(ac.call(10)) // Start
		if hr != 0 {
			resCh <- startRes{err: fmt.Errorf("IAudioClient.Start failed: 0x%08x", hr)}
			return
		}
		defer ac.call(11) // Stop

		resCh <- startRes{
			sampleRate:  sampleRate,
			displayName: fmt.Sprintf("Windows WASAPI Loopback (%s, %dHz)", devName, sampleRate),
		}

		srcFrameBytes := srcCh * (bps / 8)
		silenceFrame := make([]byte, (sampleRate/50)*4) // 20ms stereo s16le zeros
		lastEmit := time.Now()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-capCtx.Done():
				return
			case <-ticker.C:
				var pktLen uint32
				if uint32(capClient.call(5, uintptr(unsafe.Pointer(&pktLen)))) != 0 {
					continue
				}
				emitted := false
				for pktLen > 0 {
					var pData unsafe.Pointer
					var numFrames uint32
					var flags uint32
					hr = uint32(capClient.call(3,
						uintptr(unsafe.Pointer(&pData)),
						uintptr(unsafe.Pointer(&numFrames)),
						uintptr(unsafe.Pointer(&flags)),
						0,
						0,
					))
					if hr != 0 {
						break
					}
					if numFrames > 0 {
						var out []byte
						if (flags&audclntBufferFlagsSilent) != 0 || pData == nil {
							out = make([]byte, int(numFrames)*4)
						} else {
							raw := unsafe.Slice((*byte)(pData), int(numFrames)*srcFrameBytes)
							out = ConvertPCMToStereoS16LE(raw, srcCh, bps, isFloat)
						}
						if len(out) > 0 {
							if _, werr := pw.Write(out); werr != nil {
								_ = capClient.call(4, uintptr(numFrames))
								return
							}
							emitted = true
							lastEmit = time.Now()
						}
					}
					_ = capClient.call(4, uintptr(numFrames))
					if uint32(capClient.call(5, uintptr(unsafe.Pointer(&pktLen)))) != 0 {
						break
					}
				}
				// Emit silence ticks while Windows outputs no audio so HTTP WAV clients do not stall
				if !emitted && time.Since(lastEmit) >= 25*time.Millisecond {
					if _, werr := pw.Write(silenceFrame); werr != nil {
						return
					}
					lastEmit = time.Now()
				}
			}
		}
	}()

	res := <-resCh
	if res.err != nil {
		cancel()
		_ = pr.Close()
		<-doneCh
		return nil, res.err
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			_ = pr.Close()
			select {
			case <-doneCh:
			case <-time.After(1500 * time.Millisecond):
			}
		})
	}

	return &nativeStream{
		Reader:      pr,
		SampleRate:  res.sampleRate,
		Channels:    2,
		BackendName: "wasapi-loopback",
		DisplayName: res.displayName,
		Cleanup:     cleanup,
	}, nil
}
