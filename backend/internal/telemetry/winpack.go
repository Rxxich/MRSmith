package telemetry

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync"

	"github.com/klauspost/compress/zstd"

	"mrsmith/internal/nodeproto"
)

// A window in the file is JSON (it starts with "{", all there was before
// 1.2.0) or the byte winPacked, the length of the first part and two zstd
// blocks: who connected, and where to. Every word stands once in a table and
// the rows are columns of numbers. Thirty nodes make nine thousand windows a
// day, and a question reads them all.
const winPacked = 1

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

func packWindow(w *nodeproto.XrayWindow) []byte {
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

	// Rows of one client side by side: such columns pack better.
	l := slices.Clone(w.Dests)
	slices.SortFunc(l, func(a, b nodeproto.XrayDest) int {
		return cmp.Or(cmp.Compare(a.User, b.User), cmp.Compare(a.IP, b.IP), cmp.Compare(a.Host, b.Host), a.Port-b.Port)
	})
	dests := binary.AppendUvarint(nil, uint64(len(l)))
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return users.id(d.User) })
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return ips.id(d.IP) })
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return hosts.id(d.Host) })
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return uint64(max(d.Port, 0)) })
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return outs.id(d.Out) })
	dests = column(dests, l, func(d *nodeproto.XrayDest) uint64 { return uint64(max(d.N, 0)) })

	enc := winEncoder()
	head := enc.EncodeAll(append(ips.appendTo(users.appendTo(nil)), rows...), nil)
	out := binary.AppendUvarint([]byte{winPacked}, uint64(len(head)))
	return enc.EncodeAll(append(outs.appendTo(hosts.appendTo(nil)), dests...), append(out, head...))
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

type winDest struct {
	user, ip, host, out int32
	port, n             int
}

// winData is a window as it is read; the next one takes its place.
type winData struct {
	conns, rejects []winConn
	dests          []winDest
	dropped        int
}

// winReader reads the windows of one question.
type winReader struct {
	users, ips, hosts, outs words
	noDests                 bool // leave out where they went
	win                     winData
	raw                     []byte
	tabs                    [4][]int32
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
	w.conns, w.rejects, w.dests, w.dropped = w.conns[:0], w.rejects[:0], w.dests[:0], 0
	if len(v) > 0 && v[0] == '{' {
		return w, r.readPlain(v)
	}
	if len(v) < 2 || v[0] != winPacked {
		return nil, errWindow
	}
	size, n := binary.Uvarint(v[1:])
	if n <= 0 || size > uint64(len(v)-1-n) {
		return nil, errWindow
	}
	v = v[1+n:]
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
	if r.noDests {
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
	l := append(w.dests, make([]winDest, f.count())...)
	for i := range l {
		l[i].user = f.word(users)
	}
	for i := range l {
		l[i].ip = f.word(ips)
	}
	for i := range l {
		l[i].host = f.word(hosts)
	}
	for i := range l {
		l[i].port = f.num()
	}
	for i := range l {
		l[i].out = f.word(outs)
	}
	for i := range l {
		l[i].n = f.num()
	}
	w.dests = l
	if f.bad {
		return nil, errWindow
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
	for _, d := range p.Dests {
		w.dests = append(w.dests, winDest{user: r.users.id([]byte(d.User)), ip: r.ips.id([]byte(d.IP)), host: r.hosts.id([]byte(d.Host)), out: r.outs.id([]byte(d.Out)), port: d.Port, n: d.N})
	}
	return nil
}
