//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

var unsupported = "" // why wynot cannot run on this system

const commonShell = "zsh"

// userShell runs the lines given to "wynot '<line>'".
func userShell() string { return "/bin/sh" }

func findShell(name string) (string, error) { return exec.LookPath(name) }

// detach lets a command outlive the shell that started us.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
