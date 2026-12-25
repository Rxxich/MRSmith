package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/version"
)

const (
	// The pause between two questions about alerts is at least this many
	// times what the answer took.
	alertsShare      = 30
	alertsPauseMax   = 5 * time.Minute
	defaultCSMachine = "/etc/mrsmith-agent/crowdsec-machine.yaml"
	machineName      = "mrsmith-agent"
	// alertsBackfill is how far back the first pull after a start looks.
	alertsBackfill   = 24 * time.Hour
	maxAlertsPending = 2000
	maxAlertsOut     = 500
	// A failed machine registration is retried this rarely.
	machineRetry = 10 * time.Minute
)

// lapiUserAgent must look like "name/version": LAPI refuses a machine
// login with any other User-Agent.
var lapiUserAgent = "mrsmith-agent/" + version.Version

// machineCreds is what `cscli machines add` prints.
type machineCreds struct {
	URL      string `yaml:"url"`
	Login    string `yaml:"login"`
	Password string `yaml:"password"`
}

// detailKeys are the event fields worth showing, in display order: what
// was tried (user names, paths) and against what. Both parser metas and
// alert context keys.
var detailKeys = []string{
	"service", "log_type", "target_user", "user", "http_verb", "method", "http_path", "target_uri",
	"http_status", "status", "target_fqdn", "target_host", "http_user_agent", "user_agent",
}

const (
	maxDetailValues = 6
	maxDetails      = 24
	maxDetailLen    = 160
)

func (c *crowdsec) machinePath() string {
	if c.machineFile != "" {
		return c.machineFile
	}
	return defaultCSMachine
}

// ensureMachine reads the machine login, or (in manage mode) registers the
// agent with cscli. Alerts are only readable by machines, not bouncers.
func (c *crowdsec) ensureMachine(ctx context.Context) error {
	if c.creds != nil {
		return nil
	}
	if raw, err := os.ReadFile(rooted(c.machinePath())); err == nil {
		var m machineCreds
		if yaml.Unmarshal(raw, &m) == nil && m.Login != "" && m.Password != "" {
			c.creds = &m
			return nil
		}
	}
	if !installed() {
		return fmt.Errorf("CrowdSec не установлен")
	}
	if !c.manage {
		return fmt.Errorf("нет входа в LAPI: выполните cscli machines add %s --auto -f %s", machineName, c.machinePath())
	}
	if !c.machineTried.IsZero() && c.now().Sub(c.machineTried) < machineRetry {
		return fmt.Errorf("%s", c.machineErr)
	}
	c.machineTried = c.now()
	m, err := registerMachine(ctx)
	if err != nil {
		c.machineErr = err.Error()
		return err
	}
	raw, _ := yaml.Marshal(m)
	path := rooted(c.machinePath())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	c.creds, c.machineTried = m, time.Time{}
	return nil
}

// registerMachine adds the agent as a CrowdSec machine with its own name
// and password, so nothing has to be read back: versions print the login
// to stdout or to stderr. "-f -" keeps cscli from writing it over
// CrowdSec's own local_api_credentials.yaml.
var registerMachine = func(ctx context.Context) (*machineCreds, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	pass := hex.EncodeToString(buf)
	// A machine from an earlier install has a password unknown here.
	_ = exec.CommandContext(ctx, "cscli", "machines", "delete", machineName).Run()
	out, err := exec.CommandContext(ctx, "cscli", "machines", "add", machineName, "--password", pass, "-f", "-").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("cscli machines add: %v: %s", err, tail(string(out), 3))
	}
	return &machineCreds{Login: machineName, Password: pass}, nil
}

// login gets a token for the alerts API.
func (c *crowdsec) login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]any{"machine_id": c.creds.Login, "password": c.creds.Password, "scenarios": []string{}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.lapi+"/v1/watchers/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", lapiUserAgent)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("LAPI %s недоступен: %v", c.lapi, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		c.creds = nil
		c.machineErr = fmt.Sprintf("LAPI не принял вход из %s", c.machinePath())
		if c.manage {
			// Register anew, but not every round if that does not help.
			_ = os.Remove(rooted(c.machinePath()))
			c.machineTried = c.now()
		}
		return fmt.Errorf("%s", c.machineErr)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("вход в LAPI: ответ %d", res.StatusCode)
	}
	var out struct {
		Token  string `json:"token"`
		Expire string `json:"expire"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil || out.Token == "" {
		return fmt.Errorf("вход в LAPI: ответ не разобран")
	}
	c.jwt = out.Token
	c.jwtUntil = c.now().Add(30 * time.Minute)
	if exp, err := time.Parse(time.RFC3339, out.Expire); err == nil && exp.Sub(c.now()) > 2*time.Minute {
		c.jwtUntil = exp.Add(-time.Minute)
	}
	return nil
}

type kv struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type lapiAlert struct {
	ID          int64  `json:"id"`
	Scenario    string `json:"scenario"`
	EventsCount int    `json:"events_count"`
	StartAt     string `json:"start_at"`
	StopAt      string `json:"stop_at"`
	CreatedAt   string `json:"created_at"`
	Simulated   bool   `json:"simulated"`
	Source      struct {
		Scope     string  `json:"scope"`
		Value     string  `json:"value"`
		IP        string  `json:"ip"`
		Range     string  `json:"range"`
		AsName    string  `json:"as_name"`
		AsNumber  string  `json:"as_number"`
		Cn        string  `json:"cn"`
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"source"`
	Decisions []lapiDecision `json:"decisions"`
	Events    []struct {
		Meta []kv `json:"meta"`
	} `json:"events"`
	Meta []kv `json:"meta"`
}

// pollAlerts pulls alerts newer than the ones already taken.
func (c *crowdsec) pollAlerts(ctx context.Context) {
	start := time.Now()
	if start.Before(c.alertsNext) {
		return
	}
	// The answer covers the last hour: under an attack it is long, and
	// CrowdSec works on it far longer than the agent.
	defer func() {
		if pause := time.Since(start) * alertsShare; pause > 3*time.Second {
			c.alertsNext = time.Now().Add(min(pause, alertsPauseMax))
		}
	}()
	if err := c.ensureMachine(ctx); err != nil {
		c.alertsOK, c.alertsNote = false, err.Error()
		return
	}
	if c.jwt == "" || c.now().After(c.jwtUntil) {
		if err := c.login(ctx); err != nil {
			c.alertsOK, c.alertsNote = false, err.Error()
			return
		}
	}
	since := alertsBackfill
	if !c.alertsAt.IsZero() {
		// "since" compares the start of an alert, which can be well before
		// it is made: look back further and drop the ones already taken.
		since = min(c.now().Sub(c.alertsAt)+time.Hour, alertsBackfill)
	}
	url := fmt.Sprintf("%s/v1/alerts?since=%ds&include_capi=false&limit=1000", c.lapi, int(since.Seconds()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		c.alertsOK, c.alertsNote = false, err.Error()
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.jwt)
	req.Header.Set("User-Agent", lapiUserAgent)
	res, err := c.http.Do(req)
	if err != nil {
		c.alertsOK, c.alertsNote = false, "LAPI "+c.lapi+" недоступен: "+err.Error()
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		c.jwt = "" // expired: log in again next round
		c.alertsOK, c.alertsNote = false, "LAPI отклонил токен, вход заново"
		return
	}
	if res.StatusCode != http.StatusOK {
		c.alertsOK, c.alertsNote = false, fmt.Sprintf("алерты: LAPI ответил %d", res.StatusCode)
		return
	}
	var list []lapiAlert
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&list); err != nil {
		c.alertsOK, c.alertsNote = false, "алерты: ответ не разобран: "+err.Error()
		return
	}
	now := c.now()
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	// CrowdSec installed anew starts its ids again: take them all.
	if n := len(list); n > 0 && list[n-1].ID < c.alertsMax {
		c.alertsMax = 0
	}
	top := c.alertsMax
	for _, a := range list {
		if a.ID <= c.alertsMax {
			continue
		}
		top = max(top, a.ID)
		if al, ok := convertAlert(a, now); ok {
			c.alertsPending = append(c.alertsPending, al)
		}
	}
	c.alertsMax = top
	if over := len(c.alertsPending) - maxAlertsPending; over > 0 {
		c.alertsPending = append([]nodeproto.Alert(nil), c.alertsPending[over:]...)
	}
	c.alertsAt = now
	c.alertsOK, c.alertsNote = true, ""
}

// convertAlert keeps alerts of local scenarios and manual bans; the
// community blocklist and imported lists are left out.
func convertAlert(a lapiAlert, now time.Time) (nodeproto.Alert, bool) {
	scope := strings.ToLower(a.Source.Scope)
	if scope != "ip" && scope != "range" || strings.HasPrefix(a.Scenario, "update :") {
		return nodeproto.Alert{}, false
	}
	for _, d := range a.Decisions {
		if d.Origin == "CAPI" || d.Origin == "lists" {
			return nodeproto.Alert{}, false
		}
	}
	value := a.Source.Value
	if value == "" {
		value = a.Source.IP
	}
	if value == "" {
		return nodeproto.Alert{}, false
	}
	out := nodeproto.Alert{
		ID: a.ID, Scenario: clean(a.Scenario, 200), Value: clean(value, 64), Scope: a.Source.Scope,
		ASN: clean(a.Source.AsNumber, 16), ASName: clean(a.Source.AsName, 120), Country: clean(a.Source.Cn, 4),
		Lat: a.Source.Latitude, Lon: a.Source.Longitude, Events: a.EventsCount, Simulated: a.Simulated,
		Start: parseCSTime(a.StartAt, now), Stop: parseCSTime(a.StopAt, now),
	}
	if out.Start.IsZero() {
		out.Start = parseCSTime(a.CreatedAt, now)
	}
	if out.Stop.IsZero() || out.Stop.Before(out.Start) {
		out.Stop = out.Start
	}
	if len(a.Decisions) > 0 {
		d := a.Decisions[0]
		out.Decision = clean(d.Type, 20)
		// LAPI tells the time left; the length is that plus the time since
		// the decision was made (at the end of the alert).
		if left, err := time.ParseDuration(d.Duration); err == nil {
			total := now.Add(left).Sub(out.Stop).Round(time.Minute)
			if total > 0 {
				out.DecisionFor = int64(total.Seconds())
			}
		}
	}
	out.Details = details(a)
	return out, true
}

// details counts values of the interesting event fields.
func details(a lapiAlert) []nodeproto.AlertDetail {
	counts := map[string]map[string]int{}
	add := func(k, v string, n int) {
		v = clean(v, maxDetailLen)
		if v == "" {
			return
		}
		if counts[k] == nil {
			counts[k] = map[string]int{}
		}
		counts[k][v] += n
	}
	want := map[string]bool{}
	for _, k := range detailKeys {
		want[k] = true
	}
	for _, e := range a.Events {
		for _, m := range e.Meta {
			if want[m.Key] {
				add(m.Key, m.Value, 1)
			}
		}
	}
	// Alert context comes as JSON arrays of distinct values.
	if len(a.Events) == 0 {
		for _, m := range a.Meta {
			if !want[m.Key] {
				continue
			}
			var vals []string
			if json.Unmarshal([]byte(m.Value), &vals) == nil {
				for _, v := range vals {
					add(m.Key, v, 1)
				}
			} else {
				add(m.Key, m.Value, 1)
			}
		}
	}
	var out []nodeproto.AlertDetail
	for _, k := range detailKeys {
		vals := counts[k]
		if len(vals) == 0 {
			continue
		}
		row := make([]nodeproto.AlertDetail, 0, len(vals))
		for v, n := range vals {
			row = append(row, nodeproto.AlertDetail{Key: k, Value: v, N: n})
		}
		sort.Slice(row, func(i, j int) bool {
			if row[i].N != row[j].N {
				return row[i].N > row[j].N
			}
			return row[i].Value < row[j].Value
		})
		out = append(out, row[:min(len(row), maxDetailValues)]...)
		if len(out) >= maxDetails {
			return out[:maxDetails]
		}
	}
	return out
}

// parseCSTime reads the times LAPI prints: RFC 3339, or Go's default
// format ("2026-12-19 12:00:00.123 +0000 UTC") in older versions.
func parseCSTime(s string, now time.Time) time.Time {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " m="); i > 0 {
		s = s[:i]
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999 -0700 MST", "2006-01-02 15:04:05 -0700 MST"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			if t.After(now.Add(time.Hour)) || t.Year() < 2000 {
				return time.Time{}
			}
			return t
		}
	}
	return time.Time{}
}

// clean drops control characters and cuts a value to n bytes on a rune
// boundary.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// takeAlerts hands out the oldest pending alerts for one sync.
func (c *crowdsec) takeAlerts() []nodeproto.Alert {
	n := min(len(c.alertsPending), maxAlertsOut)
	if n == 0 {
		return nil
	}
	out := c.alertsPending[:n:n]
	c.alertsPending = c.alertsPending[n:]
	return out
}

// putBackAlerts returns alerts the panel did not get.
func (c *crowdsec) putBackAlerts(list []nodeproto.Alert) {
	if len(list) == 0 {
		return
	}
	c.alertsPending = append(append([]nodeproto.Alert(nil), list...), c.alertsPending...)
	if over := len(c.alertsPending) - maxAlertsPending; over > 0 {
		c.alertsPending = c.alertsPending[over:]
	}
}
