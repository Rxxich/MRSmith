package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/notify"
	"mrsmith/internal/prefs"
	"mrsmith/internal/store"
)

type noticeRun struct {
	t   *testing.T
	n   *notices
	now time.Time
	in  noticeInput
	off map[string]bool
}

func newNoticeRun(t *testing.T) *noticeRun {
	r := &noticeRun{t: t, n: &notices{}, now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC), off: map[string]bool{}}
	r.in = noticeInput{away: map[string]bool{}, gone: func(string, string) bool { return false }, tells: func(e string) bool { return !r.off[e] }}
	return r
}

// run looks at the panel every half a minute for d and returns what was told.
func (r *noticeRun) run(d time.Duration, items ...attentionItem) []notify.State {
	var out []notify.State
	r.in.items = items
	for end := r.now.Add(d); r.now.Before(end); {
		r.now = r.now.Add(noticesTick)
		got, _ := r.n.step(r.now, r.in)
		out = append(out, got...)
	}
	return out
}

func kinds(list []notify.State) string {
	var out []string
	for _, s := range list {
		k := s.Kind + " " + s.Name
		if s.Fixed {
			k += " fixed"
		}
		out = append(out, k)
	}
	return strings.Join(out, ", ")
}

func (r *noticeRun) want(what string, got []notify.State, want string) {
	r.t.Helper()
	if k := kinds(got); k != want {
		r.t.Errorf("%s: told %q, want %q", what, k, want)
	}
}

func TestNotices(t *testing.T) {
	r := newNoticeRun(t)
	old := attentionItem{Kind: "disk", Level: levelWarn, Ref: "a", Name: "A", N: 86}
	r.want("what was there before", r.run(10*time.Minute, old), "")

	lost := attentionItem{Kind: "offline", Level: levelBad, Ref: "b", Name: "B", Since: r.now.Add(-time.Minute)}
	r.want("a short break", r.run(time.Minute, old, lost), "")
	r.want("over before it was told", r.run(time.Minute, old), "")
	lost.Since = r.now
	got := r.run(10*time.Minute, old, lost)
	r.want("a lost node", got, "offline B")
	if len(got) == 1 && (got[0].For < 90*time.Second || got[0].For > 3*time.Minute) {
		t.Errorf("lost for %s", got[0].For)
	}
	got = r.run(10*time.Minute, old)
	r.want("back", got, "offline B fixed")
	if len(got) == 1 && (got[0].For < 9*time.Minute || got[0].For > 12*time.Minute) {
		t.Errorf("was lost for %s", got[0].For)
	}

	old.Level, old.N = levelBad, 94
	r.want("it got worse", r.run(10*time.Minute, old), "disk A")
	old.Level = levelWarn
	r.want("a little better", r.run(10*time.Minute, old), "")
	old.Level = levelBad
	r.want("and worse again", r.run(10*time.Minute, old), "")

	r.off["remnanode"] = true
	rn := attentionItem{Kind: "remnanode", Level: levelBad, Ref: "c", Name: "C"}
	r.want("switched off", r.run(10*time.Minute, old, rn), "")
	r.off["remnanode"] = false
	r.want("an old one after switching on", r.run(10*time.Minute, old, rn), "")
	r.want("over, but never told", r.run(10*time.Minute, old), "")
	r.want("a new one", r.run(10*time.Minute, old, rn), "remnanode C")
	// A lost node says nothing about what is inside it.
	r.in.away["c"] = true
	lost = attentionItem{Kind: "offline", Level: levelBad, Ref: "c", Name: "C", Since: r.now}
	r.want("lost with Remnanode down", r.run(10*time.Minute, old, lost), "offline C")
	r.in.away = map[string]bool{}
	r.want("back with Remnanode down", r.run(10*time.Minute, old, rn), "offline C fixed")

	rn.Later = r.now.Add(time.Hour)
	r.want("put off", r.run(30*time.Minute, old, rn), "")
	r.in.gone = func(_, ref string) bool { return ref == "c" }
	r.want("the node is deleted", r.run(10*time.Minute, old), "")
}

func TestNoticesAfterRestart(t *testing.T) {
	r := newNoticeRun(t)
	r.run(10 * time.Minute)
	lost := attentionItem{Kind: "offline", Level: levelBad, Ref: "a", Name: "A", Since: r.now}
	r.want("lost", r.run(10*time.Minute, lost), "offline A")

	raw, _ := json.Marshal(r.n.noticeState)
	next := &notices{}
	if err := json.Unmarshal(raw, &next.noticeState); err != nil {
		t.Fatal(err)
	}
	r.n = next
	r.in.away["a"] = true // waited for
	r.want("the panel has restarted", r.run(2*time.Minute), "")
	r.want("still lost", r.run(10*time.Minute, lost), "")
	r.in.away = map[string]bool{}
	r.want("back", r.run(3*time.Minute), "offline A fixed")

	// The machine slept: everyone looks lost for a moment.
	lost.Since = r.now
	r.now = r.now.Add(3 * time.Hour)
	r.want("after a sleep", r.run(time.Minute, lost), "")
	r.want("they are back", r.run(5*time.Minute), "")
}

func TestNoticesClientBans(t *testing.T) {
	r := newNoticeRun(t)
	r.run(10 * time.Minute)
	ban := attentionItem{Kind: "clientban", Level: levelWarn, Ref: "a", Name: "A", Bans: []attentionBan{{IP: "1.1.1.1", User: "7"}, {IP: "2.2.2.2", User: "8", Lifting: true}}}
	got := r.run(5*time.Minute, ban)
	r.want("a ban", got, "clientban A")
	if len(got) != 1 || len(got[0].Bans) != 1 || got[0].Bans[0].IP != "1.1.1.1" {
		t.Fatalf("%+v", got)
	}
	ban.Bans = append(ban.Bans, attentionBan{IP: "3.3.3.3"}, attentionBan{IP: "4.4.4.4"})
	if got = r.run(5*time.Minute, ban); len(got) != 1 || len(got[0].Bans) != 2 {
		t.Fatalf("only the new ones: %+v", got)
	}
}

func TestNoticesClientBlocks(t *testing.T) {
	r := newNoticeRun(t)
	r.run(10 * time.Minute)
	it := attentionItem{Kind: "clientlist", Level: levelWarn, Blocks: []attentionBlock{{IP: "1.1.1.1", User: "7", Lists: []string{"Gov"}, Nodes: []string{"A", "B"}}}}
	got := r.run(5*time.Minute, it)
	if len(got) != 1 || len(got[0].Bans) != 1 || got[0].Bans[0].Where != "Gov; A, B" {
		t.Fatalf("a client in a list: %+v", got)
	}
	// The node forgets a hit after a day; a client that comes back within
	// one is no news.
	r.want("gone", r.run(3*time.Hour), "")
	r.want("the same again", r.run(5*time.Minute, it), "")
	it.Blocks = append(it.Blocks, attentionBlock{IP: "2.2.2.2"})
	if got = r.run(5*time.Minute, it); len(got) != 1 || len(got[0].Bans) != 1 || got[0].Bans[0].IP != "2.2.2.2" {
		t.Fatalf("only the new one: %+v", got)
	}
}

// Every kind has words of its own, and names do not break the markup.
func TestStateMessage(t *testing.T) {
	for kind, rule := range noticeRules {
		for _, fixed := range []bool{false, true} {
			if fixed && !rule.fixed {
				continue
			}
			msg := notify.StateMessage([]notify.State{{Kind: kind, Name: "A<b", Fixed: fixed, For: 5 * time.Minute, N: 3, Text: "x<y", Bans: []notify.Ban{{IP: "1.1.1.1"}}}})
			if strings.Contains(msg, "A<b") || strings.Contains(msg, "x<y") || strings.Contains(msg, "</b>: "+kind) {
				t.Errorf("%s: %s", kind, msg)
			}
		}
	}
	msg := notify.StateMessage([]notify.State{{Kind: "offline", Name: "A"}, {Kind: "disk", Name: "C", N: 95, Bad: true}, {Kind: "offline", Name: "B"}})
	if want := "<b>Не отвечают 2 ноды</b>: A, B.\n\n<b>C</b>: диск занят на 95%, место вот-вот закончится."; msg != want {
		t.Errorf("got %s", msg)
	}
}

func TestNoticeSwitches(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	get := func() map[string]bool {
		_, b := e.do("GET", "/api/integrations", nil, nil)
		var v struct{ Notices map[string]bool }
		json.Unmarshal(b, &v)
		return v.Notices
	}
	if n := get(); !n["offline"] || !n["attack"] || !n["login"] || n["errors"] || n["packages"] {
		t.Errorf("defaults: %v", n)
	}
	// The switches of an older panel go on working until touched.
	if err := e.app.db.Put(store.Meta, "prefs", map[string]any{"notifyErrors": true, "attacksOff": true}); err != nil {
		t.Fatal(err)
	}
	if n := get(); !n["errors"] || n["attack"] {
		t.Errorf("of an older panel: %v", n)
	}
	if r, b := e.do("PUT", "/api/integrations/telegram/notices", map[string]any{"kind": "attack", "enabled": true}, nil); r.StatusCode != 200 {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	e.do("PUT", "/api/integrations/telegram/notices", map[string]any{"kind": "offline", "enabled": false}, nil)
	if n := get(); !n["errors"] || !n["attack"] || n["offline"] {
		t.Errorf("after a change: %v", n)
	}
	if r, _ := e.do("PUT", "/api/integrations/telegram/notices", map[string]any{"kind": "weather", "enabled": true}, nil); r.StatusCode != 400 {
		t.Errorf("an unknown event: %d", r.StatusCode)
	}
	// A look at an empty panel must not fail.
	if in, err := e.app.lookForNotices(time.Now()); err != nil || in.gone("disk", "x") != true {
		t.Errorf("look: %v", err)
	}
}

func TestSpareProxySwitch(t *testing.T) {
	e := newEnv(t, "/")
	get := func() (v struct{ SpareOn bool }) {
		_, b := e.do("GET", "/api/integrations", nil, nil)
		json.Unmarshal(b, &v)
		return v
	}
	if r, _ := e.do("PUT", "/api/integrations/spare-proxy", map[string]any{"enabled": false}, nil); r.StatusCode != 401 {
		t.Fatalf("without signing in: %d", r.StatusCode)
	}
	e.login("/")
	if get().SpareOn {
		t.Fatal("on by default")
	}
	for _, on := range []bool{true, false} {
		if r, b := e.do("PUT", "/api/integrations/spare-proxy", map[string]any{"enabled": on}, nil); r.StatusCode != 200 {
			t.Fatalf("%d %s", r.StatusCode, b)
		}
		if get().SpareOn != on || prefs.Load(e.app.db).SpareProxy != on {
			t.Fatalf("set to %v, got %+v", on, get())
		}
	}
}

// The whole way: a node with a full disk, and a sign-in, come out as messages.
func TestNoticesReachTelegram(t *testing.T) {
	e := newEnv(t, "/")
	var sent []string
	e.app.tell = func(html string) { sent = append(sent, html) }
	e.login("/")
	if len(sent) != 1 || !strings.Contains(sent[0], "Вход в панель с нового адреса") || !strings.Contains(sent[0], "<code>127.0.0.1</code>") {
		t.Fatalf("sign-in: %q", sent)
	}
	e.login("/")
	if len(sent) != 1 {
		t.Fatalf("the same address again: %q", sent)
	}

	_, b := e.do("POST", "/api/nodes/codes", nil, nil)
	var code struct{ Code string }
	json.Unmarshal(b, &code)
	info := nodeproto.Info{Hostname: "one", Remnanode: &nodeproto.RemnanodeStatus{Installed: true, State: "exited"}}
	_, b = e.agentDo("/agent/v1/enroll", "", nodeproto.EnrollRequest{Code: code.Code, Info: info})
	var node struct{ NodeID, Token string }
	json.Unmarshal(b, &node)
	e.agentDo(nodeproto.PathSync, node.Token, nodeproto.SyncRequest{Info: info, Samples: []nodeproto.Metrics{{At: time.Now(), DiskUsed: 95, DiskTotal: 100}}})

	now := time.Now().UTC()
	n := &notices{noticeState: noticeState{Began: now.Add(-time.Hour)}}
	sent = nil
	for i := range 8 {
		e.app.tellNews(n, now.Add(time.Duration(i)*noticesTick))
	}
	all := strings.Join(sent, "\n")
	if len(sent) != 1 || !strings.Contains(all, "диск занят на 95%") || !strings.Contains(all, "Remnanode не работает") {
		t.Fatalf("news: %q", sent)
	}
	if next := (&notices{}); e.app.db.Get(store.Meta, noticesKey, &next.noticeState) != nil || len(next.Told) != 2 {
		t.Errorf("not written down: %+v", next.noticeState)
	}
}
