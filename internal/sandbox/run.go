//go:build unix

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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

	argv := c.argv()
	mapped := make([]string, len(argv))
	for i, a := range argv {
		mapped[i] = moveRoot(a, b.Root, b.Dir)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env := b.environ(environ, wd)
	cmd := exec.CommandContext(runCtx, lookPath(mapped[0], env, wd), mapped[1:]...)
	cmd.Args[0] = mapped[0]
	cmd.Dir, cmd.Env = wd, env
	out := &tail{}
	cmd.Stdout, cmd.Stderr = out, out
	// Its own process group, so that everything it started can be stopped.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second

	start := time.Now()
	err := cmd.Start()
	if err == nil {
		err = cmd.Wait()
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // servers left in the background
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
	pythonPath := strings.Join(b.pyPath, ":")
	for _, kv := range base {
		name, val, _ := strings.Cut(kv, "=")
		switch name {
		case "PWD", "OLDPWD", "PYTHONDONTWRITEBYTECODE":
			continue
		case "PYTHONPATH":
			if pythonPath != "" && val != "" {
				pythonPath += ":"
			}
			pythonPath += moveRoot(val, b.Root, b.Dir)
			continue
		}
		env = append(env, name+"="+moveRoot(val, b.Root, b.Dir))
	}
	if pythonPath != "" {
		env = append(env, "PYTHONPATH="+pythonPath)
	}
	// Python decides whether a .pyc is fresh by size and whole seconds, which
	// is not enough when files are swapped this quickly.
	return append(env, "PWD="+wd, "PYTHONDONTWRITEBYTECODE=1")
}

// moveRoot replaces a directory wherever it appears as a complete path prefix.
func moveRoot(s, from, to string) string {
	var out strings.Builder
	for {
		i := strings.Index(s, from)
		if i < 0 {
			out.WriteString(s)
			return out.String()
		}
		end := i + len(from)
		startOK := i == 0 || !isPathByte(s[i-1])
		endOK := end == len(s) || s[end] == '/' || !isPathByte(s[end])
		out.WriteString(s[:i])
		if startOK && endOK {
			out.WriteString(to)
		} else {
			out.WriteString(from)
		}
		s = s[end:]
	}
}

func isPathByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("/._-~+@%", c) >= 0 || c >= 0x80
}

// lookPath resolves a program with the PATH the command will see, not ours.
func lookPath(name string, env []string, wd string) string {
	if strings.Contains(name, "/") {
		return name
	}
	for _, kv := range env {
		if p, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, d := range filepath.SplitList(p) {
				if d == "" {
					d = "."
				}
				if !filepath.IsAbs(d) {
					d = filepath.Join(wd, d)
				}
				full := filepath.Join(d, name)
				if fi, err := os.Stat(full); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
					return full
				}
			}
		}
	}
	return name
}
