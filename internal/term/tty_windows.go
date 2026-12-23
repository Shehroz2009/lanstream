//go:build windows

package term

import (
	"context"
	"os"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")

	msvcrt     = syscall.NewLazyDLL("msvcrt.dll")
	procKbhit  = msvcrt.NewProc("_kbhit")
	procGetwch = msvcrt.NewProc("_getwch")
)

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}

// startRawKeyReader reads instant single keypresses on Windows consoles without CGo
// using msvcrt _kbhit/_getwch and polling context cancellation cleanly.
func startRawKeyReader(ctx context.Context) (<-chan []byte, func(), bool) {
	if !isTerminal(os.Stdin) {
		return nil, func() {}, false
	}

	keyCh := make(chan []byte, 16)
	go func() {
		defer close(keyCh)
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for {
					hit, _, _ := procKbhit.Call()
					if hit == 0 {
						break
					}
					ch, _, _ := procGetwch.Call()
					var seq []byte
					switch ch {
					case 0, 0xe0:
						ext, _, _ := procGetwch.Call()
						switch ext {
						case 77: // Right arrow -> ESC [ C
							seq = []byte{27, '[', 'C'}
						case 75: // Left arrow -> ESC [ D
							seq = []byte{27, '[', 'D'}
						case 72: // Up arrow -> ESC [ A
							seq = []byte{27, '[', 'A'}
						case 80: // Down arrow -> ESC [ B
							seq = []byte{27, '[', 'B'}
						default:
							continue
						}
					case 3, 8, 13, 27:
						seq = []byte{byte(ch)}
					default:
						if ch < 128 {
							seq = []byte{byte(ch)}
						} else if utf8.ValidRune(rune(ch)) {
							seq = utf8.AppendRune(nil, rune(ch))
						} else {
							continue
						}
					}
					select {
					case keyCh <- seq:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return keyCh, func() {}, true
}
