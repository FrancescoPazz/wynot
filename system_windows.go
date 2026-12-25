package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// The program works, but there is no release for Windows yet, and how to install
// it is not decided. The tests build it without this line.
var unsupported = "wynot runs on macOS and Linux. On Windows, use it inside WSL."

const commonShell = "powershell"

// userShell is the shell that started wynot: whoever types a line in PowerShell
// writes PowerShell. Without one it is cmd, which every Windows has.
func userShell() string {
	all, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "cmd"
	}
	defer syscall.CloseHandle(all)
	parent := os.Getppid() // once: it goes through all processes too
	e := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	for err = syscall.Process32First(all, &e); err == nil; err = syscall.Process32Next(all, &e) {
		if int(e.ProcessID) != parent {
			continue
		}
		name := strings.TrimSuffix(strings.ToLower(syscall.UTF16ToString(e.ExeFile[:])), ".exe")
		switch name {
		case "powershell", "pwsh", "bash", "zsh", "fish", "sh":
			return name
		}
	}
	return "cmd"
}

// findShell prefers the bash of Git: the one of Windows starts WSL, which has other
// programs. The one in "bin" also finds ls, grep and the like, as in Git Bash.
func findShell(name string) (string, error) {
	if name == "bash" || name == "sh" {
		dir, _ := exec.Command("git", "--exec-path").Output()
		if path, err := exec.LookPath(filepath.Join(strings.TrimSpace(string(dir)), "../../../bin", name)); err == nil {
			return path, nil
		}
	}
	return exec.LookPath(name)
}

// detach lets a command outlive the shell that started us. It gets a hidden
// console: without any, every program it starts would open a window.
func detach(cmd *exec.Cmd) {
	const noWindow = 0x08000000 // CREATE_NO_WINDOW
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: noWindow}
}
