package nodes

import (
	"errors"
	"slices"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// Breaks of a node's connection: what its agent saw, and the restarts of the
// server the panel finds in the samples.

const (
	breakKeep = 30 * 24 * time.Hour
	breakMost = 200
	breakJoin = 3 * time.Second // closer than this, two are one
	breakLate = 5 * time.Minute // a clock ahead of the panel's by more is wrong
)

type Breaks struct {
	// Since: the agent looks after the connection from then on.
	Since time.Time `json:"since,omitzero"`
	// List: the newest first.
	List []nodeproto.Break `json:"list"`
}

func breaksKey(id string) string { return "breaks:" + id }

// Breaks lists the breaks of a node's connection.
func (s *Service) Breaks(id string) (Breaks, error) {
	if _, err := s.get(id); err != nil {
		return Breaks{}, err
	}
	return s.savedBreaks(id)
}

func (s *Service) savedBreaks(id string) (Breaks, error) {
	b := Breaks{List: []nodeproto.Break{}}
	if err := s.db.Get(store.Meta, breaksKey(id), &b); err != nil && !errors.Is(err, store.ErrNotFound) {
		return b, err
	}
	b.tidy(s.now())
	return b, nil
}

func (b *Breaks) tidy(now time.Time) {
	b.List = slices.DeleteFunc(b.List, func(x nodeproto.Break) bool { return x.To.Before(now.Add(-breakKeep)) })
	slices.SortStableFunc(b.List, func(x, y nodeproto.Break) int { return y.From.Compare(x.From) })
	b.List = b.List[:min(len(b.List), breakMost)]
}

// add takes a break in: one the panel has already, when its answer to the
// report was lost, or the rest of one, joins it.
func (b *Breaks) add(x nodeproto.Break) {
	for i := 0; i < len(b.List); i++ {
		y := b.List[i]
		if y.Kind != x.Kind || x.From.After(y.To.Add(breakJoin)) || y.From.After(x.To.Add(breakJoin)) {
			continue
		}
		if y.From.Before(x.From) {
			x.From = y.From
		}
		if y.To.After(x.To) {
			x.To = y.To
		}
		b.List = slices.Delete(b.List, i, i+1)
		i--
	}
	b.List = append(b.List, x)
}

func saneBreak(x nodeproto.Break, now time.Time) bool {
	switch x.Kind {
	case nodeproto.BreakNet, nodeproto.BreakStall, nodeproto.BreakReboot:
	default:
		return false
	}
	return x.To.After(x.From) && !x.To.After(now.Add(breakLate)) && !x.From.Before(now.Add(-breakKeep))
}

// saveBreaks keeps what a report brought. The first one of an agent that
// looks after the connection says since when it does.
func (s *Service) saveBreaks(id string, in []nodeproto.Break, now time.Time) {
	b, err := s.savedBreaks(id)
	if err == nil {
		if b.Since.IsZero() {
			b.Since = now.UTC()
		}
		for _, x := range in[max(len(in)-breakMost, 0):] {
			if saneBreak(x, now) {
				x.From, x.To = x.From.UTC(), x.To.UTC()
				b.add(x)
			}
		}
		b.tidy(now)
		err = s.db.Put(store.Meta, breaksKey(id), b)
	}
	if err != nil {
		s.log.Warn("breaks of the connection not saved", "node", id, "err", err)
	}
}
