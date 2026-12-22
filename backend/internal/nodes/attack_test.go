package nodes

import (
	"slices"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// calm is a node that proxies: as much out as in.
func calm(at time.Time) nodeproto.Metrics {
	return nodeproto.Metrics{At: at, CPU: 5, RxBps: 4e6, TxBps: 4e6, RxPps: 4000, TxPps: 4000, NewConns: 20, UDPIn: 50, UDPClosed: 1,
		Conntrack: 2000, ConntrackMax: 100000, Guard: map[string]float64{"c_scan": 2, "c_invalid": 3}, HTTP: &nodeproto.HTTPStats{Req: 5}}
}

type feed struct {
	w     watch
	at    time.Time
	began []Attack
	ended []Attack
}

func (f *feed) run(d time.Duration, busy bool, change func(*nodeproto.Metrics)) {
	for end := f.at.Add(d); f.at.Before(end); {
		f.at = f.at.Add(10 * time.Second)
		m := calm(f.at)
		if change != nil {
			change(&m)
		}
		b, e := f.w.add(m, busy, 125e6/8)
		if b != nil {
			f.began = append(f.began, *b.copy())
		}
		if e != nil {
			f.ended = append(f.ended, *e)
		}
	}
}

func newFeed() *feed {
	f := &feed{at: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)}
	f.run(20*time.Minute, false, nil)
	return f
}

func TestAttackKinds(t *testing.T) {
	for kind, change := range map[string]func(*nodeproto.Metrics){
		AttackSYN:     func(m *nodeproto.Metrics) { m.SynCookies = 5000 },
		AttackUDP:     func(m *nodeproto.Metrics) { m.UDPClosed = 20000 },
		AttackJunk:    func(m *nodeproto.Metrics) { m.Guard["c_stray"] = 9000 },
		AttackICMP:    func(m *nodeproto.Metrics) { m.Guard["c_icmp"] = 900 },
		AttackConns:   func(m *nodeproto.Metrics) { m.NewConns = 900 },
		AttackHTTP:    func(m *nodeproto.Metrics) { m.HTTP.Req = 2000 },
		AttackBlocked: func(m *nodeproto.Metrics) { m.Guard["c_bl_gov"] = 3000 },
		AttackTraffic: func(m *nodeproto.Metrics) { m.RxBps = 40e6 },
	} {
		f := newFeed()
		if len(f.began) != 0 {
			t.Fatalf("%s: an attack out of nothing: %+v", kind, f.began)
		}
		start := f.at
		f.run(3*time.Minute, false, change)
		if len(f.began) != 1 || !slices.Equal(f.began[0].Kinds, []string{kind}) || !f.began[0].Start.Equal(start.Add(10*time.Second)) {
			t.Errorf("%s: began %+v", kind, f.began)
			continue
		}
		last := f.at
		f.run(3*time.Minute, false, nil)
		if len(f.ended) != 1 || !f.ended[0].End.Equal(last) {
			t.Errorf("%s: ended %+v, want at %s", kind, f.ended, last)
		}
	}
}

func TestAttackNot(t *testing.T) {
	for name, c := range map[string]struct {
		d      time.Duration
		busy   bool
		change func(*nodeproto.Metrics)
	}{
		"clients come back after a restart": {20 * time.Second, false, func(m *nodeproto.Metrics) { m.NewConns = 2000 }},
		"a speed test of the panel":         {2 * time.Minute, true, func(m *nodeproto.Metrics) { m.RxBps = 100e6; m.NewConns = 500 }},
		"clients download":                  {10 * time.Minute, false, func(m *nodeproto.Metrics) { m.RxBps, m.TxBps = 100e6, 98e6 }},
		"one odd sample":                    {10 * time.Second, false, func(m *nodeproto.Metrics) { m.SynCookies = 9000 }},
		"usual scans":                       {10 * time.Minute, false, func(m *nodeproto.Metrics) { m.Guard["c_scan"] = 90 }},
	} {
		f := newFeed()
		f.run(c.d, c.busy, c.change)
		f.run(2*time.Minute, false, nil)
		if len(f.began) != 0 {
			t.Errorf("%s: %+v", name, f.began)
		}
	}
	// A node that is always busy: its usual is not an attack.
	f := &feed{at: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)}
	f.run(30*time.Minute, false, func(m *nodeproto.Metrics) { m.NewConns = 250 })
	f.run(10*time.Minute, false, func(m *nodeproto.Metrics) { m.NewConns = 700 })
	if len(f.began) != 0 {
		t.Errorf("a busy node: %+v", f.began)
	}
}

func TestAttackFigures(t *testing.T) {
	f := newFeed()
	f.run(time.Minute, false, func(m *nodeproto.Metrics) {
		m.SynCookies, m.RxPps, m.RxBps, m.Conntrack = 5000, 90000, 15e6, 98700
	})
	f.run(time.Minute, false, func(m *nodeproto.Metrics) { m.UDPClosed, m.Guard["c_udpflood"] = 8000, 30000 })
	a := f.w.cur
	if a == nil || !slices.Equal(a.Kinds, []string{AttackSYN, AttackUDP}) || a.RxPps != 90000 || a.Dropped != 30005 || a.Conntrack != 98.7 || !a.Full {
		t.Fatalf("%+v", a)
	}
}

func TestAttackSaved(t *testing.T) {
	s, now := newService(t)
	var notices []AttackNotice
	s.OnAttack = func(n AttackNotice) { notices = append(notices, n) }
	code, _, err := s.CreateCode()
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Enroll(code, nodeproto.Info{Hostname: "n1", Mode: nodeproto.ModeObserve}, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	send := func(d time.Duration, change func(*nodeproto.Metrics)) {
		for end := now.Add(d); now.Before(end); {
			*now = now.Add(10 * time.Second)
			m := calm(*now)
			if change != nil {
				change(&m)
			}
			if _, err := s.Sync(r.NodeID, nodeproto.SyncRequest{Info: nodeproto.Info{Hostname: "n1", Mode: nodeproto.ModeObserve}, Samples: []nodeproto.Metrics{m}}, "203.0.113.5"); err != nil {
				t.Fatal(err)
			}
		}
	}
	flood := func(m *nodeproto.Metrics) { m.SynCookies, m.RxPps = 5000, 70000 }
	send(15*time.Minute, nil)
	send(time.Minute, flood)
	v, _ := s.Get(r.NodeID)
	list, _ := s.Attacks(r.NodeID)
	if v.Attack == nil || len(list) != 1 || !list[0].End.IsZero() || len(notices) != 1 || notices[0].Name != "n1" {
		t.Fatalf("view %+v, list %+v, notices %+v", v.Attack, list, notices)
	}

	// The panel restarts during the attack: it is the same attack after.
	s2, err := New(s.db, s.box, s.log)
	if err != nil {
		t.Fatal(err)
	}
	s2.now, s2.OnAttack = s.now, s.OnAttack
	s = s2
	send(2*time.Minute, flood)
	send(2*time.Minute, nil)
	list, _ = s.Attacks(r.NodeID)
	if len(list) != 1 || list[0].End.IsZero() || len(notices) != 2 || notices[1].Attack.End.IsZero() {
		t.Fatalf("after the restart: list %+v, notices %+v", list, notices)
	}
	if v, _ := s.Get(r.NodeID); v.Attack != nil {
		t.Fatalf("still going: %+v", v.Attack)
	}
	if err := s.Delete(r.NodeID); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.savedAttacks(r.NodeID); len(l) != 0 {
		t.Fatalf("left after the node: %+v", l)
	}
}
