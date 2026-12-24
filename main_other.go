//go:build !unix

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "wynot runs on macOS and Linux. On Windows, use it inside WSL.")
	os.Exit(1)
}
