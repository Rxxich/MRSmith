package nodes

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

func server(host string, addrs ...string) nodeproto.Info {
	return nodeproto.Info{Hostname: host, OS: "Debian 13", Arch: "amd64", CPUs: 4, MemTotal: 8 << 30, Mode: nodeproto.ModeManage, Addrs: addrs}
}

func join(t *testing.T, s *Service, node string, fresh bool, info nodeproto.Info, ip string) *nodeproto.EnrollResponse {
	t.Helper()
	code, _, err := s.CreateCodeFor(node, fresh)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Enroll(code, info, ip)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func feedCharts(t *testing.T, s *Service, now *time.Time, id string, info nodeproto.Info, ip string) {
	t.Helper()
	var ms []nodeproto.Metrics
	for i := 0; i < 12; i++ {
		ms = append(ms, nodeproto.Metrics{At: now.Add(time.Duration(i*10) * time.Second), CPU: 20})
	}
	*now = now.Add(2 * time.Minute)
	if _, err := s.Sync(id, nodeproto.SyncRequest{Info: info, Samples: ms}, ip); err != nil {
		t.Fatal(err)
	}
}

func points(t *testing.T, s *Service, id string) int {
	t.Helper()
	ms, err := s.History(id, RangeHour)
	if err != nil {
		t.Fatal(err)
	}
	return len(ms)
}

func openHist(t *testing.T, s *Service) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "m.db")
	if err := s.OpenHistory(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.CloseHistory() })
	return p
}

// A server whose system was installed anew is the same node, once the old
// agent is silent.
func TestReinstalledServerIsTheSameNode(t *testing.T) {
	s, now := newService(t)
	openHist(t, s)
	var back []Return
	s.OnReturn = func(r Return) { back = append(back, r) }
	info := server("de-1", "203.0.113.5", "10.0.0.2")
	old := join(t, s, "", false, info, "203.0.113.5")
	feedCharts(t, s, now, old.NodeID, info, "203.0.113.5")
	if _, err := s.Rename(old.NodeID, "Франкфурт"); err != nil {
		t.Fatal(err)
	}

	// While it is on line, the same address is another server.
	if res := join(t, s, "", false, info, "203.0.113.5"); res.NodeID == old.NodeID || res.Name != "" {
		t.Fatalf("took the place of a node that is there: %+v", res)
	} else if err := s.Delete(res.NodeID); err != nil {
		t.Fatal(err)
	}

	*now = now.Add(10 * time.Minute)
	info.Hostname, info.OS, info.MemTotal = "debian", "Debian 12", info.MemTotal-100<<20
	res := join(t, s, "", false, info, "203.0.113.5")
	if res.NodeID != old.NodeID || res.Name != "Франкфурт" {
		t.Fatalf("not recognised: %+v", res)
	}
	if _, err := s.Authenticate(old.Token); !errors.Is(err, ErrBadToken) {
		t.Fatal("the old agent must be refused")
	}
	if id, err := s.Authenticate(res.Token); err != nil || id != old.NodeID {
		t.Fatalf("the new agent: %q %v", id, err)
	}
	v, err := s.Get(old.NodeID)
	if err != nil || !v.Online || v.Name != "Франкфурт" || !v.JoinedAt.Equal(*now) || v.Info.OS != "Debian 12" {
		t.Fatalf("view: %+v %v", v, err)
	}
	if n := points(t, s, old.NodeID); n != 12 {
		t.Fatalf("%d points of the charts are left", n)
	}
	if len(back) != 1 || !back[0].Fresh || back[0].Node != old.NodeID {
		t.Fatalf("told: %+v", back)
	}
	if list, _ := s.List(); len(list) != 1 {
		t.Fatalf("%d nodes", len(list))
	}
}

func TestAnotherServerIsANewNode(t *testing.T) {
	base := server("de-1", "203.0.113.5")
	for name, c := range map[string]struct {
		info  nodeproto.Info
		ip    string
		fresh bool
	}{
		"another address":     {info: server("de-1", "203.0.113.6"), ip: "203.0.113.6"},
		"behind the same NAT": {info: server("de-1", "203.0.113.6"), ip: "203.0.113.5"},
		"more memory":         {info: func() nodeproto.Info { i := base; i.MemTotal *= 2; return i }(), ip: "203.0.113.5"},
		"more cores":          {info: func() nodeproto.Info { i := base; i.CPUs = 8; return i }(), ip: "203.0.113.5"},
		"asked for a new one": {info: base, ip: "203.0.113.5", fresh: true},
	} {
		s, now := newService(t)
		old := join(t, s, "", false, base, "203.0.113.5")
		*now = now.Add(time.Hour)
		if res := join(t, s, "", c.fresh, c.info, c.ip); res.NodeID == old.NodeID {
			t.Errorf("%s: taken for the old node", name)
		}
	}
	// Two that fit: the panel does not guess.
	s, now := newService(t)
	a := join(t, s, "", false, base, "203.0.113.5")
	b := join(t, s, "", true, base, "203.0.113.5")
	*now = now.Add(time.Hour)
	if res := join(t, s, "", false, base, "203.0.113.5"); res.NodeID == a.NodeID || res.NodeID == b.NodeID {
		t.Error("guessed between two nodes")
	}
}

// An agent that tells no addresses is known by the one it comes from, unless
// others come from there too.
func TestSameServerByItsAddress(t *testing.T) {
	info := server("de-1")
	n := Node{Info: info, LastIP: "203.0.113.5"}
	for _, c := range []struct {
		ip     string
		shared bool
		want   bool
	}{{"203.0.113.5", false, true}, {"203.0.113.5", true, false}, {"203.0.113.6", false, false}} {
		if got := sameServer(n, info, c.ip, c.shared); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
	n.LastIP = "172.17.0.1"
	if sameServer(n, info, "172.17.0.1", false) {
		t.Error("an address inside of Docker says nothing")
	}
}

func TestCodeForANode(t *testing.T) {
	s, now := newService(t)
	old := join(t, s, "", false, server("de-1", "203.0.113.5"), "203.0.113.5")
	if _, _, err := s.CreateCodeFor(old.NodeID, false); err == nil {
		t.Fatal("a code for the place of a node that is on line")
	}
	*now = now.Add(time.Hour)
	// Another machine altogether, but the admin says it is this node.
	bigger := server("new", "198.51.100.7")
	bigger.CPUs = 16
	if res := join(t, s, old.NodeID, false, bigger, "198.51.100.7"); res.NodeID != old.NodeID {
		t.Fatalf("not put in its place: %+v", res)
	}
	*now = now.Add(time.Hour)
	code, _, err := s.CreateCodeFor(old.NodeID, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(old.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enroll(code, bigger, "198.51.100.7"); err == nil {
		t.Fatal("the place of a node that is gone for good")
	}
	if _, _, err := s.CreateCodeFor(old.NodeID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a code for a node that is not there: %v", err)
	}
}

func TestDeletedNodeIsRemembered(t *testing.T) {
	s, now := newService(t)
	file := openHist(t, s)
	info := server("de-1", "203.0.113.5")
	n := join(t, s, "", false, info, "203.0.113.5")
	feedCharts(t, s, now, n.NodeID, info, "203.0.113.5")
	if err := s.Shelve(n.NodeID, []Placed{{Cert: "c", Target: "nginx"}}); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(); len(list) != 0 {
		t.Fatal("still in the list")
	}
	if _, err := s.Authenticate(n.Token); err == nil {
		t.Fatal("the agent of a deleted node must be refused")
	}
	k := s.Kept()
	if len(k) != 1 || k[0].ID != n.NodeID || k[0].IP != "203.0.113.5" || k[0].Until.Sub(*now) != KeepDeleted {
		t.Fatalf("kept: %+v", k)
	}

	// The panel starts again: the charts of a remembered node stay.
	s.CloseHistory()
	if err := s.OpenHistory(file); err != nil {
		t.Fatal(err)
	}
	var back []Return
	s.OnReturn = func(r Return) { back = append(back, r) }
	if err := s.Restore(n.NodeID); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Authenticate(n.Token); err != nil || id != n.NodeID {
		t.Fatalf("the agent that still runs must be let in: %v", err)
	}
	if got := points(t, s, n.NodeID); got != 12 {
		t.Fatalf("%d points of the charts are back", got)
	}
	if len(back) != 1 || back[0].Fresh || len(back[0].Certs) != 1 || len(s.Kept()) != 0 {
		t.Fatalf("told: %+v, kept: %+v", back, s.Kept())
	}
	if err := s.Restore(n.NodeID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("restored twice: %v", err)
	}

	// Deleted again, then the same server joins.
	if err := s.Shelve(n.NodeID, nil); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * 24 * time.Hour)
	res := join(t, s, "", false, info, "203.0.113.5")
	if res.NodeID != n.NodeID || len(s.Kept()) != 0 {
		t.Fatalf("a deleted server not recognised: %+v", res)
	}
	if v, err := s.Get(n.NodeID); err != nil || !v.Online {
		t.Fatalf("%+v %v", v, err)
	}

	// And its time runs out.
	if err := s.Shelve(n.NodeID, nil); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(KeepDeleted - time.Minute)
	if len(s.Expired()) != 0 {
		t.Fatal("too early")
	}
	*now = now.Add(time.Minute)
	if x := s.Expired(); len(x) != 1 || x[0] != n.NodeID {
		t.Fatalf("expired: %v", x)
	}
	if err := s.Erase(n.NodeID); err != nil {
		t.Fatal(err)
	}
	if s.db.Count(store.NodesKept) != 0 || s.db.Count(store.Nodes) != 0 {
		t.Fatal("something is left")
	}
	if res := join(t, s, "", false, info, "203.0.113.5"); res.NodeID == n.NodeID {
		t.Fatal("came back after it was erased")
	}
}
