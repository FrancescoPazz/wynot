package state

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FrancescoPazz/wynot/internal/gittest"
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
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", ".env\nlocal.json\n", ".env", "API_TOKEN=\"hunter2-dotenv\"\n",
		"local.json", "{\"p\":\"hunter2-ignored\"}\n", "a", "x\n")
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
	// Nor may the content end up in the private object store. Git compresses what it keeps there.
	seen := false
	err = filepath.WalkDir(private, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if z, err := zlib.NewReader(bytes.NewReader(b)); err == nil {
			plain, err := io.ReadAll(z)
			if err != nil {
				return err
			}
			b = append(b, plain...)
		}
		if bytes.Contains(b, []byte("hunter2")) {
			t.Errorf("a secret file was copied to %s", p)
		}
		seen = seen || bytes.HasSuffix(b, []byte("blob 2\x00x\n"))
		return nil
	})
	if err != nil || !seen {
		t.Fatalf("the check itself is broken: it did not find the content of \"a\" (%v)", err)
	}
}

func TestEnvDiff(t *testing.T) {
	h, sep := hasher([]byte("k")), string(os.PathListSeparator)
	old := &State{Env: captureEnv([]string{"PATH=/a" + sep + "/b", "NODE_ENV=test", "TOKEN=1", "GONE=1", "SHLVL=1"}, h)}
	now := &State{Env: captureEnv([]string{"PATH=/a" + sep + "/c" + sep + "/a", "NODE_ENV=production", "TOKEN=2", "NEW=1", "SHLVL=2"}, h)}
	d := Diff(old, now)
	if len(d) != 5 {
		t.Fatalf("got %+v", d)
	}
	if c := find(d, "PATH"); c.Detail != "+/c  −/b" || !c.CanUndo || *c.OldText != "/a"+sep+"/b" {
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

// Windows does not tell Path from PATH, and neither do the programs that set them.
func TestNamesOfVariables(t *testing.T) {
	h := hasher([]byte("k"))
	a := &State{Env: captureEnv([]string{"Path=/a", "Node_Env=test", "=C:=C:\\x"}, h)}
	b := &State{Env: captureEnv([]string{"PATH=/a", "NODE_ENV=test"}, h)}
	want := 4
	if runtime.GOOS == "windows" {
		want = 0
	}
	if d := Diff(a, b); len(d) != want {
		t.Errorf("got %+v, want %d changes", d, want)
	}
	env := []string{"Path=/a", "PATHEXT=.X"}
	if got := WithVar(env, "PATH", nil); len(got) != 1+want/4 {
		t.Errorf("got %q", got)
	}
	old := "/b"
	if got := WithVar(env, "PATHEXT", &old); !slices.Equal(got, []string{"Path=/a", "PATHEXT=/b"}) {
		t.Errorf("got %q", got)
	}
}

func TestPorts(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "[::1]"} {
		var l net.Listener
		port := 0
		for i := 0; l == nil && i < 50; i++ {
			port = 20000 + rand.IntN(10000)
			l, _ = net.Listen("tcp", fmt.Sprintf("%s:%d", addr, port))
		}
		if l == nil {
			t.Logf("%s cannot be used here", addr)
			continue
		}
		if !slices.Contains(listeningPorts(), port) {
			t.Errorf("%s: port %d is missing", addr, port)
		}
		l.Close()
		if slices.Contains(listeningPorts(), port) {
			t.Errorf("%s: port %d is still there", addr, port)
		}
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
	os.Rename(filepath.Join(d, ".venv"), filepath.Join(d, "old"))
	write("venv/Lib/site-packages/flask-3.1.1.dist-info/METADATA", "") // the way it looks on Windows
	got = capturePackages(d, d)
	if got["pip flask"] != "3.1.1" || got["npm a"] != "1.2.0" || got["npm a/node_modules/c"] != "3.0.0" || len(got) != 3 {
		t.Fatalf("got %v", got)
	}
}
