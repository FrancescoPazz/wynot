package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const defaultShell = "cmd"

// quote writes the command line of a batch file, which cmd runs. Everything
// else understands the way Go does it.
func quote(cmd *exec.Cmd) {
	if ext := strings.ToLower(filepath.Ext(cmd.Path)); ext == ".bat" || ext == ".cmd" {
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /e:on /v:off /s /c "` + batchLine(cmd.Path, cmd.Args[1:]) + `"`}
		cmd.Path = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
}

// quoteLine gives cmd the line exactly as it was typed. With /s it only takes
// away the first quote and the last.
func quoteLine(cmd *exec.Cmd) {
	if strings.EqualFold(filepath.Base(cmd.Path), "cmd.exe") {
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /s /c "` + cmd.Args[len(cmd.Args)-1] + `"`}
	}
}

// batchLine builds the command line for a batch file. It is read by cmd, which
// has rules of its own: outside quotes & and | start another command, and
// %NAME% is replaced even inside them.
func batchLine(script string, args []string) string {
	// The value of %cd:~,% is always empty, so what is left is a plain %. A quote
	// becomes two, as programs built with Microsoft's compiler expect.
	safe := strings.NewReplacer(`"`, `""`, "%", "%%cd:~,%")
	line := `"` + safe.Replace(script) + `"`
	for _, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\"&|<>^%()!'`,;=") {
			line += " " + a
			continue
		}
		slashes := len(a) - len(strings.TrimRight(a, `\`)) // they would escape the quote
		line += ` "` + safe.Replace(a) + strings.Repeat(`\`, slashes) + `"`
	}
	return line
}
