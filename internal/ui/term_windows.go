package ui

import "os"

// Not done yet: it needs GetConsoleScreenBufferInfo. Until then nothing counts as a terminal.
func termWidth(f *os.File) int { return 0 }
