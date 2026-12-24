package linediff

import (
	"math/rand"
	"strings"
	"testing"
)

func random(rng *rand.Rand, n int) []byte {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(string(rune('a' + rng.Intn(6))))
		if i < n-1 || rng.Intn(3) > 0 {
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// Undoing every hunk must give back the old file byte for byte, and undoing
// none must give the new one, whatever the contents.
func TestRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 5000; i++ {
		a, b := random(rng, rng.Intn(30)), random(rng, rng.Intn(30))
		la, lb := Lines(a), Lines(b)
		if strings.Join(la, "") != string(a) {
			t.Fatalf("Lines(%q) = %q", a, la)
		}
		h, ok := Diff(la, lb)
		if !ok {
			t.Fatal("gave up on a tiny file")
		}
		for _, hs := range [][]Hunk{h, Refine(h)} {
			if got := Undo(lb, hs, func(int) bool { return true }); string(got) != string(a) {
				t.Fatalf("undo all: %q -> %q gave %q", a, b, got)
			}
			if got := Undo(lb, hs, func(int) bool { return false }); string(got) != string(b) {
				t.Fatalf("undo none: %q -> %q gave %q", a, b, got)
			}
		}
	}
}

func TestSmallEditsGiveSmallHunks(t *testing.T) {
	old := Lines([]byte("a\nb\nc\nd\ne\nf\n"))
	new := Lines([]byte("a\nB\nc\nd\nE\nx\nf\n"))
	h, _ := Diff(old, new)
	if len(h) != 2 || h[0].NewStart != 1 || h[1].NewStart != 4 || len(h[1].New) != 2 {
		t.Fatalf("got %+v", h)
	}
}

func TestRefinePairsLines(t *testing.T) {
	old := Lines([]byte("1\n2\n3\n4\n"))
	new := Lines([]byte("1\nX\nY\n4\n"))
	h, _ := Diff(old, new)
	r := Refine(h)
	if len(h) != 1 || len(r) != 2 || r[1].New[0] != "Y\n" || r[1].Old[0] != "3\n" {
		t.Fatalf("got %+v then %+v", h, r)
	}
	got := Undo(new, r, func(i int) bool { return i == 1 })
	if string(got) != "1\nX\n3\n4\n" {
		t.Fatalf("got %q", got)
	}
}

func TestCRLFAndMissingNewline(t *testing.T) {
	old, new := []byte("a\r\nb\r\nc"), []byte("a\r\nB\r\nc")
	h, _ := Diff(Lines(old), Lines(new))
	if len(h) != 1 {
		t.Fatalf("got %+v", h)
	}
	if got := Undo(Lines(new), h, func(int) bool { return true }); string(got) != string(old) {
		t.Fatalf("got %q", got)
	}
}

func TestGivesUpOnHugeRewrites(t *testing.T) {
	a, b := make([]string, 9000), make([]string, 9000)
	for i := range a {
		a[i], b[i] = "a", "b"
	}
	if _, ok := Diff(a, b); ok {
		t.Fatal("expected ok=false")
	}
}
