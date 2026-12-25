package gittest

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

var allowed = regexp.MustCompile(`\(A;[^;]*;[^;]*;[^;]*;[^;]*;([^)]*)\)`)

// Readable lists what other users can read in dir, itself included, and who
// they are. The system and administrators always can.
func Readable(t testing.TB, dir string) (found []string) {
	t.Helper()
	cmd := exec.Command("powershell", "-NoProfile", "-Command",
		`@(Get-Item -Force -LiteralPath $env:DIR) + @(Get-ChildItem -Force -Recurse -LiteralPath $env:DIR) | ForEach-Object { $_.FullName + '|' + (Get-Acl -LiteralPath $_.FullName).Sddl }`)
	cmd.Env = append(os.Environ(), "DIR="+dir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me, err := user.User.Sid.String()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		path, rules, _ := strings.Cut(strings.TrimSpace(line), "|")
		entries := allowed.FindAllStringSubmatch(rules, -1)
		if len(entries) == 0 {
			t.Fatalf("no permissions found in %q", line)
		}
		for _, e := range entries {
			// LA is short for the built-in administrator, whose number is always 500.
			if e[1] != "SY" && e[1] != "BA" && e[1] != me && !(e[1] == "LA" && strings.HasSuffix(me, "-500")) {
				found = append(found, path+" by "+e[1])
			}
		}
	}
	return found
}
