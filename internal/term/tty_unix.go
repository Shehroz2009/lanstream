//go:build linux || darwin || android || freebsd || openbsd || netbsd

package term

import (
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

// enableRawMode switches a Unix TTY into cbreak/no-echo mode using stty (zero CGo deps).
func enableRawMode() (restore func(), ok bool) {
	if !isTerminal(os.Stdin) {
		return func() {}, false
	}
	cmd := exec.Command("stty", "-icanon", "min", "1", "-echo")
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return func() {}, false
	}
	return func() {
		r := exec.Command("stty", "sane")
		r.Stdin = os.Stdin
		_ = r.Run()
	}, true
}
