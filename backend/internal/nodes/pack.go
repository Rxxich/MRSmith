package nodes

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"

	"mrsmith/internal/nodeproto"
)

// A point in the file of the charts is packPlain JSON (it starts with "{",
// all there was before 1.2.0) or the byte packDict and the same JSON
// squeezed with packWords. The words of a dictionary must never change: a
// better one gets a byte of its own.
const packDict = 1

// packWords is what the points have in common: the names of the figures in
// the order they are written.
const packWords = `"iowait":0.05,"irq":0.02,"steal":0.01},"cores":[],"nice":0.` +
	`"guard":{"c_synflood":0,"c_scan":0.1,"c_bl_gov":0,"c_bl_":0,"c_udpflood":0,"c_invalid":0,"c_icmp":0},"http":{"req":0.1,"conns":1},` +
	`{"at":"2026-01-01T00:00:00Z","cpu":0.1,"load":[0.1,0.1,0.1],"memUsed":1000000000,"memTotal":4000000000,"swapUsed":0,"swapTotal":0,` +
	`"diskUsed":10000000000,"diskTotal":40000000000,"rxBps":1000000.01,"txBps":1000000.01,"rxPps":1000.1,"txPps":1000.1,` +
	`"conntrack":1000,"conntrackMax":262144,"tcpEstab":100,"synCookies":0,"listenDrops":0,"newConns":1.1,"udpIn":1.1,"udpClosed":0.1,` +
	`"cpuParts":{"user":1.1,"system":1.1,"iowait":0.1,"irq":0.1,"steal":0.1},"cores":[1.1,1.1],"memCache":1000000000,"diskRead":1000.1,"diskWrite":100000.1,` +
	`"ifaces":{"eth0":{"rx":1000000.01,"tx":1000000.01}},"secs":3600}`

var errPoint = errors.New("точка графика не читается")

var packers = sync.Pool{New: func() any {
	w, err := flate.NewWriterDict(io.Discard, flate.BestCompression, []byte(packWords))
	if err != nil {
		panic(err) // only for a wrong level
	}
	return w
}}

var unpackers = sync.Pool{New: func() any { return flate.NewReaderDict(bytes.NewReader(nil), []byte(packWords)) }}

func packPoint(m nodeproto.Metrics) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return squeeze(raw)
}

func squeeze(raw []byte) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte(packDict)
	w := packers.Get().(*flate.Writer)
	defer packers.Put(w)
	w.Reset(&b)
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// unpackBrief reads only what the page with all nodes adds up: over a year
// that is hundreds of thousands of points.
func unpackBrief(v []byte, b *brief) error {
	buf := texts.Get().(*bytes.Buffer)
	defer texts.Put(buf)
	raw, err := unsqueeze(v, buf)
	if err != nil {
		return err
	}
	if b.read(raw) {
		return nil
	}
	var m nodeproto.Metrics
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	*b = briefOf(&m)
	return nil
}

// read goes over the JSON of a point and stops for the few figures it wants:
// json.Unmarshal takes ten times as long. false: it looks different from
// what json.Marshal makes of nodeproto.Metrics.
func (b *brief) read(raw []byte) bool {
	*b = brief{}
	return members(raw, func(key, val []byte) bool {
		var err error
		num := func(to *float64) { *to, err = strconv.ParseFloat(string(val), 64) }
		switch string(key) {
		case "at":
			if len(val) < 2 || val[0] != '"' {
				return false
			}
			err = b.at.UnmarshalText(val[1 : len(val)-1])
		case "cpu":
			num(&b.cpu)
		case "rxBps":
			num(&b.rx)
		case "txBps":
			num(&b.tx)
		case "tcpEstab":
			num(&b.conns)
		case "secs":
			b.secs, err = strconv.Atoi(string(val))
		case "guard":
			return members(val, func(_, val []byte) bool {
				var v float64
				v, err = strconv.ParseFloat(string(val), 64)
				b.dropped += v
				return err == nil
			})
		}
		return err == nil
	}) && !b.at.IsZero()
}

// members calls fn for each member of a JSON object without spaces and
// escapes. false: it is not one, or fn said so.
func members(raw []byte, fn func(key, val []byte) bool) bool {
	if len(raw) < 2 || raw[0] != '{' {
		return false
	}
	if raw[1] == '}' {
		return len(raw) == 2
	}
	for i := 1; ; i++ {
		key := word(raw, i)
		i += len(key)
		if len(key) < 2 || i >= len(raw) || raw[i] != ':' {
			return false
		}
		start, depth := i+1, 0
	value:
		for i++; i < len(raw); i++ {
			switch raw[i] {
			case '"':
				w := word(raw, i)
				if w == nil {
					return false
				}
				i += len(w) - 1
			case '{', '[':
				depth++
			case ',':
				if depth == 0 {
					break value
				}
			case '}', ']':
				if depth == 0 {
					break value
				}
				depth--
			}
		}
		if i >= len(raw) || !fn(key[1:len(key)-1], raw[start:i]) {
			return false
		}
		if raw[i] != ',' {
			return raw[i] == '}' && i == len(raw)-1
		}
	}
}

// word is the string that begins there, with its quotes (nil: none, or one
// with escapes).
func word(raw []byte, i int) []byte {
	if i >= len(raw) || raw[i] != '"' {
		return nil
	}
	end := bytes.IndexByte(raw[i+1:], '"')
	if end < 0 || bytes.IndexByte(raw[i+1:i+1+end], '\\') >= 0 {
		return nil
	}
	return raw[i : i+end+2]
}

var texts = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func unpackPoint(v []byte, m *nodeproto.Metrics) error {
	buf := texts.Get().(*bytes.Buffer)
	defer texts.Put(buf)
	raw, err := unsqueeze(v, buf)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, m)
}

// unsqueeze returns the JSON of a point; it may use buf for it.
func unsqueeze(v []byte, buf *bytes.Buffer) ([]byte, error) {
	if len(v) == 0 {
		return nil, errPoint
	}
	if v[0] != packDict {
		return v, nil
	}
	r := unpackers.Get().(io.ReadCloser)
	defer unpackers.Put(r)
	if err := r.(flate.Resetter).Reset(bytes.NewReader(v[1:]), []byte(packWords)); err != nil {
		return nil, err
	}
	buf.Reset()
	if _, err := buf.ReadFrom(io.LimitReader(r, 64<<10)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
