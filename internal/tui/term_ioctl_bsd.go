//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package tui

import "syscall"

const (
	ioctlGetTermios = syscall.TIOCGETA
	ioctlSetTermios = syscall.TIOCSETA
)
