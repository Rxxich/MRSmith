package telemetry

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"mrsmith/internal/nodeproto"
)

// A window in the file is JSON (it starts with "{", all there was before
// 1.2.0) or the byte winPacked, the length of the first part and two zstd
// blocks: who connected, and where to. Every word stands once in a table and
// the rows are columns of numbers. Where to is told client by client: a busy
// node has a thousand of them and twenty thousand rows in a window, and a
// question about a day reads three hundred windows of each node.
//
// winHour is the same for an hour made of windows (roll.go). The timed ones,
// since 1.2.2, end with a third part: when the client was at each place last,
// a byte for a row. Only questions about the time read it.
const (
	winPacked    = 2
	winHour      = 3
	winTimed     = 4
	winHourTimed = 5
	// lastStep is how exact the time is, in seconds; in an hour it is a minute.
	lastStep = 5
)

func timed(kind byte) bool { return kind == winTimed || kind == winHourTimed }

// lastByte keeps the last second of a row; 0 is unknown.
func lastByte(kind byte, s int) byte {
	switch {
	case s <= 0:
		return 0
	case kind == winHourTimed:
		return byte(min(s/60, 60) + 1)
	}
	return byte(max(1, min((s+lastStep/2)/lastStep, 255)))
}

func lastSecond(kind, b byte) int32 {
	switch {
	case b == 0:
		return 0
	case kind == winHourTimed:
		return max((int32(b)-1)*60, 1)
	}
	return int32(b) * lastStep
}

// lengthOf says how long the stored window v covers.
func lengthOf(v []byte) time.Duration {
	if len(v) > 0 && (v[0] == winHour || v[0] == winHourTimed) {
		return time.Hour
	}
	return windowLen
}

var (
	errWindow = errors.New("журнал Xray не читается")

	winEncoder = sync.OnceValue(func() *zstd.Encoder {
		e, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithLowerEncoderMem(true))
		if err != nil {
			panic(err) // only for wrong options
		}
		return e
	})
	winDecoder = sync.OnceValue(func() *zstd.Decoder {
		d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(2), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			panic(err)
		}
		return d
	})
)

// ---- writing ------------------------------------------------------------------

type wordTable struct {
	ids map[string]uint64
	b   []byte
}

func (t *wordTable) id(w string) uint64 {
	n, ok := t.ids[w]
	if !ok {
		if t.ids == nil {
			t.ids = map[string]uint64{}
		}
		n = uint64(len(t.ids))
		t.ids[w] = n
		t.b = append(binary.AppendUvarint(t.b, uint64(len(w))), w...)
	}
	return n
}

func (t *wordTable) appendTo(b []byte) []byte {
	return append(binary.AppendUvarint(b, uint64(len(t.ids))), t.b...)
}

// column appends one figure of every row.
func column[T any](b []byte, rows []T, of func(*T) uint64) []byte {
	for i := range rows {
		b = binary.AppendUvarint(b, of(&rows[i]))
	}
	return b
}

func packWindow(w *nodeproto.XrayWindow) []byte { return packAs(winTimed, w) }

func packAs(kind byte, w *nodeproto.XrayWindow) []byte {
	var users, ips, hosts, outs wordTable
	conns := func(b []byte, l []nodeproto.XrayConn) []byte {
		b = binary.AppendUvarint(b, uint64(len(l)))
		b = column(b, l, func(c *nodeproto.XrayConn) uint64 { return users.id(c.User) })
		b = column(b, l, func(c *nodeproto.XrayConn) uint64 { return ips.id(c.IP) })
		b = column(b, l, func(c *nodeproto.XrayConn) uint64 { return uint64(max(c.N, 0)) })
		return column(b, l, func(c *nodeproto.XrayConn) uint64 { return uint64(max(c.S, 0)) })
	}
	rows := conns(conns(nil, w.Conns), w.Rejects)
	rows = binary.AppendUvarint(rows, uint64(max(w.Dropped, 0)))

	l := slices.Clone(w.Dests)
	slices.SortFunc(l, func(a, b nodeproto.XrayDest) int {
		return cmp.Or(cmp.Compare(a.User, b.User), cmp.Compare(a.IP, b.IP), cmp.Compare(a.Host, b.Host), a.Port-b.Port)
	})
	names := make([]string, len(l))
	for i := range l {
		names[i] = l[i].Host
	}
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		hosts.id(n) // the numbers go up as the names do
	}
	// A port and an outbound: a window has few such pairs.
	type way struct {
		port int
		out  string
	}
	ways := map[way]uint64{}
	var wayList []way
	wayID := func(d *nodeproto.XrayDest) uint64 {
		k := way{max(d.Port, 0), d.Out}
		n, ok := ways[k]
		if !ok {
			n = uint64(len(wayList))
			ways[k], wayList = n, append(wayList, k)
		}
		return n
	}
	type group struct{ user, ip, n uint64 }
	var groups []group
	var places []byte
	for i := range l {
		if i == 0 || l[i].User != l[i-1].User || l[i].IP != l[i-1].IP {
			groups = append(groups, group{user: users.id(l[i].User), ip: ips.id(l[i].IP)})
		}
		groups[len(groups)-1].n++
	}
	at := 0
	for _, g := range groups {
		was := uint64(0)
		for i := range l[at : at+int(g.n)] {
			id := hosts.id(l[at+i].Host)
			places = binary.AppendUvarint(places, id-was) // how much further down the table
			was = id
		}
		at += int(g.n)
	}
	places = column(places, l, wayID)
	places = column(places, l, func(d *nodeproto.XrayDest) uint64 { return uint64(max(d.N, 0)) })

	dests := binary.AppendUvarint(nil, uint64(len(wayList)))
	dests = column(dests, wayList, func(w *way) uint64 { return uint64(w.port) })
	dests = column(dests, wayList, func(w *way) uint64 { return outs.id(w.out) })
	dests = binary.AppendUvarint(dests, uint64(len(groups)))
	dests = column(dests, groups, func(g *group) uint64 { return g.user })
	dests = column(dests, groups, func(g *group) uint64 { return g.ip })
	dests = column(dests, groups, func(g *group) uint64 { return g.n })
	dests = append(dests, places...)

	enc := winEncoder()
	head := enc.EncodeAll(append(ips.appendTo(users.appendTo(nil)), rows...), nil)
	out := binary.AppendUvarint([]byte{kind}, uint64(len(head)))
	dests = append(outs.appendTo(hosts.appendTo(nil)), dests...)
	if !timed(kind) {
		return enc.EncodeAll(dests, append(out, head...))
	}
	body := enc.EncodeAll(dests, nil)
	last := make([]byte, len(l))
	for i := range l {
		last[i] = lastByte(kind, l[i].S)
	}
	out = append(binary.AppendUvarint(out, uint64(len(body))), head...)
	return enc.EncodeAll(last, append(out, body...))
}

// ---- reading ------------------------------------------------------------------

// words numbers the words of all the windows read for one question: sums are
// kept by number, which is much faster than by word. Number 0 is "".
type words struct {
	ids  map[string]int32
	list []string
}

func newWords() words { return words{ids: map[string]int32{"": 0}, list: []string{""}} }

func (n *words) id(w []byte) int32 {
	id, ok := n.ids[string(w)]
	if !ok {
		s := string(w)
		id = int32(len(n.list))
		n.ids[s] = id
		n.list = append(n.list, s)
	}
	return id
}

// known remembers an answer about each word.
type known[T any] struct {
	n   *words
	ask func(word string) T
	has []bool
	v   []T
}

func (k *known[T]) of(id int32) T {
	if int(id) >= len(k.v) {
		more := len(k.n.list)
		k.has = append(k.has, make([]bool, more-len(k.has))...)
		k.v = append(k.v, make([]T, more-len(k.v))...)
	}
	if !k.has[id] {
		k.v[id], k.has[id] = k.ask(k.n.list[id]), true
	}
	return k.v[id]
}

type winConn struct {
	user, ip int32
	n, s     int
}

// winGroup is where one client went from one address.
type winGroup struct {
	user, ip int32
	dests    []winDest
}

// winDest: s is the second of the window it was the last time (0: unknown, or
// the reader was not asked for it).
type winDest struct{ host, out, port, n, s int32 }

// winData is a window as it is read; the next one takes its place.
type winData struct {
	conns, rejects []winConn
	groups         []winGroup
	dropped        int
}

// winReader reads the windows of one question.
type winReader struct {
	users, ips, hosts, outs words
	noDests                 bool // leave out where they went
	times                   bool // read when they were there last
	// only, when set, looks at the clients and addresses of a packed window;
	// if it says no, where they went is not read.
	only func(users, ips []int32) bool
	win  winData
	raw  []byte
	rows []winDest // of all the groups of the window
	tabs [6][]int32
}

func newWinReader() *winReader {
	return &winReader{users: newWords(), ips: newWords(), hosts: newWords(), outs: newWords()}
}

// winFields takes numbers and words off the front; one that is wrong spoils
// the rest.
type winFields struct {
	b   []byte
	bad bool
}

func (f *winFields) num() int {
	if len(f.b) > 0 && f.b[0] < 0x80 { // most of them
		v := int(f.b[0])
		f.b = f.b[1:]
		return v
	}
	return f.long()
}

func (f *winFields) long() int {
	v, n := binary.Uvarint(f.b)
	if n <= 0 || v > math.MaxInt32 {
		f.b, f.bad = nil, true
		return 0
	}
	f.b = f.b[n:]
	return int(v)
}

// count is a number of things that follow, a byte each at least.
func (f *winFields) count() int {
	n := f.num()
	if n > len(f.b) {
		f.b, f.bad = nil, true
		return 0
	}
	return n
}

// table reads words and returns their numbers.
func (f *winFields) table(n *words, ids []int32) []int32 {
	ids = ids[:0]
	for range f.count() {
		l := f.count()
		ids = append(ids, n.id(f.b[:l]))
		f.b = f.b[l:]
	}
	return ids
}

func (f *winFields) word(ids []int32) int32 {
	i := f.num()
	if i >= len(ids) {
		f.b, f.bad = nil, true
		return 0
	}
	return ids[i]
}

func (f *winFields) conns(l []winConn, users, ips []int32) []winConn {
	l = append(l[:0], make([]winConn, f.count())...)
	for i := range l {
		l[i].user = f.word(users)
	}
	for i := range l {
		l[i].ip = f.word(ips)
	}
	for i := range l {
		l[i].n = f.num()
	}
	for i := range l {
		l[i].s = f.num()
	}
	return l
}

func (r *winReader) read(v []byte) (*winData, error) {
	w := &r.win
	w.conns, w.rejects, w.groups, w.dropped = w.conns[:0], w.rejects[:0], w.groups[:0], 0
	r.rows = r.rows[:0]
	if len(v) > 0 && v[0] == '{' {
		return w, r.readPlain(v)
	}
	if len(v) < 2 || v[0] < winPacked || v[0] > winHourTimed {
		return nil, errWindow
	}
	kind := v[0]
	size, n := binary.Uvarint(v[1:])
	if n <= 0 || size > uint64(len(v)-1-n) {
		return nil, errWindow
	}
	v = v[1+n:]
	var last []byte
	if timed(kind) {
		body, n := binary.Uvarint(v)
		if n <= 0 || body > uint64(len(v)-n) || size > uint64(len(v)-n)-body {
			return nil, errWindow
		}
		v = v[n:]
		v, last = v[:size+body], v[size+body:]
	}
	raw, err := winDecoder().DecodeAll(v[:size], r.raw[:0])
	if err != nil {
		return nil, err
	}
	r.raw = raw
	f := winFields{b: raw}
	users := f.table(&r.users, r.tabs[0])
	ips := f.table(&r.ips, r.tabs[1])
	r.tabs[0], r.tabs[1] = users, ips
	w.conns = f.conns(w.conns, users, ips)
	w.rejects = f.conns(w.rejects, users, ips)
	w.dropped = f.num()
	if f.bad {
		return nil, errWindow
	}
	if r.noDests || r.only != nil && !r.only(users, ips) {
		return w, nil
	}
	if raw, err = winDecoder().DecodeAll(v[size:], r.raw[:0]); err != nil {
		return nil, err
	}
	r.raw = raw
	f = winFields{b: raw}
	hosts := f.table(&r.hosts, r.tabs[2])
	outs := f.table(&r.outs, r.tabs[3])
	r.tabs[2], r.tabs[3] = hosts, outs
	ports, outOf := r.tabs[4][:0], r.tabs[5][:0] // of each way
	n = f.count()
	for range n {
		ports = append(ports, int32(f.num()))
	}
	for range n {
		outOf = append(outOf, f.word(outs))
	}
	r.tabs[4], r.tabs[5] = ports, outOf

	groups := append(w.groups, make([]winGroup, f.count())...)
	for i := range groups {
		groups[i].user = f.word(users)
	}
	for i := range groups {
		groups[i].ip = f.word(ips)
	}
	left := f // the sizes are read twice
	total := 0
	for range groups {
		total += left.num()
	}
	if left.bad || total > len(left.b)/3 { // a row is three numbers
		return nil, errWindow
	}
	rows := slices.Grow(r.rows, total)[:total]
	r.rows = rows
	at := 0
	for i := range groups {
		to := at + f.num()
		groups[i].dests = rows[at:to:to]
		at = to
	}
	for i := range groups {
		id := 0
		for j := range groups[i].dests {
			if id += f.num(); id >= len(hosts) {
				return nil, errWindow
			}
			groups[i].dests[j].host = hosts[id]
		}
	}
	for i := range rows {
		way := f.num()
		if way >= len(ports) {
			return nil, errWindow
		}
		rows[i].port, rows[i].out = ports[way], outOf[way]
	}
	for i := range rows {
		rows[i].n = int32(f.num())
	}
	w.groups = groups
	if f.bad {
		return nil, errWindow
	}
	if !r.times {
		return w, nil
	}
	if len(last) == 0 { // the rows are used again
		for i := range rows {
			rows[i].s = 0
		}
		return w, nil
	}
	if raw, err = winDecoder().DecodeAll(last, r.raw[:0]); err != nil {
		return nil, err
	}
	if r.raw = raw; len(raw) != len(rows) {
		return nil, errWindow
	}
	for i := range rows {
		rows[i].s = lastSecond(kind, raw[i])
	}
	return w, nil
}

func (r *winReader) readPlain(v []byte) error {
	var p nodeproto.XrayWindow
	if err := json.Unmarshal(v, &p); err != nil {
		return err
	}
	w := &r.win
	conns := func(l []winConn, from []nodeproto.XrayConn) []winConn {
		for _, c := range from {
			l = append(l, winConn{user: r.users.id([]byte(c.User)), ip: r.ips.id([]byte(c.IP)), n: c.N, s: c.S})
		}
		return l
	}
	w.conns, w.rejects, w.dropped = conns(w.conns, p.Conns), conns(w.rejects, p.Rejects), p.Dropped
	if r.noDests {
		return nil
	}
	r.rows = slices.Grow(r.rows, len(p.Dests))
	for _, d := range p.Dests {
		if d.N < 0 || d.N > math.MaxInt32 || d.Port < 0 || d.Port > math.MaxUint16 {
			continue
		}
		at := len(r.rows)
		r.rows = append(r.rows, winDest{host: r.hosts.id([]byte(d.Host)), out: r.outs.id([]byte(d.Out)), port: int32(d.Port), n: int32(d.N), s: int32(min(max(d.S, 0), int(windowLen/time.Second)))})
		w.groups = append(w.groups, winGroup{user: r.users.id([]byte(d.User)), ip: r.ips.id([]byte(d.IP)), dests: r.rows[at : at+1 : at+1]})
	}
	return nil
}
