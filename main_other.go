//go:build !unix && !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "wynot runs on macOS and Linux.")
	os.Exit(1)
}
