package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestCrowdSecStream(t *testing.T) {
	calls := 0
	lapi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k1" {
			w.WriteHeader(403)
			return
		}
		calls++
		if r.URL.Query().Get("startup") == "true" {
			io.WriteString(w, `{"new":[
				{"id":1,"value":"6.6.6.6","scope":"Ip","type":"ban","origin":"crowdsec","scenario":"crowdsecurity/ssh-bf","duration":"3h59m"},
				{"id":2,"value":"7.7.7.7","scope":"Ip","type":"ban","origin":"CAPI","scenario":"http:scan","duration":"160h"},
				{"id":3,"value":"8.8.8.0/24","scope":"Range","type":"ban","origin":"cscli","scenario":"manual 'ban' from 'x'","duration":"23h"}],"deleted":null}`)
			return
		}
		io.WriteString(w, `{"new":null,"deleted":[{"id":3,"origin":"cscli"}]}`)
	}))
	defer lapi.Close()
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	os.MkdirAll(filepath.Join(rootDir, "etc/mrsmith-agent"), 0o700)
	os.WriteFile(filepath.Join(rootDir, "etc/mrsmith-agent/crowdsec.key"), []byte("k1\n"), 0o600)

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	c := newCrowdSec(&Config{CrowdSecLAPI: lapi.URL, Mode: "observe"}, func() time.Time { return now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if list, _, _ := c.report(); list != nil {
		t.Fatal("a report before the first pull")
	}
	c.poll(context.Background())
	list, empty, hash := c.report()
	if !c.status.Ready || len(list) != 2 || empty {
		t.Fatalf("first pull: %+v %+v", c.status, list)
	}
	if !list[0].Until.Equal(now.Add(3*time.Hour + 59*time.Minute)) {
		t.Fatalf("until: %v", list[0].Until)
	}
	c.sent(hash)
	if l, _, _ := c.report(); l != nil {
		t.Fatal("an unchanged list was sent again")
	}
	c.poll(context.Background())
	list, _, _ = c.report()
	if len(list) != 1 || list[0].ID != 1 || calls != 2 {
		t.Fatalf("after delete: %+v", list)
	}

	// a wrong key is reported, not retried blindly
	bad := newCrowdSec(&Config{CrowdSecLAPI: lapi.URL, Mode: "observe"}, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	bad.key = "wrong"
	bad.poll(context.Background())
	if bad.status.Ready || bad.status.Note == "" {
		t.Fatalf("wrong key: %+v", bad.status)
	}
	// Another key was put into the file by hand: it is read, and all the bans
	// are asked for again.
	bad.started, bad.active = true, map[int64]nodeproto.Decision{99: {ID: 99, Value: "9.9.9.9", Until: time.Now().Add(time.Hour)}}
	bad.key = "revoked"
	bad.poll(context.Background())
	bad.poll(context.Background())
	if l, _, _ := bad.report(); !bad.status.Ready || len(l) != 2 || l[0].Value != "6.6.6.6" {
		t.Fatalf("after a new key: %+v %+v", bad.status, l)
	}
}
