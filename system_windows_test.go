package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/FrancescoPazz/wynot/internal/hunt"
)

// Ctrl-Break can be sent to one group of processes. Ctrl-C would reach the tests too.
func interruptible(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func interrupt(cmd *exec.Cmd) error {
	ok, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent").Call(syscall.CTRL_BREAK_EVENT, uintptr(cmd.Process.Pid))
	if ok == 0 {
		return err
	}
	return nil
}

// Windows has a bash.exe that starts WSL, where a command would find other programs.
func TestFindsTheBashOfGit(t *testing.T) {
	wsl := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsl, "bash.bat"), []byte("@echo Linux\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wsl+";"+filepath.Dir(git)) // as in PowerShell: no ls, no grep
	path, err := findShell("bash")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(path, "-c", "uname -s && command -v grep").CombinedOutput()
	if err != nil || strings.HasPrefix(string(out), "Linux") {
		t.Fatalf("%s: %s %v", path, out, err)
	}
}

// A line in quotes is for the shell it was typed in, and batch files such as
// npm.cmd are programs like any other.
func TestTypedInEveryShell(t *testing.T) {
	t.Parallel()
	self := strings.ReplaceAll(binary, "/", `\`)
	for name, line := range map[string]string{
		"cmd":              `cmd /d /s /c ""` + self + `" --json "findstr BUG a.txt >nul && exit 3 || exit 0""`,
		"cmd program":      `cmd /d /s /c ""` + self + `" --json check "50%" "a & b""`,
		"PowerShell":       `powershell -NoProfile -Command "& '` + self + `' --json 'if ((Get-Content a.txt) -contains ''BUG'') { cmd /c exit 3 }'; exit $LASTEXITCODE"`,
		"PowerShell batch": `powershell -NoProfile -Command "& '` + self + `' --json .\check.cmd 50% 'a & b'; exit $LASTEXITCODE"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, `printf '@if not "%%~1/%%~2"=="50%%%%/a & b" exit /b 4\r\n@findstr BUG a.txt >nul & if errorlevel 1 (exit /b 0) else (exit /b 3)\r\n' > check.cmd
				printf '1\r\n' > a.txt; echo 1 > b.txt; git add . 2>/dev/null; git commit -qm 1; printf '1\r\nBUG\r\n' > a.txt; echo 2 > b.txt`)
			cmd := exec.Command(strings.Fields(line)[0])
			cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
			cmd.Dir, cmd.Env = p.dir, p.env
			var log strings.Builder
			cmd.Stderr = &log
			out, _ := cmd.Output()
			if code := cmd.ProcessState.ExitCode(); code != 3 {
				t.Errorf("exit code %d", code)
			}
			var r hunt.Result
			if err := json.Unmarshal(out, &r); err != nil {
				t.Fatalf("%v: %s\n%s", err, out, log.String())
			}
			p.expect(&r, log.String(), hunt.Found, "a.txt:2")
		})
	}
}
