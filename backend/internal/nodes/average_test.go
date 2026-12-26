package nodes

import (
	"path/filepath"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// A minute average keeps the details the charts open: CPU parts, cores,
// cache, disk and interfaces; samples of older agents leave them out.
func TestAverageDetails(t *testing.T) {
	a := Average([]nodeproto.Metrics{
		{CPUParts: &nodeproto.CPUParts{User: 10, System: 4}, Cores: []float64{20, 0}, MemCache: 100, DiskRead: 10,
			Ifaces: map[string]nodeproto.IfaceRate{"eth0": {Rx: 100, Tx: 50}}},
		{CPUParts: &nodeproto.CPUParts{User: 20, System: 2}, Cores: []float64{40, 10}, MemCache: 300, DiskRead: 30,
			Ifaces: map[string]nodeproto.IfaceRate{"eth0": {Rx: 300, Tx: 150}}},
		{}, // an older agent
	})
	if a.CPUParts == nil || a.CPUParts.User != 15 || a.CPUParts.System != 3 {
		t.Fatalf("parts: %+v", a.CPUParts)
	}
	if len(a.Cores) != 2 || a.Cores[0] != 30 || a.Cores[1] != 5 {
		t.Fatalf("cores: %v", a.Cores)
	}
	if a.MemCache != 133 || a.DiskRead != 13 || a.Ifaces["eth0"].Rx != 133 {
		t.Fatalf("gauges over all samples: cache %d, read %v, ifaces %v", a.MemCache, a.DiskRead, a.Ifaces)
	}
	if b := Average([]nodeproto.Metrics{{}, {}}); b.CPUParts != nil || b.Cores != nil || b.Ifaces != nil {
		t.Fatalf("old agents get no details: %+v", b)
	}
}

// A surge of five minutes stays visible on the charts of a month, and the
// kernel is sized by it.
func TestPeaksStay(t *testing.T) {
	s, now := newService(t)
	if err := s.OpenHistory(filepath.Join(t.TempDir(), "h.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.CloseHistory() })
	code, _, _ := s.CreateCode()
	res, err := s.Enroll(code, nodeproto.Info{Hostname: "h", Mode: "manage"}, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	begin := now.Truncate(time.Hour).Add(time.Hour)
	for *now = begin; now.Before(begin.Add(4 * time.Hour)); *now = now.Add(time.Minute) {
		var ms []nodeproto.Metrics
		for k := range 6 {
			m := nodeproto.Metrics{At: now.Add(time.Duration(k) * 10 * time.Second), CPU: 5, Conntrack: 2000, RxBps: 1000,
				Guard: map[string]float64{"c_synflood": 1, "c_bl_gov": 2}, Peak: &nodeproto.Peak{CPU: 99}} // an agent has no say in it
			if d := m.At.Sub(begin); d >= 70*time.Minute && d < 75*time.Minute {
				m.CPU, m.Conntrack, m.RxBps, m.Guard["c_synflood"] = 90, 60000, 5e6, 700
			}
			ms = append(ms, m)
		}
		if _, err := s.Sync(res.NodeID, nodeproto.SyncRequest{Samples: ms, Info: nodeproto.Info{Hostname: "h", Mode: "manage"}}, "203.0.113.5"); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.conntrackPeak(res.NodeID); n != 60000 {
		t.Fatalf("the most connections: %d", n)
	}
	for _, days := range []int{1, 7, 30} {
		list, _, err := s.Window(res.NodeID, now.Add(-time.Duration(days)*24*time.Hour), *now)
		if err != nil {
			t.Fatal(err)
		}
		var top nodeproto.Peak
		calm := 0
		for i := range list {
			p := peakOf(&list[i])
			top.CPU, top.RxBps, top.Guard, top.Lists = max(top.CPU, p.CPU), max(top.RxBps, p.RxBps), max(top.Guard, p.Guard), max(top.Lists, p.Lists)
			if list[i].Peak == nil {
				calm++
			}
		}
		if top.CPU != 90 || top.RxBps != 5e6 || top.Guard != 700 || top.Lists != 2 {
			t.Fatalf("%d days: %+v", days, top)
		}
		if calm == 0 {
			t.Fatalf("%d days: a peak on every point of a calm node", days)
		}
	}
}
