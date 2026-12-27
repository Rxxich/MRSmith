package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// What went on before the table was there. A torrent shows itself when a
// connection begins; one that is open already goes on for hours, and blocking
// switched on beside it would cut nothing.

const (
	// recallBytes of the Xray log are read when a table comes.
	recallBytes = 32 << 20
	// roamQuick: a torrent goes to crowd/2 new places within that time, at half
	// as many ports at least.
	roamQuick = 30 * time.Second
	// roamKeep: after so long it is a new torrent. One that goes on hears of new
	// peers from its tracker every half an hour or hour.
	roamKeep = time.Hour
	// oldKeep: the first readings tell which of the old connections matter.
	oldKeep = 10 * time.Minute
	// maxCarry places of a set go over: nft needs a kilobyte for each.
	maxCarry = 20_000
)

// heritage is what a new table takes over from the one before it, be it that
// of an agent since restarted.
func (t *torrents) heritage(ctx context.Context) torrentRead {
	f, n, _ := strings.Cut(nodeproto.TorrentTable, " ")
	var all []byte
	for _, v := range []string{"4", "6"} {
		for _, set := range []string{"peers", "mates", "coded", "wary", "bad"} {
			// No such set, or no table: nothing to take over.
			if out, err := t.nft(ctx, "-j", "list", "set", f, n, set+v); err == nil {
				all = append(append(all, out...), '\n')
			}
		}
	}
	r, err := parseTorrent(all)
	if err != nil {
		t.a.log.Warn("торренты: прежняя таблица не прочитана", "err", err)
	}
	return r
}

// carry writes it into the new table.
func carry(r torrentRead, block bool) string {
	var b strings.Builder
	add := func(set string, places []netip.AddrPort) {
		b.WriteString(placeLines("add", set, places[:min(len(places), maxCarry)], nil))
	}
	add("peers", r.peers)
	var coded []netip.AddrPort
	for k := range r.coded {
		coded = append(coded, k)
	}
	add("coded", coded)
	if block {
		add("wary", r.wary)
		add("bad", r.bad)
	}
	ports := map[uint16]bool{}
	for _, m := range r.mates {
		v := "6"
		if m.peer.Addr().Is4() {
			v = "4"
		}
		fmt.Fprintf(&b, "add element %s mates%s { %s . %d . %d timeout 20m }\n", nodeproto.TorrentTable, v, m.peer.Addr(), m.peer.Port(), m.port)
		if !ports[m.port] {
			ports[m.port] = true
			fmt.Fprintf(&b, "add element %s live { %d timeout 20m }\n", nodeproto.TorrentTable, m.port)
		}
	}
	return b.String()
}

// openFlows are the connections the server has opened to high ports.
func openFlows() map[torrentFlow]bool {
	listen, out := listeningPorts(true), map[torrentFlow]bool{}
	eachSocket(func(local, peer netip.AddrPort, state byte) {
		if state == tcpOpen && peer.Port() >= 1024 && !peer.Addr().IsLoopback() && !listen[int(local.Port())] && len(out) < maxWent {
			out[torrentFlow{peer, local.Port()}] = true
		}
	})
	return out
}

// logClock is what the clock of Xray showed.
func logClock(line []byte) (time.Time, bool) {
	const form = "2006/01/02 15:04:05"
	if len(line) < len(form) {
		return time.Time{}, false
	}
	at, err := time.Parse(form, string(line[:len(form)]))
	return at, err == nil
}

// recall reads the end of the Xray log: whose the open connections are and
// where each client went lately. The live lines wait meanwhile.
func (t *torrents) recall(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	// The clock may be that of another time zone. The last line is as old as
	// the file.
	end := make([]byte, min(fi.Size(), maxLineBytes))
	f.ReadAt(end, fi.Size()-int64(len(end)))
	var ahead time.Duration
	lines := bytes.Split(end, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if at, ok := logClock(lines[i]); ok {
			ahead = fi.ModTime().Sub(at)
			break
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	open := map[netip.AddrPort]bool{}
	for f := range t.dark {
		open[f.peer] = true
	}
	from := max(0, fi.Size()-recallBytes)
	r := bufio.NewReaderSize(io.NewSectionReader(f, from, fi.Size()-from), 64<<10)
	for {
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			continue // a line without an end
		}
		if err != nil {
			return
		}
		if !bytes.Contains(line, []byte(" accepted tcp:")) {
			continue
		}
		at, ok := logClock(line)
		if !ok {
			continue
		}
		if l, ok := parseXray(string(bytes.TrimRight(line, "\r\n"))); ok {
			t.note(l, at.Add(ahead), open)
		}
	}
}

// roamer is a client and the last places he went to, each once.
type roamer struct {
	places [crowd / 2]netip.AddrPort
	at     [crowd / 2]time.Time
	n      int
	began  time.Time // when the last run did
	quick  time.Time // when he last went to so many within roamQuick
	seen   time.Time
}

// roam notes when a client begins to go to one place after another: what he
// used before that is no peer; the caller holds mu.
func (t *torrents) roam(who string, k netip.AddrPort, at time.Time) {
	r := t.roams[who]
	if r == nil {
		r = &roamer{}
		t.roams[who] = r
	}
	r.seen = at
	if slices.Contains(r.places[:], k) {
		return
	}
	r.places[r.n%len(r.places)], r.at[r.n%len(r.at)] = k, at
	r.n++
	first := r.at[r.n%len(r.at)]
	if r.n < len(r.at) || at.Sub(first) > roamQuick {
		return
	}
	if _, ports := spread(r.places[:]); ports < len(r.places)/2 {
		return
	}
	if at.Sub(r.quick) > roamKeep {
		r.began = first
	}
	r.quick = at
}

// lately says whether there were signs of a torrent of his not long ago: it may
// only be quiet; the caller holds mu.
func (t *torrents) lately(who string, at time.Time) bool {
	r := t.roams[who]
	return at.Sub(t.proved[who]) <= provedKeep || r != nil && at.Sub(r.quick) <= roamKeep
}

// began is when the torrent of a client did who goes to these places, as far as
// that is known; the caller holds mu.
func (t *torrents) began(who string, places []netip.AddrPort, now time.Time) time.Time {
	late := now.Add(-crowdLate)
	r := t.roams[who]
	if r == nil || r.began.IsZero() {
		return late
	}
	if now.Sub(r.quick) <= roamKeep {
		return r.began
	}
	// Long ago. It goes on if he still has to do with the places of that time.
	n := 0
	for _, k := range places {
		if x, ok := t.visitOf(k, who); ok && !x.since.Before(r.began) && !x.since.After(r.quick) {
			n++
		}
	}
	if n < crowd/2 {
		return late
	}
	return r.began
}

// busy notes data on a connection of his: he goes on with that place, however
// long ago he opened it; the caller holds mu.
func (t *torrents) busy(k netip.AddrPort, who xrayWho, now time.Time) {
	list := t.went[k]
	for i := range list {
		if list[i].who == who {
			list[i].busy = now
		}
	}
}
