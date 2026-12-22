//go:build windows || ios || (!linux && !darwin && !android && !freebsd && !openbsd && !netbsd)

package term

import "os"

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// enableRawMode falls back cleanly to line-based command mode on Windows/iOS without CGo.
func enableRawMode() (restore func(), ok bool) {
	return func() {}, false
}
