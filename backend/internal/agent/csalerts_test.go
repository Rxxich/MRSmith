package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

const alertsJSON = `[
 {"id":7,"scenario":"crowdsecurity/ssh-bf","events_count":6,"start_at":"2026-12-19 11:58:00.5 +0000 UTC","stop_at":"2026-12-19 11:58:05 +0000 UTC",
  "source":{"scope":"Ip","value":"6.6.6.6","ip":"6.6.6.6","as_name":"EVIL","as_number":"666","cn":"DE","latitude":52.5,"longitude":13.4},
  "decisions":[{"id":1,"type":"ban","origin":"crowdsec","duration":"3h58m4.7s","value":"6.6.6.6","scope":"Ip"}],
  "events":[{"meta":[{"key":"target_user","value":"root"},{"key":"service","value":"ssh"},{"key":"source_ip","value":"6.6.6.6"}]},
            {"meta":[{"key":"target_user","value":"admin"},{"key":"service","value":"ssh"}]},
            {"meta":[{"key":"target_user","value":"root"},{"key":"service","value":"ssh"}]}]},
 {"id":5,"scenario":"update : +15000/-0 IPs","events_count":0,"start_at":"2026-12-19T11:00:00Z","stop_at":"2026-12-19T11:00:00Z",
  "source":{"scope":"crowdsecurity/community-blocklist","value":""},"decisions":[{"type":"ban","origin":"CAPI","duration":"160h"}]},
 {"id":6,"scenario":"crowdsecurity/http-probing","events_count":11,"start_at":"2026-12-19T11:50:00Z","stop_at":"2026-12-19T11:51:00Z",
  "source":{"scope":"Ip","value":"7.7.7.7"},"decisions":[],
  "meta":[{"key":"target_uri","value":"[\"/.env\",\"/wp-login.php\"]"}]}
]`

func TestCrowdSecAlerts(t *testing.T) {
	logins := 0
	var since []string
	lapi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/watchers/login":
			// LAPI refuses a User-Agent that is not "name/version".
			if !strings.Contains(r.UserAgent(), "/") {
				w.WriteHeader(401)
				return
			}
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["machine_id"] != "mrsmith-agent" || in["password"] != "pw" {
				w.WriteHeader(403)
				return
			}
			logins++
			io.WriteString(w, `{"code":200,"expire":"2026-12-19T13:00:00Z","token":"jwt1"}`)
		case "/v1/alerts":
			if r.Header.Get("Authorization") != "Bearer jwt1" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Query().Get("include_capi") != "false" {
				t.Errorf("CAPI alerts asked for: %s", r.URL.RawQuery)
			}
			since = append(since, r.URL.Query().Get("since"))
			io.WriteString(w, alertsJSON)
		default:
			w.WriteHeader(404)
		}
	}))
	defer lapi.Close()
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	os.MkdirAll(filepath.Join(rootDir, "etc/mrsmith-agent"), 0o700)
	os.WriteFile(filepath.Join(rootDir, "etc/mrsmith-agent/crowdsec-machine.yaml"), []byte("url: http://127.0.0.1:8080/\nlogin: mrsmith-agent\npassword: pw\n"), 0o600)

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	c := newCrowdSec(&Config{CrowdSecLAPI: lapi.URL, Mode: "observe"}, func() time.Time { return now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.pollAlerts(context.Background())
	if !c.alertsOK || logins != 1 {
		t.Fatalf("status %v %q, logins %d", c.alertsOK, c.alertsNote, logins)
	}
	got := c.takeAlerts()
	if len(got) != 2 || got[0].ID != 6 || got[1].ID != 7 {
		t.Fatalf("alerts: %+v", got)
	}
	ssh := got[1]
	if ssh.Value != "6.6.6.6" || ssh.Country != "DE" || ssh.ASN != "666" || ssh.Events != 6 || ssh.Decision != "ban" {
		t.Fatalf("ssh alert: %+v", ssh)
	}
	if !ssh.Start.Equal(time.Date(2026, 12, 19, 11, 58, 0, 5e8, time.UTC)) {
		t.Fatalf("start: %v", ssh.Start)
	}
	if ssh.DecisionFor != int64((4 * time.Hour).Seconds()) {
		t.Fatalf("decision length: %d", ssh.DecisionFor)
	}
	want := []nodeproto.AlertDetail{{Key: "service", Value: "ssh", N: 3}, {Key: "target_user", Value: "root", N: 2}, {Key: "target_user", Value: "admin", N: 1}}
	if !slices.Equal(ssh.Details, want) {
		t.Fatalf("details: %+v", ssh.Details)
	}
	probe := got[0]
	if probe.Decision != "" || len(probe.Details) != 2 || probe.Details[0].Key != "target_uri" {
		t.Fatalf("probe alert: %+v", probe)
	}
	if since[0] != "86400s" {
		t.Fatalf("first pull looks back %s", since[0])
	}

	// the next pull only takes new ids and looks back a little
	now = now.Add(30 * time.Second)
	c.pollAlerts(context.Background())
	if l := c.takeAlerts(); l != nil {
		t.Fatalf("taken again: %+v", l)
	}
	if since[1] != "3630s" || logins != 1 {
		t.Fatalf("second pull: since %s, logins %d", since[1], logins)
	}

	// CrowdSec installed anew numbers alerts from one again: they are taken
	c.alertsMax = 500
	now = now.Add(30 * time.Second)
	c.pollAlerts(context.Background())
	if l := c.takeAlerts(); len(l) != 2 {
		t.Fatalf("after a CrowdSec reinstall: %+v", l)
	}

	// a failed sync puts alerts back in front
	c.putBackAlerts(got)
	if l := c.takeAlerts(); len(l) != 2 || l[0].ID != 6 {
		t.Fatalf("put back: %+v", l)
	}

	// an observe-mode agent without a login explains what to do
	os.Remove(filepath.Join(rootDir, "etc/mrsmith-agent/crowdsec-machine.yaml"))
	c2 := newCrowdSec(&Config{CrowdSecLAPI: lapi.URL, Mode: "observe"}, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c2.pollAlerts(context.Background())
	if c2.alertsOK || c2.alertsNote == "" {
		t.Fatalf("no login: %v %q", c2.alertsOK, c2.alertsNote)
	}
}

func TestCrowdSecMachineRegister(t *testing.T) {
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	oldReg := registerMachine
	calls := 0
	registerMachine = func(context.Context) (*machineCreds, error) {
		calls++
		return &machineCreds{URL: "http://127.0.0.1:8080/", Login: "mrsmith-agent", Password: "secret"}, nil
	}
	defer func() { registerMachine = oldReg }()
	c := newCrowdSec(&Config{Mode: "manage"}, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !installed() {
		// Without cscli the agent says so and does not register.
		if err := c.ensureMachine(context.Background()); err == nil || calls != 0 {
			t.Fatalf("no cscli: %v, %d calls", err, calls)
		}
		return
	}
	if err := c.ensureMachine(context.Background()); err != nil || calls != 1 {
		t.Fatalf("register: %v, %d calls", err, calls)
	}
	raw, _ := os.ReadFile(filepath.Join(rootDir, defaultCSMachine))
	if !strings.Contains(string(raw), "secret") {
		t.Fatalf("saved login: %s", raw)
	}
	fi, _ := os.Stat(filepath.Join(rootDir, defaultCSMachine))
	if fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("login file mode %v", fi.Mode())
	}
}

func TestParseCSTime(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"2026-12-19T11:00:00Z":                     time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC),
		"2026-12-19 11:00:00.25 +0000 UTC":         time.Date(2026, 12, 19, 11, 0, 0, 25e7, time.UTC),
		"2026-12-19 14:00:00 +0300 MSK":            time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC),
		"2026-12-19 11:00:00.25 +0000 UTC m=+12.5": time.Date(2026, 12, 19, 11, 0, 0, 25e7, time.UTC),
		"garbage":              {},
		"2027-12-19T11:00:00Z": {},
	} {
		if got := parseCSTime(in, now); !got.Equal(want) {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}
