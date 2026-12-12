package tui

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

// Console mode bits, from the Windows console API.
const (
	enableProcessedInput            = 0x0001
	enableLineInput                 = 0x0002
	enableEchoInput                 = 0x0004
	enableVirtualTerminalInput      = 0x0200
	enableProcessedOutput           = 0x0001
	enableVirtualTerminalProcessing = 0x0004
)

// IsTerminal reports whether f is a console.
func IsTerminal(f *os.File) bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode) == nil
}

func setMode(h syscall.Handle, mode uint32) error {
	if r, _, err := procSetConsoleMode.Call(uintptr(h), uintptr(mode)); r == 0 {
		return err
	}
	return nil
}

// makeRaw turns off line input and echo and turns on escape sequences both
// ways, so keys arrive as they would on a Unix terminal.
func makeRaw(in, out *os.File) (func(), error) {
	hin, hout := syscall.Handle(in.Fd()), syscall.Handle(out.Fd())
	var oldIn, oldOut uint32
	if err := syscall.GetConsoleMode(hin, &oldIn); err != nil {
		return nil, err
	}
	if err := syscall.GetConsoleMode(hout, &oldOut); err != nil {
		return nil, err
	}
	rawIn := oldIn&^(enableLineInput|enableEchoInput|enableProcessedInput) | enableVirtualTerminalInput
	if err := setMode(hin, rawIn); err != nil {
		return nil, err
	}
	if err := setMode(hout, oldOut|enableProcessedOutput|enableVirtualTerminalProcessing); err != nil {
		_ = setMode(hin, oldIn)
		return nil, err
	}
	return func() {
		_ = setMode(hin, oldIn)
		_ = setMode(hout, oldOut)
	}, nil
}

type coord struct{ X, Y int16 }

type smallRect struct{ Left, Top, Right, Bottom int16 }

type consoleScreenBufferInfo struct {
	Size              coord
	CursorPosition    coord
	Attributes        uint16
	Window            smallRect
	MaximumWindowSize coord
}

// size returns the console window's columns and rows.
func size(out *os.File) (int, int, error) {
	var info consoleScreenBufferInfo
	if r, _, err := procGetConsoleScreenBufferInfo.Call(out.Fd(), uintptr(unsafe.Pointer(&info))); r == 0 {
		return 0, 0, err
	}
	return int(info.Window.Right-info.Window.Left) + 1, int(info.Window.Bottom-info.Window.Top) + 1, nil
}
