package agent

import (
	"context"
	"crypto/sha256"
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
	"sync/atomic"
	"time"

	"mrsmith/internal/nodeproto"
)

const (
	defaultLAPI     = "http://127.0.0.1:8080"
	defaultCSKey    = "/etc/mrsmith-agent/crowdsec.key"
	bouncerName     = "mrsmith-agent"
	csResend        = 10 * time.Minute
	maxDecisionsOut = 5000
)

// crowdsec reads the bans CrowdSec made on this server through its local
// API, with a bouncer key. The community blocklist (CAPI) and imported
// lists are left out: they are the same everywhere and very long.
type crowdsec struct {
	lapi    string
	keyFile string
	manage  bool
	http    *http.Client
	now     func() time.Time
	log     interface{ Warn(string, ...any) }

	key     string
	started bool
	active  map[int64]nodeproto.Decision
	status  nodeproto.CrowdSecStatus
	// about is the part of the status read with cscli (see csstate.go);
	// dirty: a job changed something, read it now.
	about     nodeproto.CrowdSecStatus
	aboutAt   time.Time
	changedAt time.Time
	dirty     atomic.Bool
	// anew: a job installed CrowdSec, the keys and ids of the old one are
	// worth nothing.
	anew atomic.Bool

	sentHash string
	sentAt   time.Time

	// Alerts are read as a machine (see csalerts.go).
	machineFile   string
	creds         *machineCreds
	machineTried  time.Time
	machineErr    string
	jwt           string
	jwtUntil      time.Time
	alertsMax     int64     // the newest alert id taken
	alertsNext    time.Time // not asked again before
	alertsAt      time.Time // the last good pull
	alertsPending []nodeproto.Alert
	alertsOK      bool
	alertsNote    string
}

func newCrowdSec(cfg *Config, now func() time.Time, log interface{ Warn(string, ...any) }) *crowdsec {
	c := &crowdsec{
		lapi: cfg.CrowdSecLAPI, keyFile: cfg.CrowdSecKeyFile, machineFile: cfg.CrowdSecMachineFile, manage: cfg.Mode == nodeproto.ModeManage,
		http: &http.Client{Timeout: 20 * time.Second}, now: now, log: log, active: map[int64]nodeproto.Decision{},
	}
	if c.lapi == "" {
		c.lapi = defaultLAPI
	}
	if c.keyFile == "" {
		c.keyFile = defaultCSKey
	}
	return c
}

func installed() bool {
	_, err := exec.LookPath("cscli")
	return err == nil
}

// ensureKey reads the bouncer key, or (in manage mode) registers the agent
// as a bouncer with cscli.
func (c *crowdsec) ensureKey(ctx context.Context) error {
	if raw, err := os.ReadFile(rooted(c.keyFile)); err == nil {
		if k := strings.TrimSpace(string(raw)); k != "" {
			c.key = k
			return nil
		}
	}
	if !installed() {
		return fmt.Errorf("CrowdSec не установлен")
	}
	if !c.manage {
		return fmt.Errorf("нет ключа: выполните cscli bouncers add %s -o raw > %s", bouncerName, c.keyFile)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A key from an earlier install is unknown here: replace the bouncer.
	_, _ = stdoutOf(ctx, "cscli", "bouncers", "delete", bouncerName)
	out, err := stdoutOf(ctx, "cscli", "bouncers", "add", bouncerName, "-o", "raw")
	if err != nil {
		return fmt.Errorf("cscli bouncers add: %v", err)
	}
	key := strings.TrimSpace(string(out))
	if key == "" || strings.ContainsAny(key, " \n") {
		return fmt.Errorf("cscli вернул не ключ")
	}
	if err := os.MkdirAll(filepath.Dir(rooted(c.keyFile)), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(rooted(c.keyFile), []byte(key+"\n"), 0o600); err != nil {
		return err
	}
	c.key = key
	return nil
}

type lapiDecision struct {
	ID       int64  `json:"id"`
	Value    string `json:"value"`
	Scope    string `json:"scope"`
	Type     string `json:"type"`
	Origin   string `json:"origin"`
	Scenario string `json:"scenario"`
	Duration string `json:"duration"`
}

func local(origin string) bool { return origin == "crowdsec" || origin == "cscli" }

// poll pulls new and deleted decisions. The first call after start asks
// for all of them.
func (c *crowdsec) poll(ctx context.Context) {
	if c.anew.Swap(false) {
		c.key, c.creds, c.started, c.jwt = "", nil, false, ""
		c.alertsMax, c.alertsAt, c.machineTried = 0, time.Time{}, time.Time{}
	}
	if c.key == "" {
		if err := c.ensureKey(ctx); err != nil {
			c.status = nodeproto.CrowdSecStatus{Note: err.Error()}
			return
		}
	}
	url := c.lapi + "/v1/decisions/stream?startup=" + fmt.Sprint(!c.started) + "&origins=crowdsec,cscli"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		c.status = nodeproto.CrowdSecStatus{Note: err.Error()}
		return
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("User-Agent", lapiUserAgent)
	res, err := c.http.Do(req)
	if err != nil {
		c.status = nodeproto.CrowdSecStatus{Note: "LAPI " + c.lapi + " недоступен: " + err.Error()}
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		c.status = nodeproto.CrowdSecStatus{Note: "LAPI не принял ключ из " + c.keyFile}
		if c.manage {
			_ = os.Remove(rooted(c.keyFile)) // the next round registers anew
		}
		// Without that right the admin puts another key into the file. A new
		// key is a new reader: it asks for all the bans again.
		c.key, c.started = "", false
		return
	}
	if res.StatusCode != http.StatusOK {
		c.status = nodeproto.CrowdSecStatus{Note: fmt.Sprintf("LAPI ответил %d", res.StatusCode)}
		return
	}
	var body struct {
		New     []lapiDecision `json:"new"`
		Deleted []lapiDecision `json:"deleted"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&body); err != nil {
		c.status = nodeproto.CrowdSecStatus{Note: "ответ LAPI не разобран: " + err.Error()}
		return
	}
	now := c.now()
	if !c.started {
		c.active = map[int64]nodeproto.Decision{}
		c.started = true
	}
	for _, d := range body.Deleted {
		delete(c.active, d.ID)
	}
	for _, d := range body.New {
		if !local(d.Origin) {
			continue
		}
		left, err := time.ParseDuration(d.Duration)
		if err != nil || left <= 0 {
			continue
		}
		c.active[d.ID] = nodeproto.Decision{
			ID: d.ID, Value: d.Value, Scope: d.Scope, Type: d.Type, Origin: d.Origin, Scenario: d.Scenario,
			Until: now.Add(left).UTC().Truncate(time.Second),
		}
	}
	for id, d := range c.active {
		if d.Until.Before(now) {
			delete(c.active, id)
		}
	}
	c.status = nodeproto.CrowdSecStatus{Ready: true}
}

// report returns the active bans when they changed since the last report
// (or now and then anyway), with a hash to confirm with sent.
func (c *crowdsec) report() (list []nodeproto.Decision, empty bool, hash string) {
	if !c.started {
		return nil, false, ""
	}
	ids := make([]int64, 0, len(c.active))
	for id := range c.active {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	h := sha256.New()
	for _, id := range ids {
		d := c.active[id]
		fmt.Fprintf(h, "%d|%s|%d;", id, d.Value, d.Until.Unix())
	}
	hash = hex.EncodeToString(h.Sum(nil))
	if hash == c.sentHash && c.now().Sub(c.sentAt) < csResend {
		return nil, false, ""
	}
	for _, id := range ids {
		d := c.active[id]
		d.Ports = banPorts(d)
		list = append(list, d)
	}
	// The newest bans matter most when there are too many.
	if len(list) > maxDecisionsOut {
		list = list[len(list)-maxDecisionsOut:]
	}
	return list, len(list) == 0, hash
}

func (c *crowdsec) sent(hash string) {
	if hash != "" {
		c.sentHash, c.sentAt = hash, c.now()
	}
}
