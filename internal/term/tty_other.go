//go:build ios || (!linux && !darwin && !android && !windows && !freebsd && !openbsd && !netbsd)

package term

import (
	"context"
	"os"
)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// startRawKeyReader falls back cleanly to line-based command mode on iOS/exotic OSes without CGo.
func startRawKeyReader(_ context.Context) (<-chan []byte, func(), bool) {
	return nil, func() {}, false
}
