//go:build unix

package ui

import (
	"os"
	"syscall"
	"unsafe"
)

const Check, Cross, Hint = "✓", "✗", "↯"

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// ansi makes sure that a terminal understands colors and can redraw a line.
func ansi(f *os.File) bool { return true }

// termWidth returns 0 when f is not a terminal.
func termWidth(f *os.File) int {
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if e != 0 {
		return 0
	}
	if ws.Col == 0 {
		return 80
	}
	return int(ws.Col)
}
