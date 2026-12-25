//go:build !unix && !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "wynot runs on macOS, Linux and Windows.")
	os.Exit(1)
}
