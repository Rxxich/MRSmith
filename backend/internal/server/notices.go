package server

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/notify"
	"mrsmith/internal/prefs"
	"mrsmith/internal/store"
)

// Notices in Telegram are made of the same list as «Внимание»: what stands
// there long enough is told once, and once more when it is over. Attacks,
// rule sets and certificates tell of themselves where they happen.

const (
	noticesKey  = "notices"
	noticesTick = 30 * time.Second
	// noticesQuiet: what was wrong before the panel learnt to tell is not news.
	noticesQuiet = 5 * time.Minute
)

// noticeRule says how to tell about a kind of trouble.
type noticeRule struct {
	event string        // its switch
	grace time.Duration // how long it lasts before it is told
	calm  time.Duration // how long it is gone before it is over
	fixed bool          // tell that it is over
}

var noticeRules = map[string]noticeRule{
	// The link is called lost after a minute and a half: three in all.
	"offline":   {prefs.TellOffline, 90 * time.Second, 90 * time.Second, true},
	"remnanode": {prefs.TellRemnanode, 2 * time.Minute, time.Minute, true},
	"disk":      {prefs.TellSpace, 2 * time.Minute, 6 * time.Hour, false},
	"memory":    {prefs.TellSpace, 10 * time.Minute, 6 * time.Hour, false},
	"guard":     {prefs.TellProtect, 5 * time.Minute, 5 * time.Minute, true},
	"crowdsec":  {prefs.TellProtect, 5 * time.Minute, 5 * time.Minute, true},
	"clientban": {prefs.TellClientBan, 0, time.Hour, false},
	// The node remembers who hit a list for a day.
	"clientlist": {prefs.TellClientList, 0, 24 * time.Hour, false},
	"russian":    {prefs.TellRussian, 0, 6 * time.Hour, false},
	"packages":   {prefs.TellPackages, 0, 24 * time.Hour, false},
	"mirror":     {prefs.TellErrors, 0, 0, true},
	"backup":     {prefs.TellBackup, 0, 0, true},
	// Told once the quick tries of the first hour are over: writing to
	// Telegram that Telegram does not answer is of no use before.
	"backupsend": {prefs.TellBackup, 70 * time.Minute, 0, false},
	"paneldisk":  {prefs.TellSpace, 0, 10 * time.Minute, true},
}

// toldNotice is a trouble that has been dealt with: told, or passed over
// because its switch was off.
type toldNotice struct {
	Kind  string    `json:"kind"`
	Ref   string    `json:"ref,omitempty"`
	Name  string    `json:"name,omitempty"`
	Level string    `json:"level"`
	Since time.Time `json:"since"`
	Sent  bool      `json:"sent,omitempty"`
	Seen  time.Time `json:"seen"` // when it was last there
}

type noticeState struct {
	Began time.Time             `json:"began"`
	Told  map[string]toldNotice `json:"told"`
}

type notices struct {
	noticeState
	first map[string]time.Time // seen, not told yet
	last  time.Time
}

// noticeInput is one look at the panel.
type noticeInput struct {
	items []attentionItem
	// away are nodes without a link now: what is wrong inside them is not
	// known, so nothing of theirs is over. gone tells of a deleted thing.
	away  map[string]bool
	gone  func(kind, ref string) bool
	tells func(event string) bool
}

// heldClient is a client kept out, each worth telling of once.
type heldClient struct {
	notify.Ban
	since   time.Time
	lifting bool
}

func (it attentionItem) held() []heldClient {
	var out []heldClient
	for _, b := range it.Bans {
		out = append(out, heldClient{notify.Ban{User: b.User, IP: b.IP}, b.Seen, b.Lifting})
	}
	for _, b := range it.Blocks {
		where := strings.Join(b.Lists, ", ") + "; " + strings.Join(b.Nodes, ", ")
		out = append(out, heldClient{notify.Ban{User: b.User, IP: b.IP, Where: where}, b.Hit, false})
	}
	return out
}

// step compares a look with what has been told. dirty: the state changed in
// a way worth writing down.
func (n *notices) step(now time.Time, in noticeInput) (out []notify.State, dirty bool) {
	if n.Told == nil {
		n.Told = map[string]toldNotice{}
	}
	if n.Began.IsZero() {
		n.Began, dirty = now, true
	}
	if n.first == nil || now.Sub(n.last) > 4*noticesTick || now.Before(n.last) {
		// Just started, or the machine was asleep: nothing has lasted yet.
		n.first = map[string]time.Time{}
	}
	n.last = now
	quiet := now.Sub(n.Began) < noticesQuiet

	here := map[string]bool{}
	held := map[string]int{} // kind and node -> its place in out
	for _, it := range in.items {
		rule, ok := noticeRules[it.Kind]
		if !ok {
			continue
		}
		putOff := !it.Later.IsZero() // still there, but not to be told
		if list := it.held(); len(list) > 0 {
			group := it.Kind + ":" + it.Ref
			for _, b := range list {
				key := group + ":" + b.IP
				here[key] = true
				if b.lifting || putOff {
					continue
				}
				t, known := n.Told[key]
				if known {
					t.Seen = now
					n.Told[key] = t
					continue
				}
				send := !quiet && in.tells(rule.event)
				n.Told[key] = toldNotice{Kind: it.Kind, Ref: it.Ref, Name: it.Name, Level: it.Level, Since: b.since, Sent: send, Seen: now}
				dirty = true
				if !send {
					continue
				}
				i, ok := held[group]
				if !ok {
					i = len(out)
					held[group] = i
					out = append(out, notify.State{Kind: it.Kind, Name: it.Name})
				}
				out[i].Bans = append(out[i].Bans, b.Ban)
			}
			continue
		}
		key := it.Kind + ":" + it.Ref
		here[key] = true
		t, known := n.Told[key]
		if putOff && !known {
			continue
		}
		if known {
			t.Seen = now
			n.Told[key] = t
			if putOff || levelRank(it.Level) >= levelRank(t.Level) {
				continue
			}
		}
		if n.first[key].IsZero() {
			n.first[key] = now
		}
		if now.Sub(n.first[key]) < rule.grace {
			continue
		}
		delete(n.first, key)
		since := it.Since
		if since.IsZero() || since.After(now) || it.Kind != "offline" {
			since = now.Add(-rule.grace)
		}
		send := !quiet && in.tells(rule.event)
		n.Told[key] = toldNotice{Kind: it.Kind, Ref: it.Ref, Name: it.Name, Level: it.Level, Since: since, Sent: send || t.Sent, Seen: now}
		dirty = true
		if send {
			out = append(out, notify.State{
				Kind: it.Kind, Name: it.Name, For: now.Sub(since), N: it.N, Bad: it.Level == levelBad, Text: it.Error, List: it.List,
			})
		}
	}
	for key := range n.first {
		if !here[key] {
			delete(n.first, key)
		}
	}

	keys := make([]string, 0, len(n.Told))
	for key := range n.Told {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		t := n.Told[key]
		rule, ok := noticeRules[t.Kind]
		if !ok || in.gone(t.Kind, t.Ref) {
			delete(n.Told, key)
			dirty = true
			continue
		}
		if here[key] {
			continue
		}
		if in.away[t.Ref] {
			t.Seen = now
			n.Told[key] = t
			continue
		}
		if now.Sub(t.Seen) < rule.calm {
			continue
		}
		delete(n.Told, key)
		dirty = true
		if rule.fixed && t.Sent && in.tells(rule.event) {
			out = append(out, notify.State{Kind: t.Kind, Name: t.Name, Fixed: true, For: t.Seen.Sub(t.Since)})
		}
	}
	return out, dirty
}

// lookForNotices gathers what the panel knows now.
func (s *Server) lookForNotices(now time.Time) (noticeInput, error) {
	in := noticeInput{away: map[string]bool{}, tells: prefs.Load(s.db).Tells}
	look, err := s.look(now)
	if err != nil {
		return in, err
	}
	in.items = look.items
	names := map[string]bool{}
	if s.nodes != nil {
		list, err := s.nodes.List()
		if err != nil {
			return in, err
		}
		for _, v := range list {
			names[v.ID] = true
			if !v.Online {
				in.away[v.ID] = true
			}
		}
	}
	mirrors := map[string]bool{}
	if s.mirrors != nil {
		list, err := s.mirrors.List()
		if err != nil {
			return in, err
		}
		for _, m := range list {
			mirrors[m.ID] = true
		}
	}
	in.gone = func(kind, ref string) bool {
		switch kind {
		case "russian", "backup", "backupsend", "clientlist", "paneldisk":
			return false
		case "mirror":
			return !mirrors[ref]
		}
		return !names[ref]
	}
	return in, nil
}

// RunNotices watches «Внимание» and writes to Telegram until ctx ends.
func (s *Server) RunNotices(ctx context.Context) {
	if s.tell == nil {
		return
	}
	n := &notices{}
	_ = s.db.Get(store.Meta, noticesKey, &n.noticeState)
	t := time.NewTicker(noticesTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.tellNews(n, time.Now().UTC())
	}
}

func (s *Server) tellNews(n *notices, now time.Time) {
	in, err := s.lookForNotices(now)
	if err != nil {
		s.log.Warn("уведомления: состояние не прочитано", "err", err)
		return
	}
	out, dirty := n.step(now, in)
	if dirty {
		if err := s.db.Put(store.Meta, noticesKey, n.noticeState); err != nil {
			s.log.Warn("уведомления: состояние не записано", "err", err)
		}
	}
	if len(out) > 0 {
		s.tell(notify.StateMessage(out))
	}
}

// tellLogin writes about a sign-in from an address not seen before.
func (s *Server) tellLogin(user, ip, ua string) {
	if s.tell == nil || !prefs.Load(s.db).Tells(prefs.TellLogin) {
		return
	}
	l := notify.Login{User: user, IP: ip, Browser: browserName(ua)}
	if s.ipinfo != nil {
		i := s.ipinfo.Lookup(ip)
		var place []string
		for _, p := range []string{cmp.Or(i.CountryName, i.Country), i.City, i.Org} {
			if p != "" {
				place = append(place, p)
			}
		}
		l.Place = strings.Join(place, ", ")
	}
	s.tell(notify.LoginMessage(l))
}

// browserName says what a sign-in came from, as the list of sessions does.
func browserName(ua string) string {
	pick := func(or string, pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(ua, pairs[i]) {
				return pairs[i+1]
			}
		}
		return or
	}
	name := pick("Неизвестный браузер", "Edg/", "Edge", "Firefox/", "Firefox", "Chrome/", "Chrome", "Safari/", "Safari")
	if os := pick("", "Windows", "Windows", "Android", "Android", "iPhone", "iOS", "iPad", "iOS", "Mac OS", "macOS", "Linux", "Linux"); os != "" {
		name += ", " + os
	}
	return name
}
