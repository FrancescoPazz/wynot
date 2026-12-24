package ddmin

import "slices"

// Outcome of undoing a set of changes.
type Outcome int

const (
	Other  Outcome = iota // fails in some other way, which says nothing
	Same                  // fails exactly as before: these changes are innocent
	Passes                // works again: the culprit is among them
)

// Isolation is a search for the one change that is to blame.
//
// Minimize has to assume that every failure is alike. Isolation does not: a
// failure identical to the original one clears the changes that were undone,
// for good. That makes a large difference when changes depend on each other,
// since undoing many of them at once mostly just breaks the build. And because
// a change can be split into smaller ones on the way, no group is tried twice.
type Isolation[T any] struct {
	// Split breaks a change into smaller ones, or returns nil if it cannot.
	Split func(T) []T
	// Probe undoes some changes and says what happens. frame holds the changes
	// being looked through at the moment, suspects all those not cleared yet.
	Probe func(undone, suspects, frame []T) (Outcome, error)

	// Best is the smallest set whose undoing is known to work.
	Best []T
	// Rest holds the changes that could be neither cleared nor convicted.
	Rest []T
}

// Run looks for the culprit among changes whose undoing, all together, is known
// to work. Changes come in tiers, which are finished one after the other, and
// each tier in chunks, which take turns. It returns true if Best is a single
// culprit.
func (s *Isolation[T]) Run(tiers [][][]T) (found bool, err error) {
	var queues [][][]T
	for _, t := range tiers {
		t = slices.DeleteFunc(slices.Clone(t), func(c []T) bool { return len(c) == 0 })
		if len(t) > 0 {
			queues = append(queues, t)
		}
	}
	all := concat(concat(queues))
	if len(queues) == 1 && len(queues[0]) == 1 {
		return s.inside(all) // no need to try what is already known to work
	}
	s.Best = all
	for i, q := range queues {
		found, inside, err := s.walk(q, concat(concat(queues[i+1:])), concat(q))
		if err != nil || found || inside {
			return found, err
		}
	}
	return false, nil
}

// inside searches a set whose undoing is known to work.
func (s *Isolation[T]) inside(c []T) (found bool, err error) {
	for {
		s.Best, s.Rest = c, nil
		parts := s.halves(c)
		if parts == nil {
			return true, nil
		}
		if len(parts) == 1 { // the same change, described more precisely
			c = parts[0]
			continue
		}
		found, _, err := s.walk(parts, nil, concat(parts))
		return found, err
	}
}

// walk tries chunks breadth first. inside reports that one of them worked, in
// which case the search has already continued there and nowhere else.
func (s *Isolation[T]) walk(queue [][]T, later, frame []T) (found, inside bool, err error) {
	unresolved := false
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if len(later) == 0 && len(queue) == 0 && len(s.Rest) == 0 && !unresolved && len(c) < len(frame) {
			// Everything else has been cleared, so it must be this.
			if parts := s.halves(c); len(parts) > 1 {
				queue = parts
				continue
			}
		}
		suspects := append(append(append([]T(nil), c...), concat(queue)...), append(append([]T(nil), s.Rest...), later...)...)
		o, err := s.Probe(c, suspects, frame)
		if err != nil {
			s.Rest = suspects
			return false, false, err
		}
		switch o {
		case Passes:
			found, err := s.inside(c)
			return found, true, err
		case Other:
			unresolved = true
			if parts := s.halves(c); parts == nil {
				s.Rest = append(s.Rest, c...)
			} else if len(parts) == 1 {
				s.Rest = append(s.Rest, parts[0]...)
			} else {
				queue = append(queue, parts...)
			}
		}
	}
	return false, false, nil
}

// halves divides a chunk in two. A single change is split up first; if that
// only yields a more precise version of itself, that is returned alone.
func (s *Isolation[T]) halves(c []T) [][]T {
	if len(c) == 1 {
		if c = s.Split(c[0]); len(c) == 0 {
			return nil
		}
		if len(c) == 1 {
			return [][]T{c}
		}
	}
	m := (len(c) + 1) / 2
	return [][]T{c[:m:m], c[m:len(c):len(c)]}
}

func concat[T any](cs [][]T) []T {
	var out []T
	for _, c := range cs {
		out = append(out, c...)
	}
	return out
}
