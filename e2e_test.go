//go:build unix || windows

package main

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/hunt"
	"github.com/FrancescoPazz/wynot/internal/state"
)

const windows = runtime.GOOS == "windows"

var binary string

func TestMain(m *testing.M) { os.Exit(testMain(m)) }

func testMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "bin-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	binary = filepath.ToSlash(filepath.Join(dir, "wynot"))
	if windows {
		binary += ".exe"
		flag.Set("test.parallel", "4") // each test starts dozens of programs, which can use up the memory
		// The tests are written for sh. Git for Windows comes with one.
		git, err := exec.Command("git", "--exec-path").Output()
		if err != nil {
			panic(err)
		}
		os.Setenv("PATH", filepath.Join(strings.TrimSpace(string(git)), "../../../usr/bin")+";"+os.Getenv("PATH"))
		// All shells of Git share the /tmp of the first one. Without this shell, that
		// is the temporary directory of some test, and the others complain once it is gone.
		first := exec.Command("sh", "-c", "echo; read x")
		in, _ := first.StdinPipe()
		out, _ := first.StdoutPipe()
		if err := first.Start(); err != nil {
			panic(err)
		}
		out.Read(make([]byte, 1)) // it is running
		defer in.Close()
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "%s", out)
		return 1
	}
	return m.Run()
}

type project struct {
	*testing.T
	dir string
	env []string
}

// seeSources makes Go run the tests again when the program has changed. Otherwise it
// repeats the last result, because it only knows about files that a test looks at.
var seeSources = sync.OnceFunc(func() {
	for _, pattern := range []string{"*.go", "internal/*/*"} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			os.Stat(f)
		}
	}
})

func newProject(t *testing.T, script string) *project {
	t.Helper()
	seeSources()
	root := t.TempDir()
	p := &project{T: t, dir: filepath.Join(root, "app"), env: append(os.Environ(),
		"WYNOT_HOME="+filepath.Join(root, "data"), "TMPDIR="+filepath.Join(root, "tmp"), "TEMP="+filepath.Join(root, "tmp"), "TMP="+filepath.Join(root, "tmp"),
		"MSYS=winsymlinks:nativestrict",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=a@a")}
	os.Mkdir(p.dir, 0o755)
	os.Mkdir(filepath.Join(root, "tmp"), 0o755)
	p.sh("git init -q -b main\n" + script)
	return p
}

func (p *project) sh(script string) string {
	p.Helper()
	cmd := exec.Command("sh", "-ec", script)
	cmd.Dir, cmd.Env = p.dir, p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

// forSh makes sure that sh runs a line, also where wynot would use another shell.
func forSh(args []string) []string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "--") {
		i += 2 // all of them have a value here
	}
	if windows && i == len(args)-1 {
		return append(slices.Clone(args[:i]), "sh", "-c", args[i])
	}
	return args
}

// wynot runs the program in a subdirectory and decodes its JSON output.
func (p *project) in(sub string, args ...string) (*hunt.Result, string) {
	p.Helper()
	args = forSh(args)
	cmd := exec.Command(binary, append([]string{"--json"}, args...)...)
	cmd.Dir, cmd.Env = filepath.Join(p.dir, sub), p.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	before := p.sh("git status --porcelain; git stash list; git diff | cksum")
	cmd.Run()
	if after := p.sh("git status --porcelain; git stash list; git diff | cksum"); after != before {
		p.Fatalf("the project was modified:\n%s\n---\n%s", before, after)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p.dir), "tmp", "wynot-*")); len(left) > 0 {
		p.Fatalf("left copies behind: %v", left)
	}
	var r hunt.Result
	if out.Len() == 0 {
		return nil, errb.String()
	}
	// Nothing but the result may be on standard output.
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		p.Fatalf("%v\n%s", err, out.String())
	}
	return &r, errb.String()
}

func (p *project) wynot(args ...string) (*hunt.Result, string) { p.Helper(); return p.in(".", args...) }

func (p *project) expect(r *hunt.Result, log string, st hunt.Status, culprits ...string) {
	p.Helper()
	if r == nil {
		p.Fatalf("no result\n%s", log)
	}
	var got []string
	for _, c := range r.Culprits {
		s := c.Path
		if c.Kind == "lines" {
			s = fmt.Sprintf("%s:%d", c.Path, c.Line)
		} else if c.Name != "" {
			s = strings.TrimPrefix(c.Path+" "+c.Name, " ")
		}
		got = append(got, s)
	}
	if r.Status != st || !slices.Equal(got, culprits) {
		p.Fatalf("got %s %q, want %s %q\n%s", r.Status, got, st, culprits, log)
	}
}

// check.sh passes when no .txt file contains BUG.
const checker = `cat > check.sh <<'X'
#!/bin/sh
! grep -rn BUG --include='*.txt' .
X
chmod +x check.sh
`

func TestUncommittedLine(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`for i in 1 2 3 4 5 6; do printf 'a\nb\nc\nd\n' > $i.txt; done; git add .; git commit -qm one
		for i in 1 2 3 4 5 6; do printf 'a\nx\ny\nd\ne\n' > $i.txt; done; printf 'a\nx\nBUG\nd\ne\n' > 4.txt`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "4.txt:3")
	if r.Commit != nil || !r.Culprits[0].Pending || !r.StillEnough || r.Culprits[0].Removed[0] != "c" || r.Culprits[0].Added[0] != "BUG" {
		t.Fatalf("%+v", r)
	}
	p.sh(binary + ` undo; ./check.sh; grep -c x 4.txt; ` + binary + ` undo; if ./check.sh; then exit 1; fi
		echo more >> 4.txt; if ` + binary + ` undo; then exit 1; fi; grep -q more 4.txt`)
}

func TestFindsCommitFarBack(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo ok > a.txt; git add .; git commit -qm start
		for i in $(seq 1 12); do echo $i >> log.txt; git add .; git commit -qm "c$i"; done
		printf 'ok\nBUG\n' > a.txt; echo n > n.txt; git add .; git commit -qm "the bad one"
		for i in $(seq 13 20); do echo $i >> log.txt; git commit -qam "c$i"; done`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:2")
	if r.Commit == nil || r.Commit.Subject != "the bad one" || !r.StillEnough {
		t.Fatalf("%+v\n%s", r, log)
	}
}

// The broken lines moved since: the report must show where they are now.
func TestCulpritFollowsLaterEdits(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`printf '1\n2\n3\n' > a.txt; git add .; git commit -qm start
		printf '1\nBUG\n3\n' > a.txt; git commit -qam bad; printf 'new\nnew\n1\nBUG\n3\n' > a.txt; git commit -qam later`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:4")
	p.sh(binary + ` undo; ./check.sh; test "$(cat a.txt | tr '\n' ' ')" = "new new 1 2 3 "`)
}

func TestBrokenTwice(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; echo 1 > b.txt; git add .; git commit -qm start
		echo BUG > a.txt; git commit -qam first; echo BUG > b.txt; git commit -qam second`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1", "b.txt:1")
	if !r.StillEnough || r.Commit != nil || r.Culprits[0].Commit.Subject != "first" || r.Culprits[1].Commit.Subject != "second" {
		t.Fatalf("%+v\n%s", r, log)
	}
}

// The commit that broke it can be told, but the lines are different by now.
func TestEditedSince(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; git add .; git commit -qm start; echo BUG > a.txt; git commit -qam first; echo BUG2 > a.txt; git commit -qam second`)
	r, log := p.wynot("! grep -q BUG a.txt")
	p.expect(r, log, hunt.Found, "a.txt:1")
	if r.StillEnough || r.Commit == nil || r.Commit.Subject != "first" || !strings.Contains(log, "edited later") {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestTwoChangesTogether(t *testing.T) {
	t.Parallel()
	p := newProject(t, `printf '#!/bin/sh\n! { grep -q X a && grep -q Y b; }\n' > t; chmod +x t; touch a b c d; git add .; git commit -qm 1
		echo c > c; echo d > d; echo X > a; echo Y > b`)
	r, log := p.wynot("./t") // undoing either one is enough, so one is the minimal answer
	if r == nil || r.Status != hunt.Found || len(r.Culprits) != 1 || (r.Culprits[0].Path != "a" && r.Culprits[0].Path != "b") {
		t.Fatalf("%+v\n%s", r, log)
	}
	p = newProject(t, checker+`echo 1 > a.txt; echo 1 > b.txt; echo 1 > c.txt; git add .; git commit -qm 1; echo BUG > a.txt; echo BUG > c.txt; echo 2 > b.txt`)
	r, log = p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1", "c.txt:1")
}

func TestFileLevelCulprits(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ setup, change, cmd, path, detail string }{
		"new":     {"touch a", "echo x > bad", "test ! -e bad", "bad", "is new"},
		"deleted": {"echo x > need; touch a", "rm need", "test -e need", "need", "was deleted"},
		"renamed": {"seq 50 > need; touch a", "mv need other", "test -e need", "other", "was renamed from need"},
		"mode":    {"printf '#!/bin/sh\n' > run; chmod +x run", "chmod -x run", "./run", "run", "has different permissions"},
		"binary":  {`printf 'a\0b' > bin`, `printf 'a\0c' > bin`, "grep -q b bin", "bin", "changed"},
		"symlink": {"echo 1 > x; echo 2 > y; ln -s x l", "ln -sf y l", "grep -q 1 l", "l", "changed"},
		"outside": {"mkdir ../shared; echo 1 > ../shared/x; echo 2 > ../shared/y; ln -s ../shared/x l", "ln -sf ../shared/y l", "grep -q 1 l", "l", "changed"},
		"space":   {"touch a", "mkdir 'a b'; echo x > 'a b/ü c'", "test ! -d 'a b'", "a b/ü c", "is new"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if windows && name == "mode" {
				t.Skip("Windows has no such permission")
			}
			p := newProject(t, c.setup+"; echo z > z; git add .; git commit -qm 1; echo zz > z; "+c.change)
			r, log := p.wynot(c.cmd)
			p.expect(r, log, hunt.Found, c.path)
			if r.Culprits[0].Detail != c.detail {
				t.Fatalf("got %q, want %q", r.Culprits[0].Detail, c.detail)
			}
		})
	}
}

// A path can be a file in one version, and a directory or a link in another.
func TestPathsThatChangedKind(t *testing.T) {
	t.Parallel()
	const (
		file   = "echo old > conf; "
		dir    = "mkdir conf; echo x > conf/x; echo y > conf/y; "
		shared = "mkdir ../shared; echo shared > ../shared/x; echo keep > ../shared/keep; "
		bug    = "echo BUG > a.txt; "
	)
	for name, c := range map[string]struct{ setup, change, cmd, culprit, detail string }{
		"file to directory":           {file, "rm conf; " + dir + bug, "./check.sh", "a.txt:1", ""},
		"file to directory, to blame": {file, "rm conf; " + dir, "grep old conf", "conf", "is a directory now"},
		"directory to file":           {dir, "rm -r conf; echo new > conf; " + bug, "./check.sh", "a.txt:1", ""},
		"directory to file, to blame": {dir, "rm -r conf; echo new > conf; ", "grep x conf/x", "conf/x", "was deleted"},
		"directory to link":           {shared + dir, "rm -r conf; ln -s ../shared conf; " + bug, "./check.sh", "a.txt:1", ""},
		"directory to link, to blame": {shared + dir, "rm -r conf; ln -s ../shared conf; ", "grep -s '^x' conf/x", "conf/x", "was deleted"},
		"directory to link inside":    {dir + "mkdir other; echo other > other/x; ", "rm -r conf; ln -s other conf; " + bug, "./check.sh && grep other other/x", "a.txt:1", ""},
		"link to directory":           {shared + "ln -s ../shared conf; ", "rm conf; " + dir + bug, "./check.sh", "a.txt:1", ""},
		"link to directory, to blame": {shared + "ln -s ../shared conf; ", "rm conf; " + dir, "grep keep conf/keep", "conf", "is a directory now"},
		"ignored files stay":          {"echo local > .gitignore; " + file, "rm conf; " + dir + "mkdir conf/local; echo mine > conf/local/z; " + bug, "test -f conf || grep mine conf/local/z && ./check.sh", "a.txt:1", ""},
		"ignored link now":            {shared + dir, "git rm -rq conf; ln -s ../shared conf; echo conf > .gitignore; " + bug, "./check.sh", "a.txt:1", ""},
		"ignored file now":            {dir, "git rm -rq conf; echo mine > conf; echo conf > .gitignore; " + bug, "./check.sh", "a.txt:1", ""},
		"changed again later":         {dir, "rm -r conf; git commit -qam 2; echo new > conf; git add .; git commit -qm 3; ", "grep -qs x conf/x", "conf/x", "was deleted"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, checker+c.setup+"echo 1 > a.txt; echo 1 > b; git add .; git commit -qm 1; echo 2 > b; "+c.change)
			outside := func() string { return p.sh("mkdir -p ../shared; grep -r . ../shared || true") }
			before := outside()
			r, log := p.wynot(c.cmd)
			p.expect(r, log, hunt.Found, c.culprit)
			if got := r.Culprits[0].Detail; got != c.detail {
				t.Errorf("got %q, want %q", got, c.detail)
			}
			if after := outside(); after != before {
				t.Errorf("files outside were changed: %q, and now %q", before, after)
			}
			if c.detail != "" && strings.Contains(log, "wynot undo") {
				t.Errorf("this has to be undone by hand\n%s", log)
			}
			if name == "changed again later" && strings.Contains(log, "your project with only this undone") {
				t.Errorf("conf/x cannot be there now, because conf is a file\n%s", log)
			}
		})
	}
}

// Most disks on Windows and macOS see Conf and conf as the same name, but Git does not.
func TestLetterCase(t *testing.T) {
	t.Parallel()
	const (
		dir    = "mkdir Conf; echo x > Conf/x; echo y > Conf/y; "
		rename = "git mv Conf t; git mv t conf; "
		bug    = "echo BUG > a.txt; "
		both   = "git -c core.ignorecase=false update-index --add --cacheinfo 100644,$(echo two | git hash-object -w --stdin),Old.txt; git commit -qm 0; "
	)
	probe := t.TempDir()
	os.Mkdir(filepath.Join(probe, "a"), 0o755)
	_, err := os.Lstat(filepath.Join(probe, "A"))
	ignored := err == nil
	for name, c := range map[string]struct{ setup, change, cmd, culprit, detail, otherwise string }{
		"file to directory":           {"echo old > Conf; ", "git rm -q Conf; mkdir conf; echo x > conf/x; echo y > conf/y; " + bug, "./check.sh", "a.txt:1", "", ""},
		"file to directory, to blame": {"echo old > Conf; ", "git rm -q Conf; mkdir conf; echo x > conf/x; echo y > conf/y; ", "grep old Conf", "Conf", "is a directory now", "was deleted"},
		"directory to file":           {dir, "git rm -rq Conf; echo new > conf; " + bug, "./check.sh", "a.txt:1", "", ""},
		"directory to file, to blame": {dir, "git rm -rq Conf; echo new > conf; ", "grep x Conf/x", "Conf/x", "was deleted", "was deleted"},
		"changed again later":         {dir, "git rm -rq Conf; git commit -qm 2; echo new > conf; git add .; git commit -qm 3; ", "grep -s x Conf/x", "Conf/x", "was deleted", "was deleted"},
		"ignored files stay":          {"echo local > .gitignore; echo old > Conf; ", "git rm -q Conf; mkdir -p conf/local; echo x > conf/x; echo mine > conf/local/z; " + bug, "test -f Conf || grep mine conf/local/z && ./check.sh", "a.txt:1", "", ""},
		"file":                        {"seq 9 > Readme; ", "git mv Readme README; " + bug, "./check.sh", "a.txt:1", "", ""},
		"file, to blame":              {"seq 9 > Readme; ", "git mv Readme README; ", "ls | grep Readme", "README", "was renamed from Readme", "was renamed from Readme"},
		"file, written again":         {"seq 9 > Readme; ", "git rm -q Readme; echo BUG > README; ", "! cat Readme README 2> /dev/null | grep BUG", "README", "was renamed from Readme", "is new"},
		"two files, now one":          {"echo one > old.txt; git add .; " + both, "git -c core.ignorecase=false rm -q --cached --ignore-unmatch Old.txt; " + bug, "! grep BUG a.txt || ! test -f old.txt", "a.txt:1", "", ""},
		"directory":                   {dir, rename + bug, "cat Conf/x conf/x 2> /dev/null | grep x && ./check.sh", "a.txt:1", "", ""},
		"directory, to blame":         {"mkdir Conf; echo x > Conf/x; ", rename, "ls | grep Conf", "conf/x", "was renamed from Conf/x", "was renamed from Conf/x"},
		"directory with output":       {"echo out > .gitignore; mkdir Conf; echo x > Conf/x; ", rename, "echo 1 | tee Conf/out conf/out > /dev/null 2>&1; test -f Conf/x && ls | grep Conf", "conf/x", "was renamed from Conf/x", "was renamed from Conf/x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, checker+c.setup+"echo 1 > a.txt; echo 1 > b; git add .; git commit -qm 1; echo 2 > b; "+c.change)
			before := p.sh("ls -R; git status --short")
			r, log := p.wynot(c.cmd)
			p.expect(r, log, hunt.Found, c.culprit)
			want := c.otherwise
			if ignored {
				want = c.detail
			}
			if got := r.Culprits[0].Detail; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if ignored && want != "" && strings.Contains(log, "wynot undo") {
				t.Errorf("this has to be undone by hand\n%s", log)
			}
			if !ignored && !strings.Contains(log, "wynot undo") {
				t.Errorf("this can be undone here\n%s", log)
			}
			if after := p.sh("ls -R; git status --short"); after != before && name != "directory with output" {
				t.Errorf("before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// Without the privilege to make links, Git for Windows writes a file with the target in it.
func TestLinksThatAreFiles(t *testing.T) {
	t.Parallel()
	p := newProject(t, `git config core.symlinks false; printf x > l; id=$(git hash-object -w l); printf y > m; echo 1 > f
		git add f; git update-index --add --cacheinfo "120000,$id,l"; git commit -qm 1; printf y > l; echo 2 > f`)
	r, log := p.wynot(`test ! -L l && test "$(cat l)" = x`)
	p.expect(r, log, hunt.Found, "l:1")
	p.sh(`rm l; git update-index --remove l`)
	r, log = p.wynot(`test ! -L l && test -e l`)
	p.expect(r, log, hunt.Found, "l")
}

func TestSingleLineInsideABlock(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; git add .; git commit -qm 1; { echo 1; seq 100 119; echo BUG; seq 200 219; } > a.txt`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:22")
	if len(r.Culprits[0].Added) != 1 {
		t.Fatalf("%+v", r)
	}
}

// A new test fails because of an older bug. The test is what changed, but not
// what anyone wants to hear about.
func TestLooksBehindNewTests(t *testing.T) {
	t.Parallel()
	const run = `for f in test/*; do sh "$f" || exit 1; done`
	setup := `mkdir test; echo true > test/old; echo 1 > lib; echo 1 > other; git add .; git commit -qm 1; echo 2 > other; git commit -qam 2
		echo 2 > lib; git commit -qam 3; echo 3 > other; git commit -qam 4; `
	for name, more := range map[string]string{
		"uncommitted": `echo 'grep -q 1 lib' > test/new`,
		"committed":   `echo 'grep -q 1 lib' > test/new; git add .; git commit -qm 5; echo 4 > other; git commit -qam 6`,
		"edited":      `echo 'grep -q 1 lib' >> test/old`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, setup+more)
			r, log := p.wynot(run)
			p.expect(r, log, hunt.Found, "lib:1")
			if r.Commit == nil || r.Commit.Subject != "3" || len(r.Kept) != 1 {
				t.Fatalf("%+v\n%s", r, log)
			}
		})
	}
	// With a recorded pass that already had the bug.
	p := newProject(t, setup)
	p.wynot(run)
	p.sh(`echo 'grep -q 1 lib' > test/new`)
	r, log := p.wynot(run)
	p.expect(r, log, hunt.Found, "lib:1")
	// A test that nothing ever passed.
	p = newProject(t, setup+`echo 'grep -q 9 lib' > test/new`)
	r, log = p.wynot(run)
	p.expect(r, log, hunt.Found, "test/new")
	if !r.NeverPassed || !strings.Contains(log, "never worked") {
		t.Fatalf("%+v\n%s", r, log)
	}
	// Keeping it by hand works too, and says so when nothing is found.
	r, log = p.wynot("--keep", "test/new", run)
	p.expect(r, log, hunt.NoBaseline)
}

// Commit 3 is broken in its own way and is repaired by commit 5. The bug that
// matters now came with commit 7.
func TestIgnoresCommitsBrokenForOtherReasons(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; echo 1 > ok; git add .; git commit -qm 0
		for i in 1 2; do echo $i > n; git add .; git commit -qm $i; done
		rm ok; git commit -qam 3; echo 4 > n; git commit -qam 4; echo 1 > ok; git add .; git commit -qm 5; echo 6 > n; git commit -qam 6
		echo BUG > a.txt; git commit -qam 7; echo 8 > n; git commit -qam 8`)
	r, log := p.wynot(`test -e ok || { echo "error: ok is missing"; exit 1; }; ./check.sh`)
	p.expect(r, log, hunt.Found, "a.txt:1")
	if r.Commit == nil || r.Commit.Subject != "7" || !r.StillEnough {
		t.Fatalf("%+v\n%s", r, log)
	}
}

// Here the bug arrives in a commit that cannot be tested, because it is also
// broken in another way.
func TestBugHiddenByABrokenCommit(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; echo 1 > ok; git add .; git commit -qm 0; echo 1 > n; git add .; git commit -qm 1
		rm ok; echo BUG > a.txt; git commit -qam 2; echo 3 > n; git commit -qam 3; echo 1 > ok; git add .; git commit -qm 4; echo 5 > n; git commit -qam 5`)
	r, log := p.wynot(`test -e ok || { echo "error: ok is missing"; exit 1; }; ./check.sh`)
	p.expect(r, log, hunt.Found, "a.txt:1")
	if r.Commit == nil || r.Commit.Subject != "2" || !r.StillEnough {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo .env > .gitignore; touch f; git add .; git commit -qm 1; echo A=1 > .env`)
	const cmd = `test "$MODE" != bad && ! grep -q BAD .env && test "$NODE_ENV" = test`
	base := p.env
	p.env = append(slices.Clone(base), "NODE_ENV=test")
	if r, log := p.wynot(cmd); r == nil || r.Status != "passed" {
		t.Fatalf("%+v %s", r, log)
	}
	p.sh(`echo x > f; echo y > g`)

	p.env = append(slices.Clone(base), "NODE_ENV=test", "MODE=bad", "OTHER=1")
	r, log := p.wynot(cmd)
	p.expect(r, log, hunt.Found, "MODE")
	if r.Culprits[0].Detail != "was not set before" {
		t.Fatalf("%+v", r)
	}

	p.env = append(slices.Clone(base), "NODE_ENV=production")
	r, log = p.wynot(cmd)
	p.expect(r, log, hunt.Found, "NODE_ENV")
	if r.Culprits[0].Detail != `"test" → "production"` {
		t.Fatalf("%+v", r)
	}

	p.env = append(slices.Clone(base), "NODE_ENV=test")
	p.sh(`echo BAD=1 >> .env; echo C=1 >> .env`)
	r, log = p.wynot(cmd)
	p.expect(r, log, hunt.Found, ".env BAD")
	if strings.Contains(log, "wynot undo") {
		t.Fatal("offered to undo a change to .env, which would mean storing it")
	}
}

// Whatever happens, secrets must not end up in wynot's own files.
func TestSecretsAreNeverStored(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo .env > .gitignore; echo 1 > f; git add .; git commit -qm 1; echo A=hunter2 > .env; echo hunter2 > server.key`)
	p.env = append(p.env, "MY_TOKEN=hunter2")
	const cmd = `! grep -q BAD .env && grep -q 1 f`
	p.wynot(cmd)
	p.noSecrets("hunter2")
	p.sh(`echo BAD=hunter2 >> .env; echo B=hunter2 >> .env`)
	r, log := p.wynot(cmd)
	p.expect(r, log, hunt.Found, ".env BAD")
	p.noSecrets("hunter2")
	p.wynot("sh", "-c", "false", "--password", "hunter2")
	p.noSecrets("hunter2")
}

// noSecrets looks for a text in everything wynot has stored, also compressed
// and in the encoding that JSON uses for file contents.
func (p *project) noSecrets(secret string) {
	p.Helper()
	needles := []string{secret}
	for shift := range 3 {
		enc := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", shift) + secret))
		needles = append(needles, enc[4:len(enc)-4])
	}
	files := 0
	filepath.WalkDir(filepath.Join(filepath.Dir(p.dir), "data"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, _ := os.ReadFile(path)
		if z, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			data, _ = io.ReadAll(z)
		} else if z, err := zlib.NewReader(bytes.NewReader(data)); err == nil { // Git objects
			data, _ = io.ReadAll(z)
		}
		for _, n := range needles {
			if bytes.Contains(data, []byte(n)) {
				p.Errorf("%s contains the secret", path)
			}
		}
		return nil
	})
	if files < 5 {
		p.Fatalf("only %d files checked", files)
	}
}

func TestNotYourCode(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	for err == nil && l.Addr().(*net.TCPAddr).Port >= 32768 { // find a low port
		l.Close()
		l, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", 20000+time.Now().Nanosecond()%10000))
	}
	if err != nil {
		t.Skip(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	p := newProject(t, `echo .env > .gitignore; touch f; git add .; git commit -qm 1; echo KEY=1 > .env`)
	flag := filepath.ToSlash(filepath.Join(filepath.Dir(p.dir), "up"))
	os.WriteFile(flag, nil, 0o644)
	cmd := fmt.Sprintf(`test -e %s || { echo "cannot reach port %d"; exit 1; }`, flag, port)
	p.wynot(cmd)
	l.Close()
	os.Remove(flag)
	p.sh(`echo x > f; echo KEY=2 > .env`)
	r, log := p.wynot(cmd)
	p.expect(r, log, hunt.NotCode)
	if len(r.Suspects) < 2 || !strings.Contains(r.Suspects[0].Name, fmt.Sprintf("port %d", port)) || !strings.Contains(log, "It is not your code.") {
		t.Fatalf("%+v\n%s", r.Suspects, log)
	}
}

func TestNothingChanged(t *testing.T) {
	t.Parallel()
	p := newProject(t, `touch f; git add .; git commit -qm 1`)
	flag := filepath.ToSlash(filepath.Join(filepath.Dir(p.dir), "up"))
	os.WriteFile(flag, nil, 0o644)
	p.wynot("test -e " + flag)
	os.Remove(flag)
	r, log := p.wynot("test -e " + flag)
	p.expect(r, log, hunt.NothingChanged)
}

func TestFlaky(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo 1 > f; git add .; git commit -qm 1; echo 2 > f`)
	n := filepath.ToSlash(filepath.Join(filepath.Dir(p.dir), "n"))
	// Fails only the first time.
	r, log := p.wynot("test -e " + n + " || { touch " + n + "; false; }")
	p.expect(r, log, hunt.Flaky)
	// Fails, works without the change, then fails without it too.
	os.WriteFile(n, []byte("F"), 0o644)
	r, log = p.wynot(fmt.Sprintf(`c=$(cat %s); echo "$c"x > %s; test ${#c} -eq 3`, n, n))
	if r == nil || r.Status != hunt.Flaky {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestStaleFiles(t *testing.T) {
	t.Parallel()
	p := newProject(t, `printf 'dist\n.cache\n' > .gitignore; echo 1 > f; git add .; git commit -qm 1; echo 2 > f; mkdir .cache; echo old > .cache/x`)
	r, log := p.wynot("! grep -q old .cache/x")
	p.expect(r, log, hunt.CleanCopy)
	if !slices.Equal(r.Dirs, []string{".cache/"}) {
		t.Fatalf("%+v", r)
	}
	p.sh(`mkdir dist; echo old > dist/x`)
	r, log = p.wynot("! grep -q old dist/x")
	p.expect(r, log, hunt.StaleOutput)
}

func TestNoWorkingVersion(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo 1 > f; git add .; git commit -qm 1; echo 2 > f; git commit -qam 2; echo 3 > f`)
	r, log := p.wynot("false")
	p.expect(r, log, hunt.NoBaseline)
	if !slices.Equal(r.Tried, []string{"HEAD", "HEAD~1"}) {
		t.Fatalf("%q", r.Tried)
	}
	if _, log := p.wynot("--good", "nope", "false"); !strings.Contains(log, "nope is not a commit") {
		t.Fatal(log)
	}
}

func TestRecordedPassBeatsHistory(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; git add .; git commit -qm 1; echo wip > a.txt; echo w > w.txt`)
	p.wynot("./check.sh")
	p.sh(`printf 'wip\nBUG\n' > a.txt; echo ww > w.txt; git add .; git commit -qm 2; echo 3 > c.txt; git add .; git commit -qm 3`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:2")
	if r.Baseline != "the last time it worked" || r.Commit == nil || r.Commit.Subject != "2" {
		t.Fatalf("%+v", r)
	}
}

func TestGoodVersionOnAnotherBranch(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; echo 1 > b.txt; git add .; git commit -qm 1; git checkout -qb other; echo 2 > b.txt; git commit -qam o
		git checkout -q main; echo BUG > a.txt; git commit -qam 2`)
	r, log := p.wynot("--good", "other", "./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1")
	if r.Culprits[0].Pending || r.Commit != nil || strings.Contains(log, "Not committed") {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestLostRecordingFallsBackToHistory(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; git add .; git commit -qm 1; echo unsaved > b.txt`)
	p.wynot("./check.sh")
	p.sh(`echo BUG > a.txt; rm -rf ../data/projects/*/objects/??`)
	r, log := p.wynot("./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1")
	if r.Baseline != "HEAD" {
		t.Fatalf("%+v", r)
	}
}

func TestSubdirectoryAndCRLF(t *testing.T) {
	t.Parallel()
	p := newProject(t, `git config core.autocrlf true; mkdir -p pkg/sub; printf 'a\r\nb\r\nc\r\n' > pkg/f; printf '#!/bin/sh\n' > pkg/sub/s; git add . 2>/dev/null; git commit -qm 1
		printf 'a\r\nBUG\r\nc\r\nd\r\n' > pkg/f`)
	r, log := p.in("pkg/sub", `! grep -q BUG ../f && test "$(tr -cd '\r' < ../f | wc -c)" -ge 3`)
	p.expect(r, log, hunt.Found, "pkg/f:2")
	p.sh(binary + ` undo; test "$(cat pkg/f | od -c | grep -c '\\r')" -ge 1; test "$(tr -cd '\r' < pkg/f | wc -c)" -eq 4`)
}

// A file can have both kinds of line endings, for example after "echo x >> f"
// on Windows. The lines that stayed the same are not part of the change.
func TestMixedLineEndings(t *testing.T) {
	t.Parallel()
	for now, want := range map[string]string{
		`a\nb\nc\nBUG\r\n`:        `a\nb\nc\n`,
		`a\nBUG\r\nc\nd\n`:        `a\nb\nc\nd\n`,
		`a\r\nBUG\r\nc\nd\r\n`:    `a\r\nb\r\nc\nd\r\n`,
		`x\r\na\nBUG\nb\r\nc\r\n`: `x\r\na\nb\r\nc\r\n`,
	} {
		t.Run(now, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, `git config core.autocrlf true; printf '`+want+`' > f; git add . 2>/dev/null; git commit -qm 1; printf '`+now+`' > f`)
			r, log := p.wynot("! grep -q BUG f")
			p.expect(r, log, hunt.Found, fmt.Sprintf("f:%d", strings.Count(now[:strings.Index(now, "BUG")], `\n`)+1))
			if c := r.Culprits[0]; len(c.Added) != 1 || len(c.Removed) > 1 {
				t.Errorf("%q instead of %q", c.Added, c.Removed)
			}
			p.sh(binary + ` undo; printf '` + want + `' | cmp - f`)
		})
	}
}

func TestWithoutGit(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo 1 > a.txt; echo all: > Makefile`)
	p.sh(`mv .git ../gone`)
	run := func() string {
		cmd := exec.Command(binary, forSh([]string{"./check.sh"})...)
		cmd.Dir, cmd.Env = p.dir, p.env
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	run()
	p.sh(`printf '1\nBUG\n' > a.txt; echo 1 > b.txt`)
	if out := run(); !strings.Contains(out, "a.txt:2") || strings.Contains(out, "ommitted") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(p.dir, ".git")); err == nil {
		t.Fatal("created .git")
	}
}

func TestExitCodeAndOutputPassThrough(t *testing.T) {
	t.Parallel()
	p := newProject(t, `touch f; git add .; git commit -qm 1`)
	cmd := exec.Command(binary, "sh", "-c", "cat; echo err >&2; exit 7")
	cmd.Dir, cmd.Env, cmd.Stdin = p.dir, p.env, strings.NewReader("in")
	out, err := cmd.Output()
	if string(out) != "in" || err.(*exec.ExitError).ExitCode() != 7 {
		t.Fatalf("%q %v", out, err)
	}
}

func TestRiskyCommandsAreNotRepeated(t *testing.T) {
	t.Parallel()
	p := newProject(t, `printf '#!/bin/sh\necho x >> "$OUT"; false\n' > deploy.sh; chmod +x deploy.sh; git add .; git commit -qm 1`)
	out := filepath.ToSlash(filepath.Join(filepath.Dir(p.dir), "out"))
	p.env = append(p.env, "OUT="+out)
	_, log := p.wynot("./deploy.sh")
	if b, _ := os.ReadFile(out); string(b) != "x\n" || !strings.Contains(log, "--yes") {
		t.Fatalf("%q\n%s", b, log)
	}
}

// The copy has to build from scratch, which can take much longer than a run in
// the project. That must not be mistaken for a failure.
func TestSlowFirstRun(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo target > .gitignore; echo 1 > a.txt; echo 1 > b.txt; git add .; git commit -qm 1; echo BUG > a.txt; echo 2 > b.txt
		mkdir target; dd if=/dev/zero of=target/big bs=1048576 count=70 2>/dev/null; touch target/built`)
	r, log := p.wynot("test -e target/built || { sleep 2; mkdir -p target; touch target/built; }; ./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1")
}

// Files in directories that Git ignores now, but did not ignore in the versions to try.
func TestFilesThatWereNotIgnored(t *testing.T) {
	t.Parallel()
	const setup = checker + `mkdir -p vendor/pkg uploads src; echo old > vendor/pkg/lib; echo old > uploads/notes; seq 30 > vendor/moved; echo 1 > a.txt; git add a.txt check.sh; `
	const ignore = `printf 'vendor\nuploads\n' > .gitignore; echo new > vendor/pkg/lib; echo new > uploads/notes; dd if=/dev/zero of=uploads/big bs=1 count=1 seek=70000000 2>/dev/null; `
	for name, c := range map[string]struct {
		setup, change string
		args          []string
		want          hunt.Status
		culprits      []string
	}{
		"recorded": {"git commit -qm 1; ", ignore + "echo BUG > a.txt", []string{"./check.sh"}, hunt.Found, []string{"a.txt:1"}},
		"commit": {"git add .; git commit -qm 1; git rm -rq --cached vendor uploads; " + ignore + "git add .; git commit -qm 2; ", "echo BUG > a.txt",
			[]string{"--good", "HEAD~1", "./check.sh"}, hunt.Found, []string{"a.txt:1"}},
		"moved": {"git add .; git commit -qm 1; ", "git mv vendor/moved src/moved; echo BUG >> src/moved; git rm -rq --cached vendor uploads; " + ignore,
			[]string{"! grep -q BUG src/moved"}, hunt.Found, []string{"src/moved"}},
		"moved there before": {"seq 40 70 > src/gone; git add .; git commit -qm 1; git mv src/gone vendor/moved vendor/pkg; echo 2 > a.txt; git commit -qam 2; git rm -rq --cached vendor uploads; " + ignore + "git add .; git commit -qm 3; ",
			"echo 3 > a.txt", []string{"test -e src/gone"}, hunt.Found, []string{"vendor/pkg/gone"}}, // "was renamed from src/gone"
		"to blame": {"git commit -qm 1; ", ignore, []string{"grep old uploads/notes"}, hunt.NotCode, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, setup+c.setup)
			p.wynot(c.args...)
			p.sh(c.change)
			r, log := p.wynot(c.args...)
			if got := p.sh("cat vendor/pkg/lib uploads/notes"); got != "new\nnew\n" {
				t.Fatalf("the project was changed: %q", got)
			}
			p.expect(r, log, c.want, c.culprits...)
			r.Suspects = slices.DeleteFunc(r.Suspects, func(c state.Change) bool { return c.Kind == state.Service }) // other programs on this computer
			if name == "to blame" && (len(r.Suspects) != 2 || r.Suspects[0].Name != "uploads" || r.Suspects[1].Name != "vendor") {
				t.Fatalf("it should say that this was not put back: %+v\n%s", r.Suspects, log)
			}
		})
	}
}

func TestStopsWhenInstalledPackagesChange(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`echo node_modules > .gitignore; mkdir -p node_modules/pkg; echo 1 > node_modules/pkg/i.js; echo 1 > a.txt
		echo "echo x >> '$PWD/node_modules/pkg/i.js'" > node_modules/pkg/patch.sh
		git add .; git commit -qm 1; echo BUG > a.txt`)
	r, log := p.wynot("[ -e .git ] || echo x >> node_modules/pkg/i.js; ./check.sh")
	p.expect(r, log, hunt.Found, "a.txt:1")
	if got := p.sh("cat node_modules/pkg/i.js"); got != "1\n" {
		t.Fatalf("the project was changed: %q", got)
	}
	// "pkg" is satisfied with whatever is installed, so a run must not leave another version for the next.
	q := newProject(t, `echo node_modules > .gitignore; echo 'pkg<2' > needs; git add .; git commit -qm 1; echo pkg > needs; mkdir -p node_modules/pkg; echo 2 > node_modules/pkg/i.js`)
	r, log = q.wynot("grep -q '<2' needs && echo 1 > node_modules/pkg/i.js; grep -q 1 node_modules/pkg/i.js")
	q.expect(r, log, hunt.Found, "needs:1")
	const line = "[ -e .git ] || sh node_modules/pkg/patch.sh; ./check.sh" // the script knows the path of the project
	r, log = p.wynot(line)
	p.expect(r, log, hunt.ProjectChanged)
	if r.Runs != 1 || !slices.Equal(r.Changed, []string{"node_modules/pkg/i.js"}) || !strings.Contains(log, "node_modules/pkg/i.js") || !strings.Contains(log, "--allow-changes") {
		t.Fatalf("%+v\n%s", r, log)
	}
	r, log = p.wynot("--allow-changes", "sh", "-c", line)
	p.expect(r, log, hunt.Found, "a.txt:1")
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo 1 > f; echo 1 > g; git add .; git commit -qm 1; echo 2 > f; echo 2 > g`)
	// Undoing g makes it hang, undoing f makes it work.
	r, log := p.wynot("--timeout", "500ms", "grep -q 1 g && sleep 30; grep -q 1 f")
	if r == nil || r.Seconds > 10 {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestMaxRuns(t *testing.T) {
	t.Parallel()
	p := newProject(t, checker+`for i in $(seq 30); do echo 1 > $i.txt; done; git add .; git commit -qm 1; for i in $(seq 30); do echo 2 > $i.txt; done; echo BUG > 17.txt`)
	r, log := p.wynot("--max-runs", "4", "./check.sh")
	if r == nil || r.Status != hunt.StoppedEarly || r.Runs != 4 || len(r.Culprits) == 0 || len(r.Culprits) > 15 {
		t.Fatalf("%+v\n%s", r, log)
	}
}

func TestInterruptCleansUp(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo 1 > f; git add .; git commit -qm 1; echo 2 > f`)
	ready := filepath.ToSlash(filepath.Join(filepath.Dir(p.dir), "ready"))
	beat := ready + ".beat"
	cmd := exec.Command(binary, forSh([]string{fmt.Sprintf(`test -e %s && while sleep 0.05; do echo >> %s; done; touch %s; false`, ready, beat, ready)})...)
	cmd.Dir, cmd.Env = p.dir, p.env
	interruptible(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	beats := func() int64 {
		if fi, err := os.Stat(beat); err == nil {
			return fi.Size()
		}
		return 0
	}
	copies := func() []string {
		m, _ := filepath.Glob(filepath.Join(filepath.Dir(p.dir), "tmp", "wynot-*"))
		return m
	}
	for i := 0; len(copies()) == 0 || beats() == 0; i++ {
		if i > 200 {
			t.Fatal("never started")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := interrupt(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop")
	}
	if c := copies(); len(c) > 0 {
		t.Fatalf("left %v", c)
	}
	time.Sleep(100 * time.Millisecond)
	before := beats()
	time.Sleep(300 * time.Millisecond)
	if beats() != before {
		t.Fatal("the command is still running")
	}
}
