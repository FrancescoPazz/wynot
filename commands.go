//go:build unix || windows

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/hunt"
	"github.com/FrancescoPazz/wynot/internal/sandbox"
	"github.com/FrancescoPazz/wynot/internal/shell"
	"github.com/FrancescoPazz/wynot/internal/state"
	"github.com/FrancescoPazz/wynot/internal/store"
	"github.com/FrancescoPazz/wynot/internal/ui"
)

// job is a command in a place.
type job struct {
	repo  *gitx.Repo
	dir   string // relative to the project
	line  string // for display, secrets hidden
	entry store.Entry
	cmd   sandbox.Command
}

func (j *job) wd() string { return filepath.Join(j.repo.Root, j.dir) }

// id is the same for `wynot npm test` and for `npm test` seen by the hook.
func (j *job) id() string {
	key := strings.TrimSpace(j.line)
	if w, ok := shell.Words(j.line); ok {
		key = strings.Join(w, "\x00")
	}
	sum := sha256.Sum256([]byte(j.dir + "\x00\x00" + key))
	return hex.EncodeToString(sum[:10])
}

func newJob(c sandbox.Command, line string) (*job, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if wd, err = fsx.Real(wd); err != nil {
		return nil, err
	}
	r, err := gitx.Find(wd)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.Rel(r.Root, wd)
	if err != nil {
		return nil, err
	}
	masked, hidden := shell.Mask(line)
	j := &job{repo: r, dir: dir, line: masked, cmd: c}
	j.entry = store.Entry{Command: masked, Dir: dir, Masked: hidden, Shell: c.Shell}
	return j, nil
}

// runCommand is "wynot <command>".
func runCommand(ctx context.Context, o options, args []string) (int, error) {
	c := sandbox.Command{Args: args}
	line := shell.Join(args)
	if _, simple := shell.Words(args[0]); len(args) == 1 && (!simple || strings.ContainsAny(args[0], " \t")) {
		// wynot 'make && ./run' is a line for the shell, not a program name.
		c, line = sandbox.Command{Line: args[0], Shell: userShell()}, args[0]
	}
	j, err := newJob(c, line)
	if err != nil {
		return 1, err
	}
	proj, done, err := store.OpenProject(j.repo)
	if err != nil {
		return 1, err
	}
	defer done()
	now, err := state.Capture(j.repo, j.wd(), j.line, proj.Key)
	if err != nil {
		return 1, err
	}

	start := time.Now()
	code, interrupted := runAttached(j, o.json)
	took := time.Since(start)
	if interrupted {
		return code, nil
	}
	p := ui.NewPrinter(os.Stderr)
	entry := proj.Entries[j.id()]
	if code == 0 {
		if err := proj.Record(j.id(), j.entry, true, now); err != nil {
			return 0, err
		}
		if p.Live {
			p.Line("%s %s", p.Green(ui.Check), p.Dim("It works. If it ever stops, run this again to see why."))
		}
		if o.json {
			printJSON(j.line, &hunt.Result{Status: "passed", Runs: 1, Seconds: took.Seconds()})
		}
		return 0, proj.Clean(j.repo)
	}
	if err := proj.Record(j.id(), j.entry, false, now); err != nil {
		return code, err
	}
	if !o.yes && shell.Risky(j.line) {
		p.Gap()
		p.Line("%s failed. Finding out why means running it many times, and it looks like", p.Bold(j.line))
		p.Line("it could affect more than your project. If that is fine, add %s.", p.Cyan("--yes"))
		return code, nil
	}
	p.Gap()
	p.Line("%s failed. Looking for the change that broke it.", p.Bold(j.line))
	p.Gap()
	return code, search(ctx, o, j, proj, entry, now, p)
}

// runAttached runs the command for real, exactly as if wynot was not there.
func runAttached(j *job, quiet bool) (code int, interrupted bool) {
	cmd := j.cmd.Exec(context.Background(), j.wd(), nil, nil)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if quiet { // standard output is for the result only
		cmd.Stdout = os.Stderr
	}
	// Ctrl-C reaches the command directly; wynot just waits for it to end.
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, len(sig) > 0 // stopping a server is not a success worth remembering
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), ws.Signal() == syscall.SIGINT || ws.Signal() == syscall.SIGTERM
		}
		return ee.ExitCode(), len(sig) > 0 || ee.ExitCode() == 130
	default:
		fmt.Fprintln(os.Stderr, err)
		return 127, false
	}
}

func search(ctx context.Context, o options, j *job, proj *store.Project, e *store.Entry, now *state.State, p *ui.Printer) error {
	opt := hunt.Options{
		Command: j.cmd, Dir: j.dir, Now: now, Ref: o.good, MaxRuns: o.maxRuns, Timeout: o.timeout, AllowChanges: o.allow,
	}
	for _, k := range o.keep {
		abs := k
		if !filepath.IsAbs(k) {
			abs = filepath.Join(j.wd(), k)
		}
		rel, err := filepath.Rel(j.repo.Root, abs)
		if err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("--keep %s: not inside the project", k)
		}
		if _, err := os.Lstat(abs); err != nil {
			return fmt.Errorf("--keep %s: no such file", k)
		}
		opt.Keep = append(opt.Keep, filepath.ToSlash(rel))
	}
	if e != nil && e.Good != "" {
		if good, err := proj.State(e.Good); err == nil {
			opt.Good = good
		}
	}
	opt.RunAgain = func(ctx context.Context) bool {
		limit := opt.Timeout
		if limit == 0 {
			limit = 10 * time.Minute
		}
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return j.cmd.Exec(ctx, j.wd(), nil, nil).Run() == nil
	}

	prog := &ui.Progress{Printer: p}
	res, err := hunt.Hunt(ctx, j.repo, opt, prog)
	prog.Flush()
	if err != nil {
		if ctx.Err() != nil {
			p.Line("Stopped. The search ran in a copy of your project.")
			return ctx.Err()
		}
		return err
	}
	u := undoOf(j.repo.Root, res)
	if err := proj.SaveUndo(u); err != nil {
		return err
	}
	p.Report(res, j.line, u != nil)
	if o.json {
		return printJSON(j.line, res)
	}
	return nil
}

func printJSON(command string, res *hunt.Result) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Command string `json:"command"`
		*hunt.Result
	}{command, res})
}

// explain is "wynot" on its own.
func explain(ctx context.Context, o options) (int, error) {
	r, err := here()
	if err != nil {
		if errors.Is(err, gitx.ErrNoProject) {
			fmt.Print(usage)
			return 0, nil
		}
		return 1, err
	}
	p := ui.NewPrinter(os.Stderr)
	proj, done, err := store.OpenProject(r)
	if err != nil {
		return 1, err
	}
	defer done()
	_, e := proj.LastFailure()
	if e == nil {
		p.Line("I have not seen anything fail here.")
		p.Line("Put %s in front of a command that stopped working: %s", p.Cyan("wynot"), p.Cyan("wynot npm test"))
		p.Line("To skip that step from now on, add the shell hook: %s", p.Cyan("wynot init "+commonShell))
		return 0, nil
	}
	c := sandbox.Command{Line: e.Command, Shell: e.Shell}
	if e.Shell == "" || e.Shell == "/bin/sh" {
		c.Shell = userShell()
	} else if path, err := findShell(e.Shell); err == nil {
		c.Shell = path
	}
	if w, ok := shell.Words(e.Command); ok && len(w) > 0 && wordsAgree(e.Shell) {
		if _, err := exec.LookPath(w[0]); err == nil {
			c = sandbox.Command{Args: w} // no aliases or functions involved
		}
	}
	j := &job{repo: r, dir: e.Dir, line: e.Command, cmd: c, entry: *e}
	now, err := state.Capture(r, j.wd(), j.line, proj.Key)
	if err != nil {
		return 1, err
	}

	t := time.Now()
	when := "failed " + ui.Ago(e.LastAt, t)
	if e.Good != "" {
		when += ", last worked " + ui.Ago(e.GoodAt, t)
	} else {
		when += ", never seen working"
	}
	p.Line("%s  %s", p.Bold(j.line), p.Dim(when))
	if good, err := proj.State(e.Good); err == nil {
		p.Gap()
		cs := state.Diff(good, now)
		if files, err := r.Diff(good.Tree, now.Tree); err == nil && len(files) > 0 {
			c := state.Change{Kind: "code", Name: ui.Plural(len(files), "file"), Detail: "changed"}
			if len(files) == 1 {
				c.Name = files[0].Path
			}
			cs = append(cs, c)
		}
		if len(cs) == 0 {
			p.Line("Nothing I can see has changed since then.")
		} else {
			p.Changes(cs)
		}
	}
	p.Gap()
	if e.Masked {
		p.Line("The command contained a secret, which is never stored. To find what broke it,")
		p.Line("type it again with %s in front.", p.Cyan("wynot"))
		return 0, nil
	}
	if !o.yes {
		if !ui.IsTerminal(os.Stdin) || !p.Live {
			p.Line("To find the exact change: %s", p.Cyan("wynot --yes"))
			return 0, nil
		}
		warn := ""
		if shell.Risky(j.line) {
			warn = p.Yellow(" It looks like it could affect more than your project.")
		}
		fmt.Fprintf(p.W, "  Find the exact change? This runs %s repeatedly, in a copy.%s [y/N] ", p.Bold(j.line), warn)
		if !yes(ctx) {
			return 0, nil
		}
		p.Gap()
	}
	return 0, search(ctx, o, j, proj, e, now, p)
}

func yes(ctx context.Context) bool {
	answer := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		answer <- l
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr)
		return false
	case l := <-answer:
		l = strings.ToLower(strings.TrimSpace(l))
		return l == "y" || l == "yes"
	}
}

// hook is called by the shell after every command, so it has to be quick. The
// actual work happens in a separate process.
func hook(args []string) error {
	code, sh, line, err := seen(args)
	if err != nil {
		return err
	}
	if !shell.Worth(line) || interrupted(code, sh) || isPowerShell(sh) && strings.ContainsAny(line[:1], `"'`) { // just a text
		return nil
	}
	j, err := newJob(sandbox.Command{Line: line, Shell: sh}, line)
	if err != nil {
		return nil // not in a project
	}
	if code != 0 {
		e := store.Peek(j.repo.Root).Entries[j.id()]
		if e == nil {
			return nil // never worked: nothing to compare with
		}
		if e.Failing {
			return nil // already said so
		}
		if os.Getenv("WYNOT_QUIET") == "" {
			p := ui.NewPrinter(os.Stderr)
			fmt.Fprintf(p.W, "%s\n", p.Dim(ui.Hint+" this worked "+ui.Ago(e.GoodAt, time.Now())+". To find what broke it: ")+p.Cyan("wynot"))
		}
	}
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	cmd := exec.Command(self, append([]string{"record"}, args...)...)
	detach(cmd)
	return cmd.Start()
}

// seen reads what a hook reports: exit code, shell and command.
func seen(args []string) (code int, sh, line string, err error) {
	if len(args) != 3 {
		return 0, "", "", errors.New("usage: wynot hook <exit code> <shell> <command>")
	}
	if code, err = strconv.Atoi(args[0]); err != nil {
		return 0, "", "", err
	}
	sh, line = args[1], args[2]
	if isPowerShell(sh) { // see hook.ps1
		b, err := base64.StdEncoding.DecodeString(line)
		return code, sh, string(b), err
	}
	return code, sh, line, nil
}

func isPowerShell(sh string) bool { return sh == "powershell" || sh == "pwsh" }

// interrupted reports whether a command was stopped with Ctrl-C or Ctrl-Z,
// which says nothing about it.
func interrupted(code int, sh string) bool {
	if runtime.GOOS == "windows" && isPowerShell(sh) {
		return code == -1073741510 // 0xC000013A, and any other code is up to the program
	}
	return code == 126 || code > 128
}

// wordsAgree reports whether shell.Words reads a line the way sh does.
func wordsAgree(sh string) bool {
	return runtime.GOOS != "windows" || sh == "" || isPowerShell(sh)
}

// record stores what the hook saw.
func record(args []string) error {
	code, sh, line, err := seen(args)
	if err != nil {
		return err
	}
	j, err := newJob(sandbox.Command{Line: line, Shell: sh}, line)
	if err != nil {
		return err
	}
	proj, done, err := store.OpenProject(j.repo)
	if err != nil {
		return err
	}
	defer done()
	s, err := state.Capture(j.repo, j.wd(), j.line, proj.Key)
	if err != nil {
		return err
	}
	if err := proj.Record(j.id(), j.entry, code == 0, s); err != nil {
		return err
	}
	return proj.Clean(j.repo)
}

func hashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func undoOf(root string, res *hunt.Result) *store.Undo {
	if !res.StillEnough || len(res.Undo) == 0 {
		return nil
	}
	u := &store.Undo{Root: root}
	for p, to := range res.Undo {
		for q := range res.Undo {
			if strings.HasPrefix(q, p+"/") {
				return nil // a file and a directory: better done by hand
			}
		}
		if gitx.LooksSecret(p) {
			return nil // it would have to be stored
		}
		f := store.UndoFile{Path: p, Gone: to == nil}
		if now := res.Now[p]; now != nil {
			h := hashOf(now.Data)
			f.From, f.Mode = &h, uint32(now.Mode)
		}
		if to != nil {
			f.To, f.Mode = to.Data, uint32(to.Mode)
		}
		u.Files = append(u.Files, f)
	}
	return u
}

// undo swaps the files of the last culprit with their fixed version. The
// previous content is kept, so running it twice changes nothing.
func undo() error {
	r, err := here()
	if err != nil {
		return err
	}
	proj, done, err := store.OpenProject(r)
	if err != nil {
		return err
	}
	defer done()
	u, err := proj.LoadUndo()
	if err != nil {
		return err
	}
	if u == nil {
		return errors.New("nothing to undo: no change has been found here yet")
	}
	back := &store.Undo{Root: u.Root}
	for _, f := range u.Files { // check everything before touching anything
		full := filepath.Join(r.Root, f.Path)
		if fs.FileMode(f.Mode)&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link; please change it by hand", f.Path)
		}
		data, err := os.ReadFile(full)
		switch {
		case os.IsNotExist(err) && f.From == nil:
		case err != nil:
			return err
		case f.From == nil || hashOf(data) != *f.From:
			return fmt.Errorf("%s has changed since then, so it was left alone", f.Path)
		}
		b := store.UndoFile{Path: f.Path, To: data, Gone: f.From == nil, Mode: f.Mode}
		if !f.Gone {
			h := hashOf(f.To)
			b.From = &h
		}
		back.Files = append(back.Files, b)
	}
	if err := proj.SaveUndo(back); err != nil { // first, so that nothing can be lost
		return err
	}
	p := ui.NewPrinter(os.Stderr)
	for _, f := range u.Files {
		full := filepath.Join(r.Root, f.Path)
		if f.Gone {
			err = os.Remove(full)
		} else {
			if err = os.MkdirAll(filepath.Dir(full), 0o755); err == nil {
				err = os.WriteFile(full, f.To, fs.FileMode(f.Mode).Perm())
			}
		}
		if err != nil {
			return err
		}
		what := "changed"
		if f.Gone {
			what = "deleted"
		} else if f.From == nil {
			what = "restored"
		}
		p.Line("%s %s %s", p.Green(ui.Check), what, p.Bold(f.Path))
	}
	p.Line("%s", p.Dim("Run wynot undo again to put it back."))
	return nil
}
