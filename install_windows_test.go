package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// scan holds the first file with that suffix that appears in a directory for a while.
func scan(dir, suffix string) (stop func() (held int)) {
	done, held := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for ; ; time.Sleep(time.Millisecond) {
			select {
			case <-done:
				held <- n
				return
			default:
			}
			found, _ := filepath.Glob(filepath.Join(strings.ReplaceAll(dir, "[", "?"), "*", "*"+suffix))
			deeper, _ := filepath.Glob(filepath.Join(strings.ReplaceAll(dir, "[", "?"), "*", "*", "*"+suffix))
			for _, p := range append(found, deeper...) {
				name, _ := syscall.UTF16PtrFromString(p)
				// Others can read it, but not write, move or delete it.
				h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
				for end := time.Now().Add(time.Second); err == syscall.Errno(32) && time.Now().Before(end); { // it is being written: be there first when that ends
					h, err = syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
				}
				if err == nil {
					time.Sleep(time.Second)
					syscall.CloseHandle(h)
					n++
					<-done
					held <- n
					return
				}
			}
		}
	}()
	return func() int { close(done); return <-held }
}

// The installer is run as people run it: downloaded, and never saved as a script.
func TestInstaller(t *testing.T) {
	const key = `Software\wynot-test` // in place of the real variables of the user
	for _, name := range []string{"powershell", "pwsh"} {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LookPath(name); err != nil {
				t.Skip(name + " is not installed")
			}
			program, err := os.ReadFile(binary)
			if err != nil {
				t.Fatal(err)
			}
			script, err := os.ReadFile("install.ps1")
			if err != nil || bytes.Count(script, []byte("'Environment'")) != 1 {
				t.Fatalf("where are the variables of the user? %v", err)
			}
			files := map[string][]byte{"/install.ps1": bytes.Replace(script, []byte("'Environment'"), []byte("'"+key+"'"), 1)}
			publish := func(exe []byte) {
				var sums, b bytes.Buffer
				z := zip.NewWriter(&b)
				w, _ := z.Create("wynot.exe")
				w.Write(exe)
				z.Close()
				for _, arch := range []string{"amd64", "arm64"} {
					file := "wynot_windows_" + arch + ".zip"
					files["/"+file] = b.Bytes()
					fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(b.Bytes()), file)
				}
				files["/checksums.txt"] = sums.Bytes()
			}
			web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if files[r.URL.Path] == nil {
					http.NotFound(w, r)
				}
				w.Write(files[r.URL.Path])
			}))
			defer web.Close()

			root := filepath.Join(t.TempDir(), "Niccolò & co [1]") // user names can be like this
			tmp := filepath.Join(root, "tmp")
			os.MkdirAll(tmp, 0o755)
			ps := func(line string, env ...string) (string, error) {
				cmd := exec.Command(name, "-NoProfile", "-Command", line)
				cmd.Env = append(append(os.Environ(), "WYNOT_URL="+web.URL, "LOCALAPPDATA="+root, "TEMP="+tmp, "TMP="+tmp), env...)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			install := "irm " + web.URL + "/install.ps1 | iex"
			is := func(p string, want []byte) {
				t.Helper()
				if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s: not the expected program (%d bytes, %v)", p, len(got), err)
				}
				if left, _ := os.ReadDir(tmp); len(left) > 0 {
					t.Fatalf("left behind: %v", left)
				}
			}

			mine := filepath.Join(root, "my tools")
			publish(program)
			// Whatever the user has set in that terminal must not matter.
			if out, err := ps("Set-StrictMode -Version Latest; $ErrorActionPreference = 'SilentlyContinue'; "+install, "WYNOT_BIN="+mine); err != nil || !strings.Contains(out, "Installed wynot") {
				t.Fatalf("%v\n%s", err, out)
			}
			is(filepath.Join(mine, "wynot.exe"), program)

			// Update it while it is running, as it can be after a command.
			p := newProject(t, "")
			busy := exec.Command(filepath.Join(mine, "wynot.exe"), "ping", "-n", "60", "127.0.0.1")
			busy.Dir, busy.Env = p.dir, p.env
			if err := busy.Start(); err != nil {
				t.Fatal(err)
			}
			defer exec.Command("taskkill", "/t", "/f", "/pid", fmt.Sprint(busy.Process.Pid)).Run()
			time.Sleep(500 * time.Millisecond)
			next := append(bytes.Clone(program), 0)
			publish(next)
			if out, err := ps(install, "WYNOT_BIN="+mine); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			is(filepath.Join(mine, "wynot.exe"), next)

			// A program that does not start and a damaged download change nothing.
			publish([]byte("not a program"))
			if out, err := ps(install, "WYNOT_BIN="+mine); err == nil {
				t.Fatal(out)
			}
			is(filepath.Join(mine, "wynot.exe"), next)
			for file := range files {
				if strings.HasSuffix(file, ".zip") {
					files[file] = files[file][:len(files[file])/2]
				}
			}
			if out, err := ps(install, "WYNOT_BIN="+mine); err == nil || !strings.Contains(out, "checksum") {
				t.Fatalf("%v\n%s", err, out)
			}
			is(filepath.Join(mine, "wynot.exe"), next)

			// With nothing running, nothing old is kept.
			exec.Command("taskkill", "/t", "/f", "/pid", fmt.Sprint(busy.Process.Pid)).Run()
			busy.Wait()
			publish(program)
			if out, err := ps(install, "WYNOT_BIN="+mine); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if all, _ := os.ReadDir(mine); len(all) != 1 {
				t.Fatalf("%v", all)
			}

			// Virus scanners open new files, and nobody can move or delete them for a moment.
			for _, suffix := range []string{".exe", ".zip"} {
				stop := scan(tmp, suffix)
				out, err := ps(install, "WYNOT_BIN="+mine)
				if n := stop(); err != nil || n != 1 {
					t.Fatalf("%v, %d files held\n%s", err, n, out)
				}
				is(filepath.Join(mine, "wynot.exe"), program)
			}

			// Without a directory of your own, it is added to the Path, once. The rest stays as it is.
			reg := `[Microsoft.Win32.Registry]::CurrentUser`
			if out, err := ps(reg + `.CreateSubKey('` + key + `').SetValue('Path', '%USERPROFILE%\a;C:\b;', 'ExpandString')`); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			defer ps(reg + `.DeleteSubKey('` + key + `')`)
			publish(program)
			for range 2 {
				if out, err := ps(install+"; (Get-Command wynot).Source", "WYNOT_BIN="); err != nil || !strings.Contains(out, `Programs\wynot\wynot.exe`) {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			is(filepath.Join(root, `Programs\wynot\wynot.exe`), program)
			out, _ := ps(`$k = ` + reg + `.OpenSubKey('` + key + `'); $p = $k.GetValue('Path', '', 'DoNotExpandEnvironmentNames'); $k.GetValueKind('Path'); $p -eq '%USERPROFILE%\a;C:\b;' + $env:LOCALAPPDATA + '\Programs\wynot'`)
			if strings.Join(strings.Fields(out), " ") != "ExpandString True" {
				t.Fatal(out)
			}
		})
	}
}
