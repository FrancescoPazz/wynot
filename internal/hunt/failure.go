//go:build unix

package hunt

import (
	"regexp"
	"strings"

	"github.com/FrancescoPazz/wynot/internal/ddmin"
)

// failures tells whether two failing runs failed for the same reason, going by
// what they printed. Lines that also show up when the command passes do not
// count, nor do numbers, which are mostly timings and line numbers.
type failures struct {
	normal   map[string]bool // lines seen in runs that passed
	original map[string]bool // lines of the failure being explained
}

var (
	ansi    = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	numbers = regexp.MustCompile(`0x[0-9a-fA-F]+|\d+`)
	telling = regexp.MustCompile(`(?i)error|fail|panic|exception|assert|not ok|undefined|cannot|can't|expected|traceback|unresolved|missing|unknown|not found|no such|✗|✕|✖|×|●`)
)

func significant(output string) map[string]bool {
	all, some := map[string]bool{}, map[string]bool{}
	for line := range strings.Lines(output) {
		l := strings.TrimSpace(ansi.ReplaceAllString(line, ""))
		if l == "" {
			continue
		}
		l = numbers.ReplaceAllString(l, "#")
		all[l] = true
		if telling.MatchString(l) {
			some[l] = true
		}
	}
	if len(some) > 0 {
		return some
	}
	return all
}

func (f *failures) passed(output string) {
	if f.normal == nil {
		f.normal = map[string]bool{}
	}
	for line := range strings.Lines(output) {
		f.normal[numbers.ReplaceAllString(strings.TrimSpace(ansi.ReplaceAllString(line, "")), "#")] = true
	}
}

func (f *failures) judge(passed bool, output string) ddmin.Outcome {
	if passed {
		return ddmin.Passes
	}
	want, both, extra := 0, 0, 0
	got := significant(output)
	for l := range f.original {
		if f.normal[l] {
			continue
		}
		want++
		if got[l] {
			both++
		}
	}
	for l := range got {
		if !f.normal[l] && !f.original[l] {
			extra++
		}
	}
	if both*10 >= want*9 && extra <= want/10 {
		return ddmin.Same
	}
	return ddmin.Other
}
