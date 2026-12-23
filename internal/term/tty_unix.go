//go:build linux || darwin || android || freebsd || openbsd || netbsd

package term

import (
	"context"
	"os"
	"os/exec"
)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// startRawKeyReader switches a Unix TTY into cbreak/no-echo mode using stty (zero CGo deps)
// and emits raw keypress sequences on the returned channel.
func startRawKeyReader(ctx context.Context) (<-chan []byte, func(), bool) {
	if !isTerminal(os.Stdin) {
		return nil, func() {}, false
	}
	cmd := exec.Command("stty", "-icanon", "min", "1", "-echo")
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return nil, func() {}, false
	}
	restore := func() {
		r := exec.Command("stty", "sane")
		r.Stdin = os.Stdin
		_ = r.Run()
	}

	keyCh := make(chan []byte, 16)
	go func() {
		defer close(keyCh)
		buf := make([]byte, 8)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case keyCh <- cp:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return keyCh, restore, true
}
