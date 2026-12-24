// Package linediff compares two versions of a file line by line and can rebuild
// any mixture of the two, one change at a time.
package linediff

import (
	"bytes"
	"strings"
)

// Hunk is a run of lines that differ. OldStart and NewStart are 0-based.
type Hunk struct {
	OldStart, NewStart int
	Old, New           []string // with their line endings
}

// IsBinary uses the same rule as Git: a NUL byte in the first 8000 bytes.
func IsBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0
}

// Lines splits text into lines, each keeping its newline.
func Lines(b []byte) []string {
	lines := strings.SplitAfter(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Diff returns the hunks that turn old into new. It returns ok=false when the
// files are so different that a line diff would be slow and meaningless.
func Diff(old, new []string) (hunks []Hunk, ok bool) {
	// Common prefix and suffix first: most edits touch a small part of a file.
	pre := 0
	for pre < len(old) && pre < len(new) && old[pre] == new[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(new)-pre && old[len(old)-1-suf] == new[len(new)-1-suf] {
		suf++
	}
	keep, ok := myers(old[pre:len(old)-suf], new[pre:len(new)-suf])
	if !ok {
		return nil, false
	}

	oi, ni := pre, pre
	flush := func(oe, ne int) {
		if oi < oe || ni < ne {
			hunks = append(hunks, Hunk{oi, ni, old[oi:oe], new[ni:ne]})
		}
	}
	for _, m := range keep {
		o, n := m[0]+pre, m[1]+pre
		flush(o, n)
		oi, ni = o+1, n+1
	}
	flush(len(old)-suf, len(new)-suf)
	return hunks, true
}

const maxEdits = 4000

// myers returns the matching line pairs of a longest common subsequence.
func myers(a, b []string) (matches [][2]int, ok bool) {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return nil, true
	}
	limit := min(n+m, maxEdits)
	v := make([]int, 2*limit+3)
	off := limit + 1
	var trace [][]int
	for d := 0; d <= limit; d++ {
		trace = append(trace, append([]int(nil), v[off-d-1:off+d+2]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, n, m), true
			}
		}
	}
	return nil, false
}

func backtrack(trace [][]int, x, y int) [][2]int {
	var rev [][2]int
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d] // covers diagonals -d-1 .. d+1
		at := func(k int) int { return v[k+d+1] }
		k := x - y
		prev := k + 1
		if !(k == -d || (k != d && at(k-1) < at(k+1))) {
			prev = k - 1
		}
		px := at(prev)
		py := px - prev
		for x > px && y > py && x > 0 && y > 0 {
			x--
			y--
			rev = append(rev, [2]int{x, y})
		}
		if d > 0 {
			x, y = px, py
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// Refine splits hunks into the smallest independent pieces that still make
// sense: when a hunk replaces n lines with n lines, each pair stands alone.
func Refine(hunks []Hunk) []Hunk {
	var out []Hunk
	for _, h := range hunks {
		if len(h.Old) != len(h.New) || len(h.Old) < 2 {
			out = append(out, h)
			continue
		}
		for i := range h.Old {
			if h.Old[i] != h.New[i] {
				out = append(out, Hunk{h.OldStart + i, h.NewStart + i, h.Old[i : i+1], h.New[i : i+1]})
			}
		}
	}
	return out
}

// Undo returns new with the hunks marked in undo put back to their old text.
func Undo(new []string, hunks []Hunk, undo func(i int) bool) []byte {
	var b bytes.Buffer
	pos := 0
	for i, h := range hunks {
		for ; pos < h.NewStart; pos++ {
			b.WriteString(new[pos])
		}
		src := h.New
		if undo(i) {
			src = h.Old
		}
		for _, l := range src {
			b.WriteString(l)
		}
		pos = h.NewStart + len(h.New)
	}
	for ; pos < len(new); pos++ {
		b.WriteString(new[pos])
	}
	return b.Bytes()
}
