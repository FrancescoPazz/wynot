//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// session types lines into a real interactive shell on a real terminal.
const session = `
import os, pty, select, sys, time
lines = sys.stdin.read().split("\n")
pid, fd = pty.fork()
if pid == 0:
    os.execvp(sys.argv[1], sys.argv[1:])
out = b""
def drain(t):
    global out
    end = time.time() + t
    while time.time() < end:
        if select.select([fd], [], [], 0.05)[0]:
            try: b = os.read(fd, 65536)
            except OSError: return
            if not b: return
            out += b
            # Fish asks what kind of terminal this is, and waits for an answer.
            if b"\x1b[c" in b or b"\x1b[0c" in b: os.write(fd, b"\x1b[?62;c")
drain(1.2)
for l in lines:
    os.write(fd, l.encode() + b"\r")
    drain(1.0)
os.write(fd, b"\x04")
drain(0.5)
sys.stdout.buffer.write(out)
`

func TestShellHooks(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 for a pseudo terminal")
	}
	for name, argv := range map[string][]string{
		"bash": {"bash", "--rcfile", "RC", "-i"},
		"zsh":  {"zsh", "-i"},
		"fish": {"fish", "--no-config", "-i", "-C", "source RC"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath(argv[0]); err != nil {
				t.Skip(name + " is not installed")
			}
			p := newProject(t, checker+`echo 1 > a.txt; git add .; git commit -qm 1`)
			home := filepath.Join(filepath.Dir(p.dir), "home")
			os.Mkdir(home, 0o755)
			rc := filepath.Join(home, ".zshrc")
			hook, err := exec.Command(binary, "init", name).Output()
			if err != nil {
				t.Fatal(err)
			}
			extra := ""
			if name == "bash" {
				// The default on Debian and Ubuntu, which makes history unreliable.
				extra = "HISTCONTROL=ignoreboth\nPROMPT_COMMAND='other_tool=1'\n"
			}
			os.WriteFile(rc, []byte(extra+string(hook)), 0o644)
			for i := range argv {
				argv[i] = strings.ReplaceAll(argv[i], "RC", rc)
			}
			run := func(lines ...string) string {
				cmd := exec.Command("python3", append([]string{"-c", session}, argv...)...)
				cmd.Dir = p.dir
				cmd.Env = append(p.env, "HOME="+home, "ZDOTDIR="+home, "TERM=xterm", "NO_COLOR=1", "XDG_CONFIG_HOME="+home, "XDG_DATA_HOME="+home)
				cmd.Stdin = strings.NewReader(strings.Join(lines, "\n"))
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				time.Sleep(300 * time.Millisecond)
				return string(out)
			}
			log := func() string {
				cmd := exec.Command(binary, "log")
				cmd.Dir, cmd.Env = p.dir, p.env
				out, _ := cmd.Output()
				return string(out)
			}

			run("./check.sh", "", "./check.sh", "ls", "TOKEN=hunter2 ./check.sh")
			if l := log(); !strings.Contains(l, "✓ ./check.sh ") || strings.Contains(l, " ls") || strings.Contains(l, "hunter2") {
				t.Fatalf("log after success:\n%s", l)
			}
			// A failing command with a leading space is private: it must not be
			// recorded, nor blamed on the command before it.
			out := run("./check.sh", " ./missing.sh", " false")
			if l := log(); strings.Contains(l, "✗") || strings.Contains(l, "missing") || strings.Contains(out, "this worked") {
				t.Fatalf("leading space was not respected:\n%s\n%s", l, out)
			}
			p.sh(`echo BUG >> a.txt`)
			out = run("./check.sh", "./check.sh", "echo code=$?", "sh -c 'exit 7'", "echo code=$?")
			if n := strings.Count(out, "this worked"); n != 1 {
				t.Fatalf("hint shown %d times, want once:\n%s", n, out)
			}
			if name != "fish" && !strings.Contains(out, "code=7") {
				t.Fatalf("exit code was lost:\n%s", out)
			}
			if l := log(); !strings.Contains(l, "✗ ./check.sh ") {
				t.Fatalf("log after failure:\n%s", l)
			}
			// And now the whole point: "wynot" alone explains it.
			cmd := exec.Command(binary, "--yes")
			cmd.Dir, cmd.Env = p.dir, p.env
			b, _ := cmd.CombinedOutput()
			if !strings.Contains(string(b), "a.txt:2") {
				t.Fatalf("got\n%s", b)
			}
		})
	}
}

func TestHookIsFast(t *testing.T) {
	p := newProject(t, `touch f; git add .; git commit -qm 1`)
	best := time.Hour
	for range 10 {
		cmd := exec.Command(binary, "hook", "0", "sh", "ls -la")
		cmd.Dir, cmd.Env = p.dir, p.env
		start := time.Now()
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		best = min(best, time.Since(start))
	}
	if best > 60*time.Millisecond {
		t.Fatalf("the hook takes %s", best)
	}
	t.Logf("best of 10: %s", best)
}
