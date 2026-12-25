//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

func interruptible(cmd *exec.Cmd) {}

func interrupt(cmd *exec.Cmd) error { return cmd.Process.Signal(syscall.SIGINT) }
