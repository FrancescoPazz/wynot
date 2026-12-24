//go:build unix

package hunt

import (
	"testing"

	"github.com/FrancescoPazz/wynot/internal/ddmin"
)

func TestJudge(t *testing.T) {
	f := &failures{}
	f.passed("ok 1 - adds\nok 2 - subtracts\n# fail 0\n")
	f.original = significant("ok 1 - adds\nnot ok 2 - subtracts (3ms)\n  error: 1 == 2\n# fail 1\n")
	for out, want := range map[string]ddmin.Outcome{
		"not ok 2 - subtracts (91ms)\n  error: 7 == 2\n# fail 1\n":                              ddmin.Same,
		"\x1b[31mnot ok 2 - subtracts (91ms)\x1b[0m\n  error: 7 == 2\n":                         ddmin.Same,
		"SyntaxError: unexpected token\n# fail 1\n":                                             ddmin.Other,
		"not ok 1 - adds (1ms)\nnot ok 2 - subtracts (3ms)\n  error: 1 == 2\n  error: a == b\n": ddmin.Other,
		"": ddmin.Other,
	} {
		if got := f.judge(false, out); got != want {
			t.Errorf("judge(%q) = %v, want %v", out, got, want)
		}
	}
	silent := &failures{original: significant("")}
	if silent.judge(false, "") != ddmin.Same || silent.judge(false, "sh: syntax error") != ddmin.Other {
		t.Error("silent commands are misjudged")
	}
}
