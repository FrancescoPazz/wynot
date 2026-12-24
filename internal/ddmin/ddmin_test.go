package ddmin

import (
	"errors"
	"math/bits"
	"math/rand"
	"slices"
	"testing"
)

func seq(n int) []int {
	s := make([]int, n)
	for i := range s {
		s[i] = i
	}
	return s
}

func containsAll(s, want []int) bool {
	for _, w := range want {
		if !slices.Contains(s, w) {
			return false
		}
	}
	return true
}

func TestFindsExactCulprits(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for trial := 0; trial < 500; trial++ {
		n := 1 + rng.Intn(200)
		want := rng.Perm(n)[:1+rng.Intn(min(3, n))]
		slices.Sort(want)
		got, err := Minimize(seq(n), func(s []int) (bool, error) { return containsAll(s, want), nil })
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("n=%d: got %v, want %v", n, got, want)
		}
	}
}

func TestSingleCulpritIsLogarithmic(t *testing.T) {
	for c := 0; c < 1024; c += 37 {
		runs := 0
		got, _ := Minimize(seq(1024), func(s []int) (bool, error) {
			runs++
			return slices.Contains(s, c), nil
		})
		if !slices.Equal(got, []int{c}) {
			t.Fatalf("got %v, want [%d]", got, c)
		}
		if runs > 20 {
			t.Errorf("culprit %d took %d runs, want at most 2*log2(1024)", c, runs)
		}
	}
}

// Changes often depend on each other: undoing half of them does not compile.
// Whatever comes back must still be 1-minimal.
func TestResultIsOneMinimalWithInterference(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	for trial := 0; trial < 300; trial++ {
		n := 2 + rng.Intn(40)
		culprit := rng.Intn(n)
		dep := map[int]int{}
		for i := 0; i < n/3; i++ {
			dep[rng.Intn(n)] = rng.Intn(n)
		}
		test := func(s []int) (bool, error) {
			for a, b := range dep {
				if slices.Contains(s, a) != slices.Contains(s, b) {
					return false, nil // does not build
				}
			}
			return slices.Contains(s, culprit), nil
		}
		got, _ := Minimize(seq(n), test)
		if ok, _ := test(got); !ok {
			t.Fatal("result lost the property")
		}
		for i := range got {
			less := slices.Delete(slices.Clone(got), i, i+1)
			if ok, _ := test(less); ok && len(less) > 0 {
				t.Fatalf("not 1-minimal: %v still works without %d", got, got[i])
			}
		}
	}
}

func TestBudgetReturnsBestSoFar(t *testing.T) {
	runs := 0
	got, err := Minimize(seq(64), func(s []int) (bool, error) {
		if runs == 3 {
			return false, ErrBudget
		}
		runs++
		return slices.Contains(s, 5), nil
	})
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v", err)
	}
	if !slices.Contains(got, 5) || len(got) != 8 {
		t.Fatalf("got %v, want the 8 items around 5", got)
	}
}

func isolate(tiers [][]int, probe func([]int) Outcome) (best, rest []int, found bool, runs int) {
	s := Isolation[int]{
		Split: func(int) []int { return nil },
		Probe: func(undone, _, _ []int) (Outcome, error) { runs++; return probe(undone), nil },
	}
	var ts [][][]int
	for _, t := range tiers {
		ts = append(ts, [][]int{t})
	}
	found, _ = s.Run(ts)
	return s.Best, s.Rest, found, runs
}

func TestIsolateIsBinarySearchWhenNothingInterferes(t *testing.T) {
	for n := 1; n < 300; n += 7 {
		for c := 0; c < n; c += 1 + n/9 {
			got, _, found, runs := isolate([][]int{seq(n)}, func(s []int) Outcome {
				if slices.Contains(s, c) {
					return Passes
				}
				return Same
			})
			if !found || !slices.Equal(got, []int{c}) {
				t.Fatalf("n=%d c=%d: got %v %v", n, c, got, found)
			}
			if limit := 2 + bits.Len(uint(n)); runs > limit {
				t.Errorf("n=%d c=%d took %d runs, want at most %d", n, c, runs, limit)
			}
		}
	}
}

// 400 changes of which many only work together with a neighbour, as is typical
// for edits to the same or to nearby files.
func TestIsolateCopesWithInterference(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	total := 0
	const n, trials = 400, 100
	for trial := 0; trial < trials; trial++ {
		culprit := rng.Intn(n)
		var pairs [][2]int
		for i := 0; i < 80; i++ {
			a := rng.Intn(n - 5)
			b := a + 1 + rng.Intn(4)
			if a != culprit && b != culprit {
				pairs = append(pairs, [2]int{a, b})
			}
		}
		k := rng.Intn(n)
		got, _, found, runs := isolate([][]int{seq(n)[:k], seq(n)[k:]}, func(s []int) Outcome {
			for _, p := range pairs {
				if slices.Contains(s, p[0]) != slices.Contains(s, p[1]) {
					return Other
				}
			}
			if slices.Contains(s, culprit) {
				return Passes
			}
			return Same
		})
		if !found || got[0] != culprit {
			t.Fatalf("got %v %v, want %d", got, found, culprit)
		}
		total += runs
	}
	t.Logf("%d runs on average", total/trials)
	if total/trials > 150 {
		t.Error("too many")
	}
}

func TestIsolateGivesUpOnTwoCulprits(t *testing.T) {
	for _, tiers := range [][][]int{{seq(20)}, {seq(20)[:5], seq(20)[5:]}} {
		_, rest, found, _ := isolate(tiers, func(s []int) Outcome {
			a, b := slices.Contains(s, 3), slices.Contains(s, 11)
			switch {
			case a && b:
				return Passes
			case a || b:
				return Other // one failure less than before
			}
			return Same
		})
		slices.Sort(rest)
		if found || !slices.Equal(rest, []int{3, 11}) {
			t.Fatalf("got %v %v", rest, found)
		}
	}
}

// Splitting: a "file" n holds the "lines" 10n..10n+9.
func TestIsolateSplitsOnTheWay(t *testing.T) {
	type u struct{ file, line int }
	for culprit := 0; culprit < 80; culprit++ {
		runs := 0
		s := Isolation[u]{
			Split: func(x u) (out []u) {
				if x.line < 0 {
					for i := range 10 {
						out = append(out, u{x.file, x.file*10 + i})
					}
				}
				return
			},
			Probe: func(undone, _, _ []u) (Outcome, error) {
				runs++
				whole := false
				for _, x := range undone {
					if x.line == culprit {
						return Passes, nil
					}
					whole = whole || x.line < 0 && x.file == culprit/10
				}
				if whole { // the rest of the file is needed
					return Other, nil
				}
				return Same, nil
			},
		}
		var files []u
		for i := range 8 {
			files = append(files, u{i, -1})
		}
		found, _ := s.Run([][][]u{{files}})
		if !found || len(s.Best) != 1 || s.Best[0].line != culprit {
			t.Fatalf("culprit %d: %v %v", culprit, s.Best, found)
		}
		if runs > 16 {
			t.Errorf("culprit %d took %d runs", culprit, runs)
		}
	}
}
