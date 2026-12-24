package state

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/FrancescoPazz/wynot/internal/gitx"
)

func find(cs []Change, name string) *Change {
	for i := range cs {
		if cs[i].Name == name {
			return &cs[i]
		}
	}
	return nil
}

func TestCaptureNeverKeepsValues(t *testing.T) {
	d := t.TempDir()
	script := `git init -q && echo .env > .gitignore && echo local.json >> .gitignore &&
		echo 'API_TOKEN="hunter2-dotenv"' > .env && echo '{"p":"hunter2-ignored"}' > local.json && echo x > a`
	cmd := exec.Command("sh", "-ec", script)
	cmd.Dir = d
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Setenv("MY_SECRET_TOKEN", "hunter2-env")
	t.Setenv("DATABASE_URL", "postgres://u:hunter2-url@h/db")
	r, err := gitx.Find(d)
	if err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	if err := r.Open(private); err != nil {
		t.Fatal(err)
	}
	s, err := Capture(r, d, "true", []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("a value leaked into the capture: %s", b)
	}
	if s.Env["MY_SECRET_TOKEN"].Hash == "" || s.Dotenv[".env"]["API_TOKEN"] == "" || s.Ignored["local.json"] == "" {
		t.Fatalf("missing entries: %s", b)
	}
	// Nor may the content end up in the private object store.
	out, _ := exec.Command("sh", "-c", `find "$0" -type f | sed 's/.*objects.//; s,/,,' | grep -E '^[0-9a-f]{40}$' | while read o; do GIT_OBJECT_DIRECTORY="$0/objects" git -C "$1" cat-file -p $o; done`, private, d).CombinedOutput()
	if strings.Contains(string(out), "hunter2") {
		t.Fatal("a secret file was copied to the object store")
	}
	if !strings.Contains(string(out), "a\n") && !strings.Contains(string(out), "\ta") {
		t.Fatalf("the check itself is broken: %s", out)
	}
}

func TestEnvDiff(t *testing.T) {
	h := hasher([]byte("k"))
	old := &State{Env: captureEnv([]string{"PATH=/a:/b", "NODE_ENV=test", "TOKEN=1", "GONE=1", "SHLVL=1"}, h)}
	now := &State{Env: captureEnv([]string{"PATH=/a:/c:/a", "NODE_ENV=production", "TOKEN=2", "NEW=1", "SHLVL=2"}, h)}
	d := Diff(old, now)
	if len(d) != 5 {
		t.Fatalf("got %+v", d)
	}
	if c := find(d, "PATH"); c.Detail != "+/c  −/b" || !c.CanUndo || *c.OldText != "/a:/b" {
		t.Errorf("PATH: %+v", c)
	}
	if c := find(d, "NODE_ENV"); c.Detail != `"test" → "production"` || !c.CanUndo {
		t.Errorf("NODE_ENV: %+v", c)
	}
	if c := find(d, "TOKEN"); c.CanUndo || c.Detail != "changed" {
		t.Errorf("TOKEN: %+v", c)
	}
	if c := find(d, "NEW"); !c.CanUndo || c.OldText != nil {
		t.Errorf("NEW: %+v", c)
	}
	if c := find(d, "GONE"); c.CanUndo {
		t.Errorf("GONE: %+v", c)
	}
}

func TestSurroundingsDiff(t *testing.T) {
	old := &State{
		Ports: []int{5432, 6379}, Tools: map[string]string{"node": "22.1.0"},
		Packages: map[string]string{"npm vite": "6.0.1", "npm gone": "1.0.0"},
		Dotenv:   map[string]map[string]string{".env": {"A": "1", "B": "1"}},
	}
	now := &State{
		Ports: []int{3000, 6379}, Tools: map[string]string{"node": "24.0.0", "npm": "11"},
		Packages: map[string]string{"npm vite": "6.1.0"},
		Dotenv:   map[string]map[string]string{".env": {"A": "2", "C": "1"}, ".env.local": {"X": "1"}},
	}
	var got []string
	for _, c := range Diff(old, now) {
		got = append(got, c.Name+": "+c.Detail)
	}
	want := []string{
		"PostgreSQL (port 5432): was running, now it is not",
		"port 3000: was free, now something is using it",
		"node: 22.1.0 → 24.0.0",
		"A: changed", "B: was removed", "C: was added",
		".env.local: is new",
		"npm gone: 1.0.0 is no longer installed",
		"npm vite: 6.0.1 → 6.1.0",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
}

func TestDotenv(t *testing.T) {
	src := []byte("# c\nA=1\nexport B = two words \n\nBAD LINE\nC=\"x=y\"\r\n")
	got := ParseDotenv(src)
	if len(got) != 3 || got["B"] != "two words" || got["C"] != `"x=y"` {
		t.Fatalf("got %v", got)
	}
	if s := string(WithoutKeys(src, func(k string) bool { return k == "B" })); s != "# c\nA=1\n\nBAD LINE\nC=\"x=y\"\r\n" {
		t.Fatalf("got %q", s)
	}
}

func TestPortParsers(t *testing.T) {
	set := map[int]bool{}
	parseProcNet("  sl  local_address rem_address   st\n   0: 0100007F:1538 00000000:0000 0A 0\n   1: 0100007F:1F90 0100007F:0001 01 0\n", set)
	if len(set) != 1 || !set[5432] {
		t.Fatalf("proc: %v", set)
	}
	set = map[int]bool{}
	parseNetstat("Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)\ntcp4       0      0  127.0.0.1.5432         *.*                    LISTEN\ntcp6       0      0  *.3000                 *.*                    LISTEN\ntcp4       0      0  10.0.0.2.51234    1.1.1.1.443    ESTABLISHED\n", set)
	if len(set) != 2 || !set[5432] || !set[3000] {
		t.Fatalf("netstat: %v", set)
	}
}

func TestPackages(t *testing.T) {
	d := t.TempDir()
	write := func(p, s string) {
		p = filepath.Join(d, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	write("node_modules/a/package.json", `{"version":"1.0.0"}`)
	write("node_modules/@s/b/package.json", `{"version":"2.0.0"}`)
	write(".venv/lib/python3.13/site-packages/flask-3.1.0.dist-info/METADATA", "")
	t.Setenv("VIRTUAL_ENV", "")
	got := capturePackages(d, d)
	if len(got) != 3 || got["npm @s/b"] != "2.0.0" || got["pip flask"] != "3.1.0" {
		t.Fatalf("got %v", got)
	}
	write("node_modules/.package-lock.json", `{"packages":{"node_modules/a":{"version":"1.2.0"},"node_modules/a/node_modules/c":{"version":"3.0.0"},"packages/x":{"version":"0"}}}`)
	got = capturePackages(d, d)
	if got["npm a"] != "1.2.0" || got["npm a/node_modules/c"] != "3.0.0" || len(got) != 3 {
		t.Fatalf("got %v", got)
	}
}
