package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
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
		sh = "/bin/sh"
	}
	return []string{sh, "-c", c.Line}
}

// Result is the outcome of one run.
type Result struct {
	Passed   bool
	TimedOut bool
	Output   string // the last part of what was printed
	Took     time.Duration
}

const keepOutput = 256 << 10

// tail keeps the end of a stream.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*keepOutput {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-keepOutput:]...)
	}
	return len(p), nil
}

// Run executes the command in the copy. dir is relative to the project. The
// error is only set when ctx was cancelled.
func (b *Box) Run(ctx context.Context, c Command, dir string, environ []string, timeout time.Duration) (Result, error) {
	wd := filepath.Join(b.Dir, dir)
	os.MkdirAll(wd, 0o755)

	argv, move := c.argv(), mover(b.Root, b.Dir)
	mapped := make([]string, len(argv))
	for i, a := range argv {
		mapped[i] = move(a)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env := b.environ(environ, wd)
	cmd := exec.CommandContext(runCtx, lookPath(mapped[0], env, wd), mapped[1:]...)
	cmd.Args[0] = mapped[0]
	cmd.Dir, cmd.Env = wd, env
	out := &tail{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second

	start := time.Now()
	g, err := newGroup(cmd)
	if err == nil {
		defer g.close()
		cmd.Cancel = g.kill
		err = g.start()
	}
	if err == nil {
		err = cmd.Wait()
		g.kill() // servers left in the background
	}
	if err == exec.ErrWaitDelay {
		err = nil // it passed, but something it started kept the output open
	}
	r := Result{Passed: err == nil, TimedOut: runCtx.Err() == context.DeadlineExceeded, Output: string(out.buf), Took: time.Since(start)}
	return r, ctx.Err()
}

// environ rewrites variables that point into the project so that they point
// into the copy.
func (b *Box) environ(base []string, wd string) []string {
	var env []string
	move, sep := mover(b.Root, b.Dir), string(os.PathListSeparator)
	pythonPath := strings.Join(b.pyPath, sep)
	for _, kv := range base {
		name, val, _ := strings.Cut(kv, "=")
		switch sameCase(name) {
		case "PWD", "OLDPWD", "PYTHONDONTWRITEBYTECODE":
			continue
		case "PYTHONPATH":
			if pythonPath != "" && val != "" {
				pythonPath += sep
			}
			pythonPath += move(val)
			continue
		}
		env = append(env, name+"="+move(val))
	}
	if pythonPath != "" {
		env = append(env, "PYTHONPATH="+pythonPath)
	}
	// Python decides whether a .pyc is fresh by size and whole seconds, which
	// is not enough when files are swapped this quickly.
	return append(env, "PWD="+wd, "PYTHONDONTWRITEBYTECODE=1")
}

// sameCase makes names of variables comparable: on Windows, Path is PATH.
func sameCase(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

// mover returns a function that replaces a directory wherever it appears as a
// complete path prefix. On Windows, C:\app, c:/App and C:\\app are the same.
func mover(from, to string) func(string) string {
	pattern := regexp.QuoteMeta(from)
	if runtime.GOOS == "windows" {
		pattern = "(?i)" + strings.ReplaceAll(pattern, `\\`, `([\\/]+)`)
	}
	re := regexp.MustCompile(pattern)
	return func(s string) string {
		var out strings.Builder
		done := 0
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			start, end := m[0], m[1]
			if start > 0 && isPathByte(s[start-1]) || end < len(s) && s[end] != '/' && isPathByte(s[end]) {
				continue
			}
			with := to
			if len(m) > 2 { // written the way it was
				with = strings.ReplaceAll(to, `\`, s[m[2]:m[3]])
			}
			out.WriteString(s[done:start])
			out.WriteString(with)
			done = end
		}
		out.WriteString(s[done:])
		return out.String()
	}
}

func isPathByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("/._-~+@%", c) >= 0 || c >= 0x80
}

// lookPath resolves a program with the PATH the command will see, not ours.
// On Windows it also finds the extension, as in npm.cmd.
func lookPath(name string, env []string, wd string) string {
	if filepath.Base(name) != name {
		if runtime.GOOS == "windows" {
			if full, err := exec.LookPath(absolute(name, wd)); err == nil {
				return full
			}
		}
		return name
	}
	for _, kv := range env {
		if k, p, _ := strings.Cut(kv, "="); sameCase(k) == "PATH" {
			for _, d := range filepath.SplitList(p) {
				if full, err := exec.LookPath(filepath.Join(absolute(d, wd), name)); err == nil {
					return full
				}
			}
		}
	}
	return name
}

func absolute(p, wd string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(wd, p)
}
