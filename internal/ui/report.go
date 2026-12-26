package ui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/hunt"
	"github.com/FrancescoPazz/wynot/internal/state"
)

// Report prints the result of a hunt. command is shown as typed.
func (p *Printer) Report(r *hunt.Result, command string, canUndo bool) {
	p.Gap()
	cmd := p.Bold(command)
	switch r.Status {
	case hunt.Found, hunt.StoppedEarly:
		p.found(r, cmd, canUndo)
	case hunt.NotCode:
		p.Line("%s", p.Bold("It is not your code."))
		p.Line("%s still fails with your files put back as they were when it last worked.", cmd)
		p.suspects(r.Suspects, "What else changed since then:")
	case hunt.NothingChanged:
		p.Line("%s", p.Bold("Nothing changed."))
		p.Line("Your files are exactly as they were when %s last worked.", cmd)
		if !p.suspects(r.Suspects, "But around your project:") {
			p.Line("That leaves the network, the date, or a command that fails at random.")
		}
	case hunt.StaleOutput:
		p.Line("%s", p.Bold("Old build output is in the way."))
		p.Line("%s works once %s deleted:", cmd, map[bool]string{true: "this is", false: "these are"}[len(r.Dirs) == 1])
		for _, d := range r.Dirs {
			p.Line("  %s", p.Cyan(d))
		}
	case hunt.CleanCopy:
		p.Line("%s", p.Bold("Your code works."))
		p.Line("%s passes in a clean copy of your project and fails only in the original.", cmd)
		if len(r.Dirs) > 0 {
			p.Line("The copy leaves out caches. Deleting them is a good first try:")
			for _, d := range r.Dirs[:min(len(r.Dirs), 8)] {
				p.Line("  %s", p.Cyan(d))
			}
		} else {
			p.Line("The copy has no .git directory and lives at another path. One of those matters here.")
		}
	case hunt.Flaky:
		p.Line("%s", p.Bold("This one is flaky."))
		p.Line("%s passed and failed on exactly the same files, so no change is to blame.", cmd)
	case hunt.ProjectChanged:
		p.Line("%s", p.Bold("I stopped, because files of your project changed."))
		p.Line("These are different after running %s:", cmd)
		for _, f := range r.Changed[:min(len(r.Changed), 8)] {
			p.Line("  %s", p.Cyan(f))
		}
		if n := len(r.Changed) - 8; n > 0 {
			p.Line("  %s", p.Dim("and "+Plural(n, "other file")))
		}
		p.Line("Either they are too large to copy, and the throwaway copy has links to the real ones,")
		p.Line("or the command has the full path of your project in it. I cannot put them back. If they")
		p.Line("are packages, install them again, and leave the step that changes them out of the command.")
		p.Line("If another program changed them, or you do not mind, add %s.", p.Cyan("--allow-changes"))
	case hunt.NoBaseline:
		p.Line("%s", p.Bold("I could not find a version that works."))
		if len(r.Tried) > 0 {
			p.Line("%s fails at %s too.", cmd, strings.Join(r.Tried, ", "))
		} else {
			p.Line("There is no earlier version of this project to compare with.")
		}
		if r.Shallow {
			p.Line("This is a shallow clone. Fetch more history with %s", p.Cyan("git fetch --unshallow"))
		}
		p.Line("If you know one that works, name it: %s", p.Cyan("wynot --good <commit> "+command))
	}
	p.Gap()
	p.Line("%s", p.Dim(fmt.Sprintf("%s in %s, in a copy of your project.", Plural(r.Runs, "run"), seconds(time.Duration(r.Seconds*float64(time.Second))))))
}

func (p *Printer) found(r *hunt.Result, cmd string, canUndo bool) {
	if r.Status == hunt.StoppedEarly {
		if len(r.Culprits) == 0 {
			p.Line("%s", p.Bold("I ran out of attempts before finding it."))
			p.Line("Allow more with %s", p.Cyan("--max-runs"))
			return
		}
		p.Line("%s Allow more attempts with %s to narrow it further.", p.Bold("It is somewhere in here."), p.Cyan("--max-runs"))
	} else if len(r.Culprits) == 1 {
		p.Line("%s", p.Bold("This is what broke it:"))
	} else {
		p.Line("%s", p.Bold("These broke it together:"))
	}
	const most = 6
	if r.Status == hunt.StoppedEarly && len(r.Culprits) > most {
		p.Gap()
		p.byFile(r.Culprits)
		return
	}
	for _, c := range r.Culprits[:min(len(r.Culprits), most)] {
		p.Gap()
		p.culprit(c)
		if r.Commit == nil && c.Commit != nil { // each its own
			p.Line("%s", p.commit(c.Commit))
		}
	}
	if n := len(r.Culprits) - most; n > 0 {
		p.Gap()
		p.Line("%s", p.Dim("and "+Plural(n, "other change")))
	}
	if r.Commit != nil || r.Status == hunt.Found {
		p.Gap()
	}
	switch {
	case r.Commit != nil:
		p.Line("%s", p.commit(r.Commit))
	case pending(r.Culprits):
		p.Line("%s", p.Yellow("Not committed yet"))
	}
	if r.Status == hunt.StoppedEarly {
		return
	}
	if r.StillEnough {
		what := "this"
		if len(r.Culprits) > 1 {
			what = "these"
		}
		line := fmt.Sprintf("Without %s, %s works again.", what, cmd)
		if canUndo {
			line += " To take it back: " + p.Cyan("wynot undo")
		}
		p.Line("%s", line)
	} else {
		p.Line("Undoing it fixes that commit, but not your project as it is now:")
		p.Line("the same lines were edited later, or something else broke it as well.")
	}
	switch {
	case len(r.Kept) > 0:
		p.Line("%s", p.Dim("Found by "+strings.Join(r.Kept, ", ")+", which is newer than the bug."))
	case r.NeverPassed:
		p.Line("%s", p.Dim("No earlier version passes this test either, so it may describe something that never worked."))
	}
}

func (p *Printer) commit(c *gitx.Commit) string {
	return fmt.Sprintf("%s  %s  %s", p.Yellow(c.SHA), c.Subject, p.Dim(c.Author+", "+Ago(time.Unix(c.Time, 0), time.Now())))
}

// pending reports whether none of the culprits has been committed.
func pending(cs []hunt.Culprit) bool {
	for _, c := range cs {
		if !c.Pending {
			return false
		}
	}
	return len(cs) > 0
}

// byFile sums up a long list of suspects.
func (p *Printer) byFile(cs []hunt.Culprit) {
	var paths []string
	edits := map[string]int{}
	for _, c := range cs {
		name := c.Path
		if name == "" {
			name = c.Name
		}
		if _, ok := edits[name]; !ok {
			paths = append(paths, name)
		}
		if c.Kind == "lines" {
			edits[name]++
		} else {
			edits[name] += 0
		}
	}
	for i, path := range paths {
		if i == 10 {
			p.Line("  %s", p.Dim("and "+Plural(len(paths)-i, "other file")))
			break
		}
		detail := ""
		if n := edits[path]; n > 0 {
			detail = p.Dim(Plural(n, "edit"))
		}
		p.Line("  %s  %s", p.Bold(p.Cyan(path)), detail)
	}
}

const maxShown = 8

func (p *Printer) culprit(c hunt.Culprit) {
	bar := p.Dim("│")
	switch c.Kind {
	case "lines":
		p.Line("%s", p.Bold(p.Cyan(fmt.Sprintf("%s:%d", c.Path, c.Line))))
		show := func(ls []string, sign string, paint func(string) string) {
			for i, l := range ls {
				if i == maxShown && len(ls) > maxShown+1 {
					p.Line("%s %s", bar, p.Dim(fmt.Sprintf("  … %d more", len(ls)-i)))
					break
				}
				l = truncate(strings.ReplaceAll(l, "\t", "    "), max(p.Width-8, 30))
				p.Line("%s %s", bar, paint(sign+" "+l))
			}
		}
		removed, added := dedent(c.Removed, c.Added)
		show(removed, "-", p.Red)
		show(added, "+", p.Green)
	case "file":
		p.Line("%s %s", p.Bold(p.Cyan(c.Path)), c.Detail)
	default:
		where := ""
		if c.Path != "" && c.Path != c.Name {
			where = p.Dim(" in ") + c.Path
		}
		p.Line("%s%s %s", p.Bold(p.Cyan(c.Name)), where, c.Detail)
	}
}

// dedent removes the indentation all lines share.
func dedent(a, b []string) (x, y []string) {
	all := append(append([]string(nil), a...), b...)
	cut := -1
	for i, l := range all {
		all[i] = strings.ReplaceAll(l, "\t", "    ")
		if t := strings.TrimLeft(all[i], " "); t != "" {
			if n := len(all[i]) - len(t); cut < 0 || n < cut {
				cut = n
			}
		}
	}
	for i, l := range all {
		all[i] = l[min(max(cut, 0), len(l)-len(strings.TrimLeft(l, " "))):]
	}
	return all[:len(a)], all[len(a):]
}

func (p *Printer) suspects(cs []state.Change, title string) bool {
	if len(cs) == 0 {
		return false
	}
	p.Gap()
	p.Line("%s", title)
	p.changes(cs, 10)
	return true
}

// changes prints one line per change, in columns.
func (p *Printer) changes(cs []state.Change, most int) {
	kind := 0
	for _, c := range cs[:min(len(cs), most)] {
		kind = max(kind, utf8.RuneCountInString(string(c.Kind)))
	}
	for i, c := range cs {
		if i == most {
			p.Line("  %s", p.Dim("and "+Plural(len(cs)-most, "other change")))
			break
		}
		name := c.Name
		if c.Kind == state.Package {
			_, name, _ = strings.Cut(name, " ")
		}
		pad := strings.Repeat(" ", kind-utf8.RuneCountInString(string(c.Kind)))
		p.Line("  %s%s  %s %s", p.Dim(string(c.Kind)), pad, p.Bold(name), c.Detail)
	}
}

// Changes prints what is different since a command last worked.
func (p *Printer) Changes(cs []state.Change) { p.changes(cs, 14) }
