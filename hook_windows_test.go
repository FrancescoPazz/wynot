package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PowerShell reads lines from standard input as if they were typed.
func TestPowerShellHook(t *testing.T) {
	for _, name := range []string{"powershell", "pwsh"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath(name); err != nil {
				t.Skip(name + " is not installed")
			}
			p := newProject(t, `printf '@findstr /n BUG a.txt & if errorlevel 1 (exit /b 0) else (exit /b 1)\r\n' > check.cmd; echo 1 > a.txt; git add .; git commit -qm 1`)
			// Version 5.1 does not expect UTF-8 from programs, and user names have accents.
			self := filepath.Join(filepath.Dir(p.dir), "Niccolò & co", "wynot.exe")
			os.Mkdir(filepath.Dir(self), 0o755)
			// A copy, because a link cannot be deleted while other tests run the original.
			program, err := os.ReadFile(binary)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(self, program, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { // the hook may still be at work in the background
				for i := 0; i < 200 && os.Remove(self) != nil; i++ {
					time.Sleep(100 * time.Millisecond)
				}
			})
			p.env = append(p.env, "WYNOT_SELF="+self, "NO_COLOR=1")
			run := func(lines ...string) string {
				load := `& $env:WYNOT_SELF init ` + name + ` | Out-String | Invoke-Expression`
				start := []string{`function prompt { "P[$?]> " }`, load, load, "Set-StrictMode -Version Latest"}
				cmd := exec.Command(name, "-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass")
				cmd.Dir, cmd.Env = p.dir, p.env
				cmd.Stdin = strings.NewReader(strings.Join(append(start, lines...), "\r\n") + "\r\nexit 0\r\n")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				return string(out)
			}
			log := func() string {
				cmd := exec.Command(self, "log")
				cmd.Dir, cmd.Env = p.dir, p.env
				out, _ := cmd.Output()
				return string(out)
			}
			// What the hook sees is written in the background.
			waitFor := func(text string) string {
				t.Helper()
				for range 100 {
					if l := log(); strings.Contains(l, text) {
						time.Sleep(time.Second) // for the others
						return log()
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Fatalf("%q was never recorded:\n%s", text, log())
				return ""
			}

			out := run(`.\check.cmd`, "", `.\check.cmd`, "Get-ChildItem", `"a text"`, `$env:TOKEN = 'hunter2'; .\check.cmd`, `.\check.cmd "a b" 'c' # x`)
			if l := waitFor(`√ .\check.cmd "a b" 'c' # x `); !strings.Contains(l, `√ .\check.cmd `) || strings.Contains(l, "Get-") || strings.Contains(l, "text") || strings.Contains(l, "hunter2") {
				t.Fatalf("log after success:\n%s\n%s", l, out)
			}
			if !strings.Contains(out, "P[True]> ") || strings.Contains(out, "P[False]") {
				t.Fatalf("the prompt was changed:\n%s", out)
			}
			// A failing command with a leading space is private: it must not be
			// recorded, nor blamed on the command before it.
			out = run(` .\check.cmd private`, ` cmd /c "exit 3"`, `.\check.cmd last`)
			if l := waitFor("last"); strings.Contains(l, "×") || strings.Contains(l, "private") || strings.Contains(out, "this worked") {
				t.Fatalf("leading space was not respected:\n%s\n%s", l, out)
			}
			p.sh(`echo BUG >> a.txt`)
			out = run(`.\check.cmd`)
			waitFor(`× .\check.cmd `)
			out += run(`.\check.cmd`, `cmd /c "exit 7"`, `"code=$LASTEXITCODE"`)
			if n := strings.Count(out, "this worked"); n != 1 {
				t.Fatalf("hint shown %d times, want once:\n%s", n, out)
			}
			if !strings.Contains(out, "P[False]> ") || !strings.Contains(out, "code=7") {
				t.Fatalf("$? or the exit code was lost:\n%s", out)
			}
			// And now the whole point: "wynot" alone explains it.
			cmd := exec.Command(self, "--yes")
			cmd.Dir, cmd.Env = p.dir, p.env
			b, _ := cmd.CombinedOutput()
			if !strings.Contains(string(b), "a.txt:2") {
				t.Fatalf("got\n%s", b)
			}
		})
	}
}
