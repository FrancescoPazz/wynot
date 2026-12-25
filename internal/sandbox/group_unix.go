//go:build unix

package sandbox

import (
	"os/exec"
	"syscall"
)

// group is a command and everything it starts, so that all of it can be stopped.
type group struct{ cmd *exec.Cmd }

func newGroup(cmd *exec.Cmd) (*group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &group{cmd}, nil
}

func (g *group) start() error { return g.cmd.Start() }

func (g *group) kill() error { return syscall.Kill(-g.cmd.Process.Pid, syscall.SIGKILL) }

func (g *group) close() {}
