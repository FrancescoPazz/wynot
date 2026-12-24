package sandbox

import "os/exec"

// Not enough yet: what the command started keeps running. It needs a job object.

func ownGroup(cmd *exec.Cmd) {}

func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
