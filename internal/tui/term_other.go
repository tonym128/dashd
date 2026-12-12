//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package tui

import (
	"errors"
	"os"
)

var errUnsupported = errors.New("the terminal UI is not supported on this system; use -once for a single frame")

// IsTerminal is false here: raw mode is not implemented for this system.
func IsTerminal(*os.File) bool { return false }

func makeRaw(_, _ *os.File) (func(), error) { return nil, errUnsupported }

func size(*os.File) (int, int, error) { return 0, 0, errUnsupported }
