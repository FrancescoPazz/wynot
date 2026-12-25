//go:build unix

package sandbox

import "os/exec"

const defaultShell = "/bin/sh"

func quote(cmd *exec.Cmd)     {} // arguments arrive as they are
func quoteLine(cmd *exec.Cmd) {}
