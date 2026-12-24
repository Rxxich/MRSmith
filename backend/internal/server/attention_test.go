package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestAttention(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	_, b := e.do("POST", "/api/nodes/codes", nil, nil)
	var code struct{ Code string }
	json.Unmarshal(b, &code)
	info := nodeproto.Info{Hostname: "one", Agent: "0.0.1", Packages: &nodeproto.PackagesStatus{Total: 9, Security: 2}}
	res, b := e.agentDo("/agent/v1/enroll", "", nodeproto.EnrollRequest{Code: code.Code, Info: info})
	if res.StatusCode != 200 {
		t.Fatalf("enroll: %d %s", res.StatusCode, b)
	}
	var node struct{ NodeID, Token string }
	json.Unmarshal(b, &node)
	if res, b := e.agentDo(nodeproto.PathSync, node.Token, nodeproto.SyncRequest{Info: info, Samples: []nodeproto.Metrics{{At: time.Now(), DiskUsed: 95, DiskTotal: 100, RxBps: 7}}}); res.StatusCode != 200 {
		t.Fatalf("sync: %d %s", res.StatusCode, b)
	}

	type page struct {
		Items []attentionItem
		Now   attentionNow
	}
	get := func() (page, map[string]attentionItem) {
		t.Helper()
		r, b := e.do("GET", "/api/attention", nil, nil)
		if r.StatusCode != 200 {
			t.Fatalf("attention: %d %s", r.StatusCode, b)
		}
		var p page
		json.Unmarshal(b, &p)
		by := map[string]attentionItem{}
		for _, it := range p.Items {
			by[it.Kind] = it
		}
		return p, by
	}
	p, by := get()
	if d := by["disk"]; d.Level != levelBad || d.N != 95 || !strings.HasPrefix(d.ID, "disk:") {
		t.Errorf("disk: %+v", d)
	}
	if k := by["packages"]; k.Level != levelWarn || k.N != 2 || k.M != 9 {
		t.Errorf("packages: %+v", k)
	}
	if p.Items[0].Level != levelBad {
		t.Errorf("the urgent one is not first: %+v", p.Items)
	}
	if p.Now.Nodes != 1 || p.Now.Online != 1 || p.Now.Rx != 7 {
		t.Errorf("now: %+v", p.Now)
	}

	// put off, and back again
	if r, b := e.do("PUT", "/api/attention/later", map[string]any{"id": by["disk"].ID, "level": "bad", "hours": 24}, nil); r.StatusCode != 204 {
		t.Fatalf("later: %d %s", r.StatusCode, b)
	}
	if _, by = get(); by["disk"].Later.IsZero() || !by["packages"].Later.IsZero() {
		t.Errorf("put off: disk %v, packages %v", by["disk"].Later, by["packages"].Later)
	}
	e.do("PUT", "/api/attention/later", map[string]any{"id": by["disk"].ID, "level": "bad", "hours": 0}, nil)
	if _, by = get(); !by["disk"].Later.IsZero() {
		t.Error("still put off")
	}

	// something put off as a small thing comes back once it is a big one
	e.do("PUT", "/api/attention/later", map[string]any{"id": by["disk"].ID, "level": "warn", "hours": 24}, nil)
	if _, by = get(); !by["disk"].Later.IsZero() {
		t.Error("got worse, but stays put off")
	}

	if r, b := e.do("GET", fmt.Sprintf("/api/nodes/fleet?from=%d&to=%d", time.Now().Add(-24*time.Hour).UnixMilli(), time.Now().UnixMilli()), nil, nil); r.StatusCode != 200 || !strings.Contains(string(b), `"step":300`) {
		t.Errorf("fleet: %d %s", r.StatusCode, b)
	}
}
