package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FrancescoPazz/wynot/internal/gittest"
)

func output(t *testing.T, c Command, wd string) (string, int) {
	t.Helper()
	out, err := c.Exec(context.Background(), wd, os.Environ(), nil).CombinedOutput()
	code := 0
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), code
}

// A line has to reach the shell the way it was typed, and its exit code has to come back.
func TestLines(t *testing.T) {
	self, _ := os.Executable()
	d := filepath.Join(t.TempDir(), "a & b (1)")
	gittest.Write(t, d, "my show.cmd", "@\""+self+"\" args %*\r\n")
	for _, c := range []struct {
		shell, line, out string
		code             int
	}{
		{"cmd", `".\my show" "a b" c & exit 7`, `["a b" "c"]`, 7},
		{"cmd", `echo "100%" ^& more`, `"100%" & more`, 0},
		{"", `cd . && ".\my show" "x"`, `["x"]`, 0}, // cmd is what every Windows has
		{"powershell", `& './my show' "a b" 'it''s' # why not`, `["a b" "it's"]`, 0},
		{"powershell", `cmd /c "exit 7"`, "", 7},
		{"powershell", `cmd /c "exit 7"; 'fine'`, "fine", 0},
		{"powershell", `Get-Item nope -ErrorAction SilentlyContinue`, "", 1},
		{"powershell", `cmd /c "exit 0"; Get-Item nope -ErrorAction SilentlyContinue`, "", 1},
	} {
		out, code := output(t, Command{Line: c.line, Shell: c.shell}, d)
		if out != c.out || code != c.code {
			t.Errorf("%s: %s\ngot  %s, code %d\nwant %s, code %d", c.shell, c.line, out, code, c.out, c.code)
		}
	}
	if out, code := output(t, Command{Line: "if (", Shell: "powershell"}, d); code != 1 {
		t.Errorf("a line that makes no sense: %d %s", code, out)
	}
}

// Command Prompt also looks in the directory it is in. That must not put a file
// of the project in front of a tool.
func TestProgramsNextToYou(t *testing.T) {
	d, tools := t.TempDir(), t.TempDir()
	gittest.Write(t, d, "build.cmd", "@echo mine\r\n", "tool.cmd", "@echo mine\r\n")
	gittest.Write(t, tools, "tool.cmd", "@echo real\r\n")
	t.Setenv("PATH", tools+";"+os.Getenv("PATH"))
	for name, want := range map[string]string{"build": "mine", "build.cmd": "mine", `.\tool`: "mine", "tool": "real"} {
		if out, _ := output(t, Command{Args: []string{name}}, d); out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}
