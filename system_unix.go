//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

const unsupported = "" // why wynot cannot run on this system

// detach lets a command outlive the shell that started us.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
