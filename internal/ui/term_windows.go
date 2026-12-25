package ui

import (
	"os"
	"syscall"
	"unsafe"
)

// The usual fonts of a console, such as Consolas, have no ✓.
const Check, Cross, Hint = "√", "×", "»"

var frames = []string{"|", "/", "-", "\\"}

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	setConsoleMode = kernel32.NewProc("SetConsoleMode")
	screenInfo     = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

// ansi makes sure that a terminal understands colors and can redraw a line.
func ansi(f *os.File) bool {
	const virtualTerminal = 4 // ENABLE_VIRTUAL_TERMINAL_PROCESSING, since Windows 10
	var mode uint32
	h := syscall.Handle(f.Fd())
	if err := syscall.GetConsoleMode(h, &mode); err != nil {
		return false
	}
	ok, _, _ := setConsoleMode.Call(uintptr(h), uintptr(mode|virtualTerminal))
	return ok != 0
}

// termWidth returns 0 when f is not a terminal.
func termWidth(f *os.File) int {
	var mode uint32
	h := syscall.Handle(f.Fd())
	if syscall.GetConsoleMode(h, &mode) != nil {
		return 0
	}
	// CONSOLE_SCREEN_BUFFER_INFO
	var info struct {
		_, _                     [2]int16
		_                        uint16
		left, top, right, bottom int16
		_                        [2]int16
	}
	if ok, _, _ := screenInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 80 // the keyboard, which has no width
	}
	return int(info.right-info.left) + 1
}
