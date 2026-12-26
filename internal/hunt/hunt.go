// Package hunt finds the change that made a command stop working.
//
// It works in a throwaway copy of the project. First it finds a version that
// still works: the last recorded pass, or a recent commit. Then it narrows the
// difference between that version and now, by commit, by file, by block of lines
// and finally by line, running the command each time to see what matters.
package hunt

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FrancescoPazz/wynot/internal/ddmin"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/linediff"
	"github.com/FrancescoPazz/wynot/internal/sandbox"
	"github.com/FrancescoPazz/wynot/internal/state"
)

// Reporter is told about progress as it happens.
type Reporter interface {
	// Trying announces a run; the returned function reports how it went.
	Trying(what string) func(passed bool, took time.Duration)
	// Undoing announces a run in which some changes are taken back. suspects
	// and undone are indexes below total.
	Undoing(total int, suspects, undone []int, what string) func(o ddmin.Outcome, took time.Duration)
	// Busy announces something that can take a while, but is not worth a line.
	Busy(what string) (done func())
	// Say explains a change of direction.
	Say(text string)
}

// Status says how a hunt ended.
type Status string

const (
	Found          Status = "found"               // Culprits holds the answer
	StoppedEarly   Status = "stopped_early"       // out of runs; Culprits is the smallest set so far
	NotCode        Status = "not_the_code"        // undoing every change did not help
	StaleOutput    Status = "stale_build_output"  // works once Dirs are deleted
	CleanCopy      Status = "clean_copy_passes"   // works in a copy, fails in the project
	Flaky          Status = "flaky"               // same input, different outcome
	NoBaseline     Status = "no_working_version"  // nothing that works was found
	NothingChanged Status = "nothing_has_changed" // identical to when it worked
	ProjectChanged Status = "project_changed"     // stopped, because Changed is not in the copy
)

// Culprit is one change that has to be undone for the command to pass.
type Culprit struct {
	Kind    string   `json:"kind"` // "lines", "file", or a state.Kind
	Path    string   `json:"path,omitempty"`
	Line    int      `json:"line,omitempty"` // 1-based, in the current file
	Removed []string `json:"removed,omitempty"`
	Added   []string `json:"added,omitempty"`
	Name    string   `json:"name,omitempty"`
	Detail  string   `json:"detail,omitempty"`

	Commit  *gitx.Commit `json:"commit,omitempty"` // that introduced it, if known
	Pending bool         `json:"uncommitted"`      // it is not in any commit yet
}

// Result is what a hunt found out.
type Result struct {
	Status   Status         `json:"status"`
	Culprits []Culprit      `json:"culprits,omitempty"`
	Commit   *gitx.Commit   `json:"commit,omitempty"` // if it introduced all culprits
	Baseline string         `json:"baseline,omitempty"`
	Files    int            `json:"files_changed"`
	Lines    int            `json:"lines_changed"`
	Suspects []state.Change `json:"suspects,omitempty"` // changes that could not be tested
	Dirs     []string       `json:"dirs,omitempty"`
	Tried    []string       `json:"tried,omitempty"`
	Shallow  bool           `json:"shallow,omitempty"` // the clone lacks history

	// Kept lists tests that are newer than the bug they caught. They were left
	// in place to find it.
	Kept []string `json:"kept_tests,omitempty"`
	// NeverPassed is set when the culprit is a test that no earlier version of
	// the project passes either.
	NeverPassed bool `json:"never_passed,omitempty"`

	// Changed lists files that the copy only has links to, and that changed.
	Changed []string `json:"changed,omitempty"`

	Runs    int     `json:"runs"`
	Seconds float64 `json:"seconds"`

	// StillEnough is set when undoing the culprits in the project as it is now
	// makes the command pass, and not only in the commit that introduced them.
	StillEnough bool                     `json:"still_enough"`
	Undo        map[string]*sandbox.File `json:"-"` // files with the culprits undone
	Now         map[string]*sandbox.File `json:"-"` // the same files as they are
}

// Options describe what to look for.
type Options struct {
	Command  sandbox.Command
	Dir      string // relative to the project
	Now      *state.State
	Good     *state.State // last recorded pass, if any
	BadTree  string       // files at the first failure after that, if known
	Ref      string       // a revision the user says works
	Keep     []string     // paths that must stay as they are now
	MaxRuns  int
	Timeout  time.Duration                       // for one run; 0 means to go by how long the first one takes
	RunAgain func(context.Context) (passed bool) // in the real project

	AllowChanges bool // go on if files change that the copy only has links to
}

// The first run in the copy often has to build everything from scratch.
const firstTimeout = 30 * time.Minute

type hunter struct {
	Options
	repo    *gitx.Repo
	box     *sandbox.Box
	rep     Reporter
	runs    int
	started time.Time
	timeout time.Duration
	output  string // of the last failure, to rank suspects
	why     failures
	trees   map[string]map[string]*sandbox.File
	outputs map[string]string // what each version printed when it failed

	outcomes  map[string]ddmin.Outcome // of each version, compared to now
	nowOutput string
	moved     []state.Change // submodules, and what is too large to copy
	span      []version      // the last that works, up to the first that fails like now
}

var errGone = errors.New("the recorded files are no longer available")

// changedError stops the search, because running the command again could do more damage.
type changedError []string

func (e changedError) Error() string { return "the project changed: " + strings.Join(e, ", ") }

// Hunt runs the search. A non-nil error means it was interrupted or could not
// be carried out; anything learned about the failure itself is in the Result.
func Hunt(ctx context.Context, r *gitx.Repo, o Options, rep Reporter) (*Result, error) {
	h := &hunter{Options: o, timeout: o.Timeout, repo: r, rep: rep, started: time.Now(), trees: map[string]map[string]*sandbox.File{}, outputs: map[string]string{}, outcomes: map[string]ddmin.Outcome{}}
	done := rep.Busy("copying your project")
	box, err := sandbox.New(ctx, r)
	done()
	if err != nil {
		return nil, err
	}
	h.box = box
	if h.timeout == 0 {
		h.timeout = firstTimeout
	}
	defer func() {
		defer rep.Busy("deleting the copy")()
		box.Close()
	}()

	res, err := h.hunt(ctx)
	if err == nil && res.Status == Found {
		if tests := onlyTests(res.Culprits); tests != nil {
			res, err = h.behindTests(ctx, res, tests)
		}
	}
	var changed changedError
	if errors.As(err, &changed) {
		res, err = &Result{Status: ProjectChanged, Changed: changed}, nil
	}
	if err != nil {
		return nil, err
	}
	res.Runs, res.Seconds = h.runs, time.Since(h.started).Seconds()
	return res, nil
}

// onlyTests returns the files of the culprits if all of them are tests.
func onlyTests(cs []Culprit) []string {
	var paths []string
	for _, c := range cs {
		if c.Path == "" || class(c.Path) != tests {
			return nil
		}
		if !slices.Contains(paths, c.Path) {
			paths = append(paths, c.Path)
		}
	}
	return paths
}

// behindTests is reached when the command started to fail because of a new or
// changed test. Most often the test is right and has caught an older bug. So it
// is kept, and the search starts over among versions that did not have it.
func (h *hunter) behindTests(ctx context.Context, res *Result, paths []string) (*Result, error) {
	h.rep.Say("A test is what changed. Keeping it, to see whether it caught an older bug.")
	h.Keep = append(slices.Clone(h.Keep), paths...)
	for {
		h.trees, h.outputs, h.outcomes, h.span = map[string]map[string]*sandbox.File{}, map[string]string{}, map[string]ddmin.Outcome{}, nil
		older, err := h.search(ctx, h.nowOutput)
		if err != nil {
			if errors.Is(err, ddmin.ErrBudget) {
				return res, nil
			}
			return nil, err
		}
		if older.Status == Found && older.StillEnough {
			older.Kept = paths
			return older, nil
		}
		if h.Good == nil || h.Ref != "" {
			res.NeverPassed = older.Status == NoBaseline
			return res, nil
		}
		h.Good = nil // the bug is older than the last recorded pass
	}
}

// config is one version of the project to run the command in.
type config struct {
	files map[string]*sandbox.File // relative to the project as it is now
	env   []string
}

func (h *hunter) run(ctx context.Context, c config, done func(bool, time.Duration)) (bool, error) {
	o, err := h.probe(ctx, c, func(o ddmin.Outcome, took time.Duration) { done(o == ddmin.Passes, took) })
	return o == ddmin.Passes, err
}

// probe also tells apart failing in the same way from failing in another.
func (h *hunter) probe(ctx context.Context, c config, done func(ddmin.Outcome, time.Duration)) (ddmin.Outcome, error) {
	if h.runs >= h.MaxRuns {
		return ddmin.Other, ddmin.ErrBudget
	}
	h.runs++
	if err := h.box.Apply(c.files); err != nil {
		return ddmin.Other, err
	}
	if c.env == nil {
		c.env = os.Environ()
	}
	r, err := h.box.Run(ctx, h.Command, h.Dir, c.env, h.timeout)
	if !h.AllowChanges {
		if changed := h.box.Changed(); len(changed) > 0 {
			return ddmin.Other, changedError(changed)
		}
	}
	if err != nil {
		return ddmin.Other, err
	}
	if h.runs == 1 && h.Timeout == 0 {
		h.timeout = 3*r.Took + 15*time.Second
	}
	if r.TimedOut {
		done(ddmin.Other, r.Took)
		return ddmin.Other, nil
	}
	if r.Passed {
		h.why.passed(r.Output)
	} else {
		h.output = r.Output
	}
	o := h.why.judge(r.Passed, r.Output)
	done(o, r.Took)
	return o, nil
}

// runVersion runs the command in an earlier version, once.
func (h *hunter) runVersion(ctx context.Context, v version, files map[string]*sandbox.File) (ddmin.Outcome, error) {
	if o, ok := h.outcomes[v.tree]; ok {
		return o, nil
	}
	if len(files) == 0 {
		return ddmin.Same, nil // identical to the project as it is now
	}
	report := h.rep.Trying(describe(v))
	o, err := h.probe(ctx, config{files: files}, func(o ddmin.Outcome, took time.Duration) { report(o == ddmin.Passes, took) })
	if err != nil {
		return o, err
	}
	h.outcomes[v.tree] = o
	if o != ddmin.Passes {
		h.outputs[v.tree] = h.output
	}
	return o, nil
}

// version is a point in the project's history.
type version struct {
	tree   string // a tree or commit; "" is the project as it is now
	commit *gitx.Commit
	label  string
}

func (h *hunter) hunt(ctx context.Context) (*Result, error) {
	passes, err := h.run(ctx, config{}, h.rep.Trying("your project as it is now"))
	if err != nil {
		return nil, err
	}
	if passes {
		if h.RunAgain(ctx) {
			return &Result{Status: Flaky}, ctx.Err()
		}
		return &Result{Status: CleanCopy, Dirs: h.box.Left}, ctx.Err()
	}
	h.nowOutput = h.output
	return h.search(ctx, h.nowOutput)
}

// search is the hunt proper, once the failure has been reproduced.
func (h *hunter) search(ctx context.Context, nowOutput string) (*Result, error) {
	h.why.original = significant(nowOutput)
	now := version{}
	var err error
	res := &Result{}
	var good, bad version
	var env []state.Change
	if h.Good != nil {
		// Without the recorded files, history is the next best thing.
		if _, err := h.overlay(version{tree: h.Good.Tree}); errors.Is(err, errGone) {
			h.Good = nil
		}
	}
	if h.Good != nil && h.Ref == "" {
		good, bad = version{tree: h.Good.Tree, label: "the last time it worked"}, now
		all := state.Diff(h.Good, h.Now)
		var fixed []state.Change
		for _, c := range all {
			if c.CanUndo {
				env = append(env, c)
			} else {
				fixed = append(fixed, c)
			}
		}
		files, err := h.overlay(good)
		if err != nil {
			return nil, err
		}
		res.Suspects = h.rank(append(fixed, h.moved...), nowOutput)
		if len(files)+len(env) == 0 {
			return h.notTheCode(ctx, res, NothingChanged)
		}
		passes, err := h.run(ctx, h.undo(files, env), h.rep.Trying(good.label))
		if err != nil {
			return nil, err
		}
		if !passes {
			return h.notTheCode(ctx, res, NotCode)
		}
	} else {
		if good, bad, err = h.findWorking(ctx, res, now); err != nil {
			return nil, err
		}
		if good.tree == "" {
			res.Shallow = h.repo.Shallow()
			return h.notTheCode(ctx, res, NoBaseline)
		}
	}
	res.Baseline = good.label
	files, err := h.overlay(good)
	if err != nil {
		return nil, err
	}
	res.Files = len(files)
	res.Lines = h.countLines(files)
	h.output = nowOutput

	// Are the files to blame, the surroundings, or both?
	blameFiles, blameEnv := len(files) > 0, len(env) > 0
	if blameFiles && blameEnv {
		ok, err := h.run(ctx, h.undo(files, nil), h.rep.Trying("only the files put back"))
		if err != nil {
			return h.early(res, err, nil)
		}
		if ok {
			blameEnv = false
		} else if ok, err = h.run(ctx, h.undo(nil, env), h.rep.Trying("only the variables put back")); err != nil {
			return h.early(res, err, nil)
		} else if ok {
			blameFiles = false
		}
	}
	if !blameEnv {
		env = nil
	}
	if blameFiles && !blameEnv {
		if good, bad, err = h.byCommit(ctx, good, bad); err != nil {
			return h.early(res, err, nil)
		}
	}

	if out, ok := h.outputs[bad.tree]; ok {
		h.output, h.why.original = out, significant(out)
	}
	s, err := h.newNarrowing(good, bad, blameFiles, env)
	if err != nil {
		return nil, err
	}
	err = s.narrow(ctx)
	res.Culprits = s.culprits()
	for i, c := range res.Culprits {
		if i == 0 {
			res.Commit = c.Commit
		} else if c.Commit == nil || res.Commit == nil || c.Commit.SHA != res.Commit.SHA {
			res.Commit = nil
			break
		}
	}
	if err != nil {
		return h.early(res, err, s)
	}
	return h.confirm(ctx, res, s)
}

// early turns "out of runs" into a partial result.
func (h *hunter) early(res *Result, err error, s *narrowing) (*Result, error) {
	interrupted := errors.Is(err, context.Canceled) && s != nil && len(res.Culprits) > 0
	if !errors.Is(err, ddmin.ErrBudget) && !interrupted {
		return nil, err
	}
	res.Status = StoppedEarly
	return res, nil
}

// notTheCode is reached when no version of the files works. One more thing can
// be checked: whether build output left by an earlier version is in the way.
func (h *hunter) notTheCode(ctx context.Context, res *Result, st Status) (*Result, error) {
	res.Status = st
	if dropped, err := h.box.DropOutput(); err != nil || !dropped {
		return res, err
	}
	ok, err := h.run(ctx, config{}, h.rep.Trying("your project without old build output"))
	if errors.Is(err, ddmin.ErrBudget) {
		return res, nil
	}
	if ok {
		res.Status, res.Dirs = StaleOutput, h.box.Copied
	}
	return res, err
}

// findWorking looks back through history, in growing steps, for a commit where
// the command passes. bad is the oldest version seen failing after it.
func (h *hunter) findWorking(ctx context.Context, res *Result, now version) (good, bad version, err error) {
	bad = now
	var refs []string
	if h.Ref != "" {
		refs = []string{h.Ref}
	} else {
		refs = []string{"HEAD"}
		for n := 1; n <= 128; n *= 2 {
			refs = append(refs, fmt.Sprintf("HEAD~%d", n))
		}
	}
	for _, ref := range refs {
		c, ok := h.repo.Resolve(ref)
		if !ok {
			if h.Ref != "" {
				return good, bad, fmt.Errorf("%s is not a commit in this repository", ref)
			}
			break
		}
		v := version{tree: c.SHA, commit: &c, label: ref}
		if h.Ref == "" && ref != "HEAD" {
			v.label = c.SHA
		}
		files, err := h.overlay(v)
		if errors.Is(err, errGone) {
			break // a shallow clone ends here
		}
		if err != nil {
			return good, bad, err
		}
		if len(files) == 0 {
			continue // nothing uncommitted: same as now
		}
		res.Tried = append(res.Tried, ref)
		o, err := h.runVersion(ctx, v, files)
		if errors.Is(err, ddmin.ErrBudget) {
			break
		}
		if err != nil {
			return good, bad, err
		}
		if o == ddmin.Passes {
			return v, bad, nil
		}
		bad = v
	}
	return good, bad, nil
}

func describe(v version) string {
	if v.commit == nil {
		return v.label
	}
	return v.label + " " + v.commit.Subject
}

// byCommit finds the first commit that fails, given that good works and bad
// does not. Whole commits are tried first because they are meant to be
// complete, while half of a commit often does not even build.
func (h *hunter) byCommit(ctx context.Context, good, bad version) (version, version, error) {
	from := good.tree
	if good.commit == nil {
		from = h.Good.Head
	}
	head, ok := h.repo.Resolve("HEAD")
	if !ok || from == "" {
		return good, bad, nil
	}
	commits, ok := h.repo.Between(from, head.SHA)
	if !ok {
		return good, bad, nil // on another branch
	}
	chain := []version{good}
	for _, c := range commits {
		chain = append(chain, version{tree: c.SHA, commit: &c, label: c.SHA})
	}
	if !h.repo.SameTree(head.SHA, h.Now.Tree) {
		chain = append(chain, version{label: "your uncommitted changes"})
	}
	if len(chain) < 2 {
		return good, bad, nil
	}
	last := len(chain) - 1
	lo, hi := 0, last
	if i := slices.IndexFunc(chain, func(v version) bool { return bad.tree != "" && v.tree == bad.tree }); i > 0 {
		hi = i
	}
	outcome := func(i int) (ddmin.Outcome, error) {
		if i == 0 {
			return ddmin.Passes, nil
		}
		files, err := h.overlay(chain[i])
		if err != nil {
			return ddmin.Other, err
		}
		return h.runVersion(ctx, chain[i], files)
	}
	bisect := func(lo, hi int, bad func(ddmin.Outcome) bool) (int, int, error) {
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			o, err := outcome(mid)
			if err != nil {
				return lo, hi, err
			}
			if bad(o) {
				hi = mid
			} else {
				lo = mid
			}
		}
		return lo, hi, nil
	}
	var err error
	if lo, hi, err = bisect(lo, hi, func(o ddmin.Outcome) bool { return o != ddmin.Passes }); err != nil {
		return chain[lo], chain[hi], err
	}
	// Histories contain commits that were broken for a while for reasons of
	// their own. If this one fails in another way than the project does now,
	// look for the point after it where today's failure begins.
	if o, err := outcome(hi); err == nil && o == ddmin.Other && hi < last {
		l, r, err := bisect(hi, last, func(o ddmin.Outcome) bool { return o == ddmin.Same })
		if err != nil {
			return chain[lo], chain[hi], err
		}
		if o, _ := outcome(l); o == ddmin.Passes {
			lo = l
		}
		hi = r
	}
	h.span = chain[lo : hi+1]
	return chain[lo], chain[hi], nil
}

// confirm repeats the two decisive runs, so that a flaky command cannot frame
// an innocent change.
func (h *hunter) confirm(ctx context.Context, res *Result, s *narrowing) (*Result, error) {
	res.Status = Found
	h.MaxRuns += 3
	if s.bad.tree != "" {
		// The culprit was isolated in an older commit. Does it still matter?
		undone, ok := s.translate()
		if ok {
			passes, err := h.run(ctx, config{files: undone}, h.rep.Trying("your project with only this undone"))
			if err != nil {
				return nil, err
			}
			if passes {
				return h.accept(ctx, res, undone)
			}
		}
		passes, err := h.run(ctx, s.config(s.units), h.rep.Trying(s.bad.label+" with only this undone"))
		if err != nil {
			return nil, err
		}
		if !passes {
			res.Status = Flaky
		}
		return res, nil
	}
	c := s.config(s.units)
	passes, err := h.run(ctx, c, h.rep.Trying("your project with only this undone"))
	if err != nil {
		return nil, err
	}
	if !passes {
		res.Status = Flaky
		return res, nil
	}
	return h.accept(ctx, res, c.files)
}

func (h *hunter) accept(ctx context.Context, res *Result, undone map[string]*sandbox.File) (*Result, error) {
	passes, err := h.run(ctx, config{}, h.rep.Trying("your project as it is now, again"))
	if err != nil {
		return nil, err
	}
	if passes {
		res.Status = Flaky
		return res, nil
	}
	res.StillEnough = true
	for p := range undone {
		for q := range undone {
			if p != q && h.box.Clash(p, q) {
				return res, nil // one takes the place of the other: better done by hand
			}
		}
	}
	res.Undo, res.Now = undone, map[string]*sandbox.File{}
	for p := range undone {
		f, err := h.box.Read(p)
		if err != nil {
			return nil, err
		}
		res.Now[p] = f
	}
	return res, nil
}

// undo builds the version in which the given files and variables are as before.
func (h *hunter) undo(files map[string]*sandbox.File, env []state.Change) config {
	c := config{files: map[string]*sandbox.File{}, env: os.Environ()}
	for p, f := range files {
		c.files[p] = f
	}
	drop := map[string][]string{}
	for _, e := range env {
		switch e.Kind {
		case state.Env:
			c.env = state.WithVar(c.env, e.Name, e.OldText)
		case state.Dotenv:
			if e.Name == e.File {
				c.files[e.File] = nil
			} else {
				drop[e.File] = append(drop[e.File], e.Name)
			}
		}
	}
	for p, keys := range drop {
		if f, err := h.box.Read(p); err == nil && f != nil {
			data := state.WithoutKeys(f.Data, func(k string) bool { return slices.Contains(keys, k) })
			c.files[p] = &sandbox.File{Data: data, Mode: f.Mode}
		}
	}
	return c
}

// overlay returns the files of a version that differ from the project as it is
// now. Files are nil where they did not exist.
func (h *hunter) overlay(v version) (map[string]*sandbox.File, error) {
	if v.tree == "" {
		return nil, nil
	}
	if o, ok := h.trees[v.tree]; ok {
		return o, nil
	}
	changes, err := h.diff(v.tree, h.Now.Tree)
	if err != nil {
		return nil, errGone
	}
	var shas []string
	for _, c := range changes {
		if c.OldSHA != "" && !c.Submodule() {
			shas = append(shas, c.OldSHA)
		}
	}
	blobs, err := h.repo.Blobs(shas)
	if err != nil {
		return nil, err
	}
	o := map[string]*sandbox.File{}
	for _, c := range changes {
		if c.Submodule() {
			h.untested(state.Change{Kind: "submodule", Name: c.Path, Detail: "points to a different commit"})
			continue
		}
		if c.NewSHA != "" && c.Path != c.OldPath || c.OldSHA == "" {
			o[c.Path] = nil
		}
		if c.OldSHA != "" {
			data, ok := blobs[c.OldSHA]
			if !ok {
				return nil, errGone
			}
			f, err := h.asCheckedOut(c, data)
			if err != nil {
				return nil, err
			}
			o[c.OldPath] = f
		}
	}
	for p, f := range o {
		if other := h.box.Taken(p); f != nil && other != "" {
			if g, changed := o[other]; !changed || g != nil {
				delete(o, p) // both were there then, but this disk only has room for one
			}
		}
	}
	h.trees[v.tree] = o
	return o, nil
}

// diff lists what differs between two versions, except what stays as it is now.
func (h *hunter) diff(from, to string) ([]gitx.Change, error) {
	changes, err := h.repo.Diff(from, to)
	var out []gitx.Change
	for _, c := range changes {
		if h.keep(c.Path) || h.keep(c.OldPath) {
			continue
		}
		if dir := h.box.Fixed(c.OldPath); dir != "" {
			h.untested(state.Change{Kind: state.Ignored, Name: dir, Detail: "was not ignored then, and I did not put it back"})
			if h.box.Fixed(c.Path) != "" {
				continue
			}
			c.OldPath, c.OldSHA, c.OldMode = c.Path, "", "" // moved out of there, so new to the copy
		}
		out = append(out, c)
	}
	// Where README and Readme are the same file, it is not new if the other one is gone.
	gone := map[string]gitx.Change{}
	for _, c := range out {
		if c.NewSHA == "" && !c.Submodule() {
			gone[h.box.Key(c.Path)] = c
		}
	}
	renamed := map[string]bool{}
	for i, c := range out {
		if old, ok := gone[h.box.Key(c.Path)]; ok && c.OldSHA == "" && !c.Submodule() {
			out[i].OldPath, out[i].OldSHA, out[i].OldMode = old.Path, old.OldSHA, old.OldMode
			renamed[old.Path] = true
		}
	}
	return slices.DeleteFunc(out, func(c gitx.Change) bool { return c.NewSHA == "" && renamed[c.Path] }), err
}

func (h *hunter) untested(c state.Change) {
	if !slices.Contains(h.moved, c) {
		h.moved = append(h.moved, c)
	}
}

func (h *hunter) keep(p string) bool {
	return slices.ContainsFunc(h.Keep, func(k string) bool { return p == k || strings.HasPrefix(p, k+"/") })
}

// asCheckedOut turns stored content into what Git would write to disk.
func (h *hunter) asCheckedOut(c gitx.Change, data []byte) (*sandbox.File, error) {
	if c.OldMode == "120000" && !h.repo.LinksAreFiles() {
		return &sandbox.File{Data: data, Mode: fs.ModeSymlink}, nil
	}
	mode := fs.FileMode(0o644)
	if c.OldMode == "100755" {
		mode = 0o755
	}
	if bytes.HasPrefix(data, []byte("version https://git-lfs")) {
		b, err := h.repo.Filtered(c.OldSHA, c.OldPath)
		return &sandbox.File{Data: b, Mode: mode}, err
	}
	now, err := h.box.Read(c.Path)
	if err != nil {
		return nil, err
	}
	if now != nil && now.Mode&fs.ModeSymlink == 0 {
		if c.OldMode == c.NewMode {
			mode = now.Mode // the umask may have changed 644 into something else
		}
		// Git stores LF but the project has CRLF on disk: convert.
		if bytes.Contains(now.Data, []byte("\r\n")) && !bytes.Contains(data, []byte("\r\n")) && blobID(now.Data) != c.NewSHA {
			data = withEndings(data, now.Data)
		}
	}
	return &sandbox.File{Data: data, Mode: mode}, nil
}

// withEndings gives old, which has LF, the line endings of the file as it is now.
// If that has both kinds, the lines that stayed the same keep the one they have.
func withEndings(old, now []byte) []byte {
	lf, crlf := []byte("\n"), []byte("\r\n")
	n, all := bytes.Count(now, crlf), bytes.Count(now, lf)
	stored := bytes.ReplaceAll(now, crlf, lf)
	if 2*n > all {
		old, stored = bytes.ReplaceAll(old, lf, crlf), bytes.ReplaceAll(stored, lf, crlf)
	}
	if n == all {
		return old
	}
	hunks, ok := linediff.Diff(linediff.Lines(old), linediff.Lines(stored))
	if !ok {
		return old
	}
	return linediff.Undo(linediff.Lines(now), hunks, func(int) bool { return true })
}

func blobID(b []byte) string {
	d := sha1.New()
	fmt.Fprintf(d, "blob %d\x00", len(b))
	d.Write(b)
	return hex.EncodeToString(d.Sum(nil))
}

func (h *hunter) countLines(files map[string]*sandbox.File) int {
	n := 0
	for p, old := range files {
		now, err := h.box.Read(p)
		if err != nil {
			continue
		}
		var a, b []string
		if old != nil && !linediff.IsBinary(old.Data) {
			a = linediff.Lines(old.Data)
		}
		if now != nil && !linediff.IsBinary(now.Data) {
			b = linediff.Lines(now.Data)
		}
		hunks, ok := linediff.Diff(a, b)
		if !ok {
			n += len(a) + len(b)
		}
		for _, k := range hunks {
			n += max(len(k.Old), len(k.New))
		}
	}
	return n
}

// rank sorts changes that cannot be tested by how likely they are to matter.
func (h *hunter) rank(cs []state.Change, output string) []state.Change {
	weight := map[state.Kind]int{state.Service: 5, state.Tool: 4, state.Dotenv: 4, state.Env: 3, state.Package: 2, "submodule": 2, state.Ignored: 1}
	score := func(c state.Change) int {
		s := weight[c.Kind]
		name := c.Name
		if c.Kind == state.Service {
			name = strings.Trim(name[strings.LastIndexByte(name, ' ')+1:], ")")
		}
		if c.Kind == state.Package {
			_, name, _ = strings.Cut(name, " ")
		}
		if len(name) > 2 && strings.Contains(output, name) {
			s += 10
		}
		return s
	}
	slices.SortStableFunc(cs, func(a, b state.Change) int { return score(b) - score(a) })
	return cs
}

// Files fall into classes, looked at in this order.
const (
	source = iota
	tests  // a test that fails is usually right; what it tests is to blame
	prose  // documentation and data
)

func class(p string) int {
	l := strings.ToLower(p)
	switch filepath.Ext(l) {
	case ".md", ".txt", ".rst", ".adoc", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".webp", ".pdf", ".snap", ".golden", ".lock":
		return prose
	}
	for _, d := range []string{".github/", "docs/", "doc/", "examples/", "website/"} {
		if strings.HasPrefix(l, d) {
			return prose
		}
	}
	for _, d := range []string{"testdata/", "fixtures/", "__snapshots__/"} {
		if strings.Contains(l, d) {
			return prose
		}
	}
	for _, w := range strings.FieldsFunc(l, func(r rune) bool { return strings.ContainsRune("/._-", r) }) {
		switch w {
		case "test", "tests", "spec", "specs", "bench", "benchmark", "benchmarks", "e2e", "t":
			return tests
		}
	}
	return source
}

// mentioned reports whether some output names a file.
func mentioned(p, output string) bool {
	base := filepath.Base(p)
	return strings.Contains(output, p) || len(base) > 4 && strings.Contains(output, base)
}
