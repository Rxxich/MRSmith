package downloads

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"mrsmith/internal/store"
)

// Whose request it was is found out once, in the background, and kept with
// the request: opening the page costs no reading of logs, and the answer
// stays when the logs are gone.

const (
	settleEvery = 5 * time.Minute
	// settleAfter: a node reports a window of five minutes when it is over.
	settleAfter = 8 * time.Minute
	// settleLate: a node without a link sends its logs later. For so long the
	// owner of a request nobody is known for is looked for again.
	settleLate = time.Hour
	// newestFor is how long the owners of the latest requests are believed.
	newestFor = 30 * time.Second
)

type keyedHit struct {
	key string
	Hit
}

var errEnough = errors.New("enough")

// scan reads the journal from its end down to the key, that one left out.
func (r *Recorder) scan(downTo string, fn func(keyedHit)) error {
	err := r.db.ScanReverse(store.Access, func(key string, raw []byte) error {
		if key <= downTo {
			return errEnough
		}
		h := keyedHit{key: key}
		if json.Unmarshal(raw, &h.Hit) == nil {
			h.Outcome, h.NotModified = h.outcome(), false
			fn(h)
		}
		return nil
	})
	if errors.Is(err, errEnough) {
		return nil
	}
	return err
}

// read returns the whole journal, the latest first, with the owners.
func (r *Recorder) read() ([]keyedHit, error) {
	var hits []keyedHit
	var open []int
	err := r.scan("", func(h keyedHit) {
		if !h.Settled && r.Owners != nil {
			open = append(open, len(hits))
		}
		hits = append(hits, h)
	})
	if err != nil || len(open) == 0 {
		return hits, err
	}
	n := &r.newest
	n.Lock()
	defer n.Unlock()
	if time.Since(n.at) > newestFor {
		// Before the first round there may be thousands: the round finds them.
		ask := make([]Hit, 0, len(open))
		var keys []string
		for _, i := range open {
			if time.Since(hits[i].Time) < 2*settleAfter+settleEvery {
				ask, keys = append(ask, hits[i].Hit), append(keys, hits[i].key)
			}
		}
		n.at, n.of = time.Now(), make(map[string]Owner, len(keys))
		if owners, err := r.Owners(ask); err != nil {
			r.log.Warn("owners of downloads", "err", err)
		} else {
			for i, o := range owners {
				n.of[keys[i]] = o
			}
		}
	}
	for _, i := range open {
		hits[i].Owner = n.of[hits[i].key]
	}
	return hits, nil
}

func (r *Recorder) settleLoop(ctx context.Context) {
	wait := time.Minute // the nodes come first after a start
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = settleEvery
		if err := r.Settle(time.Now().Add(-settleAfter)); err != nil {
			r.log.Warn("owners of downloads", "err", err)
		}
	}
}

// Settle finds the owners of the requests before the given time and keeps
// them with the requests. One without an owner is asked about again for a
// while.
func (r *Recorder) Settle(before time.Time) error {
	r.flushMu.Lock()
	cleared, from := r.cleared, r.settledTo
	r.flushMu.Unlock()
	var hits []Hit
	var keys, all []string // of those to ask about, of all; the latest first
	err := r.scan(from, func(h keyedHit) {
		if !h.Time.Before(before) {
			return
		}
		all = append(all, h.key)
		if !h.Settled {
			hits, keys = append(hits, h.Hit), append(keys, h.key)
		}
	})
	if err != nil {
		return err
	}
	left := ""
	if len(hits) > 0 {
		owners, err := r.Owners(hits)
		if err != nil {
			return err
		}
		items := make(map[string]any, len(hits))
		for i := range hits {
			if len(owners[i].Users) == 0 && hits[i].Time.After(before.Add(-settleLate)) {
				left = keys[i] // in the end the earliest of them
				continue
			}
			hits[i].Owner, hits[i].Settled = owners[i], true
			items[keys[i]] = hits[i]
		}
		r.flushMu.Lock()
		defer r.flushMu.Unlock()
		if r.cleared != cleared {
			return nil // emptied meanwhile: nothing may come back
		}
		if err := r.db.PutMany(store.Access, items); err != nil {
			return err
		}
		if err := r.db.TrimOldest(store.Access, keepHits); err != nil {
			return err
		}
	} else {
		r.flushMu.Lock()
		defer r.flushMu.Unlock()
	}
	for _, k := range all {
		if left == "" || k < left {
			r.settledTo = k
			break
		}
	}
	return nil
}
