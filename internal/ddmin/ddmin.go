// Package ddmin implements the minimising delta debugging algorithm described
// by Andreas Zeller in "Yesterday, my program worked. Today, it does not. Why?"
// (ESEC/FSE 1999), refined by Zeller and Hildebrandt in 2002.
//
// It is given a set of changes that, taken together, have some property (here:
// "undoing all of them makes the command pass again") and returns a subset that
// still has the property but from which no single change can be removed.
package ddmin

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

// ErrBudget is returned when the test function asks to stop early. The slice
// returned alongside it is the smallest set known to have the property so far.
var ErrBudget = errors.New("ran out of test runs")

// Test reports whether a subset still has the property.
type Test func(subset []int) (bool, error)

// Minimize reduces items to a 1-minimal subset for which test holds. The caller
// guarantees that test holds for items as a whole. Items should be ordered from
// most to least suspicious: earlier chunks are always tried first.
//
// If test returns an error, Minimize stops and returns the best subset so far
// together with that error.
func Minimize(items []int, test Test) ([]int, error) {
	cur := slices.Clone(items)
	seen := map[string]bool{}
	check := func(s []int) (bool, error) {
		k := key(s)
		if v, ok := seen[k]; ok {
			return v, nil
		}
		v, err := test(s)
		if err == nil {
			seen[k] = v
		}
		return v, err
	}

	n := 2
	for len(cur) >= 2 {
		n = min(n, len(cur))
		chunks := split(cur, n)

		reduced := false
		for _, c := range chunks {
			ok, err := check(c)
			if err != nil {
				return cur, err
			}
			if ok {
				cur, n, reduced = c, 2, true
				break
			}
		}
		if reduced {
			continue
		}
		if n > 2 { // with two chunks the complements are the chunks themselves
			for i := range chunks {
				rest := without(chunks, i)
				ok, err := check(rest)
				if err != nil {
					return cur, err
				}
				if ok {
					cur, n, reduced = rest, max(n-1, 2), true
					break
				}
			}
			if reduced {
				continue
			}
		}
		if n >= len(cur) {
			break
		}
		n = min(2*n, len(cur))
	}
	return cur, nil
}

func split(s []int, n int) [][]int {
	out := make([][]int, 0, n)
	for i := 0; i < n; i++ {
		lo, hi := i*len(s)/n, (i+1)*len(s)/n
		if lo < hi {
			out = append(out, slices.Clone(s[lo:hi]))
		}
	}
	return out
}

func without(chunks [][]int, skip int) []int {
	var out []int
	for i, c := range chunks {
		if i != skip {
			out = append(out, c...)
		}
	}
	return out
}

func key(s []int) string {
	c := slices.Clone(s)
	slices.Sort(c)
	var b strings.Builder
	for _, v := range c {
		b.WriteString(strconv.Itoa(v))
		b.WriteByte(',')
	}
	return b.String()
}
