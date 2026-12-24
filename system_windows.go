package main

import "os/exec"

// The program compiles, but parts of it are still missing on Windows. Running
// it could leave processes behind, so it stops right at the start.
const unsupported = "wynot runs on macOS and Linux. On Windows, use it inside WSL."

func detach(cmd *exec.Cmd) {}
