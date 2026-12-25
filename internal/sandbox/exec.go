package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Command is what the user typed, either as separate arguments or as a line
// for their shell.
type Command struct {
	Args  []string
	Line  string
	Shell string // used with Line
}

func (c Command) argv() []string {
	if len(c.Args) > 0 {
		return c.Args
	}
	sh := c.Shell
	if sh == "" {
		sh = defaultShell
	}
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(sh)), ".exe") {
	case "powershell", "pwsh":
		// On its own it turns every failure into exit code 1.
		return []string{sh, "-NoLogo", "-NoProfile", "-Command", c.Line + "\nif ($?) { exit 0 }; if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1"}
	case "cmd":
		return []string{sh, "/d", "/s", "/c", c.Line}
	}
	return []string{sh, "-c", c.Line}
}

// Exec prepares the command as a process that runs in wd. env can be nil, for
// our own variables. move, if there is one, changes the paths in the arguments.
func (c Command) Exec(ctx context.Context, wd string, env []string, move func(string) string) *exec.Cmd {
	var argv []string
	for _, a := range c.argv() {
		if move != nil {
			a = move(a)
		}
		argv = append(argv, a)
	}
	look := env
	if look == nil {
		look = os.Environ()
	}
	cmd := exec.CommandContext(ctx, lookPath(argv[0], look, wd), argv[1:]...)
	cmd.Args[0] = argv[0]
	cmd.Dir, cmd.Env = wd, env
	if quote(cmd); len(c.Args) == 0 {
		quoteLine(cmd)
	}
	return cmd
}
