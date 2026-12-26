package telemetry

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// Clients go to the same places every few minutes, so the windows of an hour
// say much the same twelve times. Those older than a day become one: a week
// takes half the room and half the time to read.

const (
	// rollAfter: a question about the last day finds its windows whole.
	rollAfter = 26 * time.Hour
	// rollRows and rollText bound what one hour of a node may be, a bigger
	// one stays as it is. A thousand busy clients make 150 000 rows.
	rollRows = 600_000
	rollText = 24 << 20 // of the names
	hourMark = "|h"
)

// winKey reads the key of a stored window, "unix|node" or "unix|node|h" for
// an hour of them: beside one, a window that comes late has its own place.
func winKey(k []byte) (start time.Time, node string, ok bool) {
	ts, node, ok := strings.Cut(string(k), "|")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if !ok || err != nil {
		return time.Time{}, "", false
	}
	return time.Unix(sec, 0).UTC(), strings.TrimSuffix(node, hourMark), true
}

type rollHour struct {
	day  []byte
	from time.Time
	node string
	keys [][]byte
}

// nextRoll finds the first hour after the given one (by time and node) that
// is old enough and has windows to put together.
func nextRoll(tx *bolt.Tx, after rollHour, before time.Time) (next rollHour, found bool) {
	root := tx.Bucket(bXray)
	days := root.Cursor()
	for d, _ := days.Seek(day(after.from)); d != nil; d, _ = days.Next() {
		b := root.Bucket(d)
		if b == nil {
			continue
		}
		var hour time.Time // that is being gathered, by node
		have := map[string][][]byte{}
		pick := func() bool {
			for node, keys := range have {
				late := hour.After(after.from) || hour.Equal(after.from) && node > after.node
				if late && (len(keys) > 1 || !bytes.HasSuffix(keys[0], []byte(hourMark))) && (!found || node < next.node) {
					next, found = rollHour{day: bytes.Clone(d), from: hour, node: node, keys: keys}, true
				}
			}
			clear(have)
			return found
		}
		c := b.Cursor()
		for k, _ := c.Seek([]byte(strconv.FormatInt(after.from.Unix(), 10))); k != nil; k, _ = c.Next() {
			start, node, ok := winKey(k)
			if !ok {
				continue
			}
			if h := start.Truncate(time.Hour); !h.Equal(hour) {
				if pick() {
					return next, true
				}
				if hour = h; !h.Add(time.Hour).Before(before) {
					return next, false
				}
			}
			have[node] = append(have[node], bytes.Clone(k))
		}
		if pick() {
			return next, true
		}
	}
	return next, false
}

// rollWindows puts the windows of one hour together; nil when that would be
// too much.
func rollWindows(from time.Time, starts []time.Time, vs [][]byte) (*nodeproto.XrayWindow, error) {
	type who struct{ user, ip int32 }
	type place struct {
		who
		host, out, port int32
	}
	type conn struct{ n, s int }
	r := newWinReader()
	r.times = true
	conns, rejects, dests := map[who]conn{}, map[who]conn{}, map[place]conn{}
	out := &nodeproto.XrayWindow{From: from}
	names, text := 0, 0
	for i, v := range vs {
		w, err := r.read(v)
		if err != nil {
			return nil, err
		}
		w.addresses()
		into := int(starts[i].Sub(from) / time.Second)
		length := int(lengthOf(v) / time.Second)
		last := func(s int) int {
			if s <= 0 || s > length {
				s = length // unknown: the end of the window
			}
			return into + s
		}
		add := func(m map[who]conn, l []winConn) {
			for _, c := range l {
				k := who{c.user, c.ip}
				a := m[k]
				m[k] = conn{a.n + c.n, max(a.s, last(c.s))}
			}
		}
		add(conns, w.conns)
		add(rejects, w.rejects)
		for _, g := range w.groups {
			for _, d := range g.dests {
				k := place{who{g.user, g.ip}, d.host, d.out, d.port}
				a := dests[k]
				dests[k] = conn{a.n + int(d.n), max(a.s, last(int(d.s)))}
			}
		}
		for _, h := range r.hosts.list[names:] {
			text += len(h)
		}
		if names = len(r.hosts.list); len(dests) > rollRows || text > rollText {
			return nil, nil
		}
		out.Dropped += w.dropped
	}
	list := func(m map[who]conn) []nodeproto.XrayConn {
		l := make([]nodeproto.XrayConn, 0, len(m))
		for k, c := range m {
			l = append(l, nodeproto.XrayConn{User: r.users.list[k.user], IP: r.ips.list[k.ip], N: min(c.n, maxTimes), S: c.s})
		}
		return l
	}
	out.Conns, out.Rejects = list(conns), list(rejects)
	out.Dests = make([]nodeproto.XrayDest, 0, len(dests))
	for k, d := range dests {
		out.Dests = append(out.Dests, nodeproto.XrayDest{User: r.users.list[k.user], IP: r.ips.list[k.ip], Host: r.hosts.list[k.host], Port: int(k.port), Out: r.outs.list[k.out], N: min(d.n, maxTimes), S: d.s})
	}
	return out, nil
}

// Roll puts the windows older than a day together by the hour, one node at a
// time and with rests, so that nobody notices. It returns how many hours
// were made.
func (s *Store) Roll(ctx context.Context) (int, error) {
	before := s.now().Add(-rollAfter)
	done := 0
	var at rollHour
	for {
		began := time.Now()
		var starts []time.Time
		var vs [][]byte
		found := false
		err := s.db.View(func(tx *bolt.Tx) error {
			if at, found = nextRoll(tx, at, before); !found {
				return nil
			}
			b := tx.Bucket(bXray).Bucket(at.day)
			for _, k := range at.keys {
				start, _, _ := winKey(k)
				starts, vs = append(starts, start), append(vs, bytes.Clone(b.Get(k)))
			}
			return nil
		})
		if err != nil || !found {
			return done, err
		}
		key := fmt.Appendf(nil, "%d|%s%s", at.from.Unix(), at.node, hourMark)
		if s.tooBig[string(key)] {
			continue
		}
		var v []byte
		w, err := rollWindows(at.from, starts, vs)
		if err == nil && w != nil {
			v = packAs(winHourTimed, w)
			check := newWinReader()
			check.times = true
			_, err = check.read(v)
		}
		if err != nil || w == nil {
			if s.tooBig == nil {
				s.tooBig = map[string]bool{}
			}
			s.tooBig[string(key)] = true
		} else {
			made := false
			err := s.db.Update(func(tx *bolt.Tx) error {
				made = false
				b := tx.Bucket(bXray).Bucket(at.day)
				if b == nil {
					return nil // too old by now
				}
				for i, k := range at.keys {
					if !bytes.Equal(b.Get(k), vs[i]) {
						return nil // sent again meanwhile: next time
					}
				}
				for _, k := range at.keys {
					if err := b.Delete(k); err != nil {
						return err
					}
				}
				made = true
				return b.Put(key, v)
			})
			if err != nil {
				return done, err
			}
			if made {
				done++
			}
		}
		select {
		case <-ctx.Done():
			return done, ctx.Err()
		case <-time.After(max(5*time.Millisecond, time.Since(began))): // half of one core at most
		}
	}
}
