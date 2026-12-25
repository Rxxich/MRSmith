package nodes

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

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

func unpackPoint(v []byte, m *nodeproto.Metrics) error { return unpackInto(v, m) }

// unpackBrief reads only what the page with all nodes adds up: over a year
// that is a hundred thousand points.
func unpackBrief(v []byte, m *nodeproto.Metrics) error {
	var b struct {
		At       time.Time          `json:"at"`
		CPU      float64            `json:"cpu"`
		RxBps    float64            `json:"rxBps"`
		TxBps    float64            `json:"txBps"`
		TCPEstab uint64             `json:"tcpEstab"`
		Guard    map[string]float64 `json:"guard"`
		Secs     int                `json:"secs"`
	}
	if err := unpackInto(v, &b); err != nil {
		return err
	}
	*m = nodeproto.Metrics{At: b.At, CPU: b.CPU, RxBps: b.RxBps, TxBps: b.TxBps, TCPEstab: b.TCPEstab, Guard: b.Guard, Secs: b.Secs}
	return nil
}

func unpackInto(v []byte, m any) error {
	if len(v) == 0 {
		return errPoint
	}
	if v[0] != packDict {
		return json.Unmarshal(v, m)
	}
	r := unpackers.Get().(io.ReadCloser)
	defer unpackers.Put(r)
	if err := r.(flate.Resetter).Reset(bytes.NewReader(v[1:]), []byte(packWords)); err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(r, 64<<10))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, m)
}
