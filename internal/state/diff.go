package state

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Kind groups changes that are not files Git can see.
type Kind string

const (
	Service Kind = "service"
	Tool    Kind = "version"
	Env     Kind = "variable"
	Dotenv  Kind = ".env"
	Package Kind = "package"
	Ignored Kind = "ignored file"
)

// Change is one difference in a project's surroundings.
type Change struct {
	Kind   Kind   `json:"kind"`
	Name   string `json:"name"`
	File   string `json:"file,omitempty"` // for .env entries
	Detail string `json:"detail"`         // reads on from the name: "changed", "1.2 → 1.3"

	// CanUndo is set when the old situation can be recreated for a test run.
	// OldText is then the previous value, unless the variable was not set.
	CanUndo bool    `json:"can_undo"`
	OldText *string `json:"-"`
}

// Diff compares surroundings. File contents are compared through Git instead.
func Diff(old, now *State) []Change {
	var out []Change

	for _, p := range old.Ports {
		if !slices.Contains(now.Ports, p) {
			out = append(out, Change{Kind: Service, Name: portName(p), Detail: "was running, now it is not"})
		}
	}
	for _, p := range now.Ports {
		if !slices.Contains(old.Ports, p) {
			out = append(out, Change{Kind: Service, Name: portName(p), Detail: "was free, now something is using it"})
		}
	}

	each(old.Tools, now.Tools, func(name, a, b string, _, hasNew bool) {
		if !hasNew {
			b = "not found"
		}
		if a != "" {
			out = append(out, Change{Kind: Tool, Name: name, Detail: a + " → " + b})
		}
	})

	for _, f := range union(old.Dotenv, now.Dotenv) {
		a, hadOld := old.Dotenv[f]
		b, hasNew := now.Dotenv[f]
		if !hasNew {
			out = append(out, Change{Kind: Dotenv, Name: f, File: f, Detail: "was deleted"})
			continue
		}
		if !hadOld {
			out = append(out, Change{Kind: Dotenv, Name: f, File: f, Detail: "is new", CanUndo: true})
			continue
		}
		each(a, b, func(k, _, _ string, had, has bool) {
			c := Change{Kind: Dotenv, Name: k, File: f, Detail: "changed"}
			if !has {
				c.Detail = "was removed"
			} else if !had {
				c.Detail, c.CanUndo = "was added", true
			}
			out = append(out, c)
		})
	}

	for _, k := range union(old.Env, now.Env) {
		a, had := old.Env[k]
		b, has := now.Env[k]
		if had && has && a.Hash == b.Hash {
			continue
		}
		c := Change{Kind: Env, Name: k}
		switch {
		case !had:
			c.Detail, c.CanUndo = "was not set before", true
		case !has:
			c.Detail = "is no longer set"
		default:
			c.Detail = "changed"
		}
		if had && a.Text != "" {
			c.CanUndo, c.OldText = true, &a.Text
			if k == "PATH" {
				c.Detail = pathDetail(a.Text, b.Text)
			} else if has {
				c.Detail = quote(a.Text) + " → " + quote(b.Text)
			} else {
				c.Detail = "was " + quote(a.Text) + ", now it is not set"
			}
		}
		out = append(out, c)
	}

	each(old.Packages, now.Packages, func(n, a, b string, had, has bool) {
		c := Change{Kind: Package, Name: n, Detail: a + " → " + b}
		if !has {
			c.Detail = a + " is no longer installed"
		} else if !had {
			c.Detail = b + " was installed"
		}
		out = append(out, c)
	})
	each(old.Ignored, now.Ignored, func(n, _, _ string, had, has bool) {
		c := Change{Kind: Ignored, Name: n, Detail: "changed"}
		if !has {
			c.Detail = "was deleted"
		} else if !had {
			c.Detail = "is new"
		}
		out = append(out, c)
	})
	return out
}

func portName(p int) string {
	if n := services[p]; n != "" {
		return n + " (port " + strconv.Itoa(p) + ")"
	}
	return "port " + strconv.Itoa(p)
}

func pathDetail(old, now string) string {
	a, b := filepath.SplitList(old), filepath.SplitList(now)
	var parts []string
	for _, d := range b {
		if !slices.Contains(a, d) {
			parts = append(parts, "+"+d)
		}
	}
	for _, d := range a {
		if !slices.Contains(b, d) {
			parts = append(parts, "−"+d)
		}
	}
	if len(parts) == 0 {
		return "same directories, different order"
	}
	if len(parts) > 3 {
		parts = append(parts[:3], fmt.Sprintf("and %d more", len(parts)-3))
	}
	return strings.Join(parts, "  ")
}

func quote(s string) string {
	if r := []rune(s); len(r) > 60 {
		s = string(r[:57]) + "..."
	}
	return strconv.Quote(s)
}

func union[V any](a, b map[string]V) []string {
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func each(a, b map[string]string, f func(key, old, now string, had, has bool)) {
	for _, k := range union(a, b) {
		x, had := a[k]
		y, has := b[k]
		if had != has || x != y {
			f(k, x, y, had, has)
		}
	}
}
