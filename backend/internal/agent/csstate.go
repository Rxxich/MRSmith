package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// What the panel shows about CrowdSec: what it blocks, whether the bouncer
// works, which lists came. cscli answers in 30 ms, but it is a 100 MB
// program: now and then is enough.

const (
	csFactsEvery = 10 * time.Minute
	// The community blocklist comes some time after the install.
	csFirstLists = 3 * time.Hour
	// After an enrolment the owner has to accept the server in the CrowdSec
	// console: look more often, for a day.
	csEnrollEvery = time.Minute
	csEnrollWait  = 24 * time.Hour
	csEnrollMark  = optStateDir + "/crowdsec-enroll.pending"
)

// facts fills the part of the status that does not come from the local API.
func (c *crowdsec) facts(ctx context.Context) {
	if _, ok := lookPath("cscli"); !ok {
		c.about, c.aboutAt = nodeproto.CrowdSecStatus{}, time.Time{}
		return
	}
	now := c.now()
	pending := false
	if fi, err := os.Stat(rooted(csEnrollMark)); err == nil {
		if pending = now.Sub(fi.ModTime()) < csEnrollWait; !pending {
			_ = os.Remove(rooted(csEnrollMark))
		}
	}
	every := csFactsEvery
	changed := c.dirty.Swap(false)
	if changed {
		c.changedAt = now
	}
	if pending || c.about.Community == 0 && now.Sub(c.changedAt) < csFirstLists {
		every = csEnrollEvery
	}
	if !changed && now.Sub(c.aboutAt) < every {
		c.about.Scope = csScope()
		return
	}
	st := nodeproto.CrowdSecStatus{Installed: true, Scope: csScope(), Nginx: exists(rooted(csNginxAcquis))}
	if out, err := runCmd(ctx, 15*time.Second, "cscli", "version"); err == nil {
		st.Version = csVersion(out)
	}
	_, err := runCmd(ctx, 10*time.Second, "systemctl", "is-active", "--quiet", "crowdsec-firewall-bouncer")
	st.Bouncer = err == nil
	if out, err := runCmd(ctx, 15*time.Second, "cscli", "collections", "list", "-o", "json"); err == nil {
		st.Collections = csCollections(jsonPart(out))
	}
	if out, err := runCmd(ctx, 15*time.Second, "cscli", "metrics", "show", "decisions", "-o", "json"); err == nil {
		st.Community, st.Lists = csLists(jsonPart(out))
	}
	if out, err := runCmd(ctx, 20*time.Second, "cscli", "console", "status", "-o", "json"); err == nil {
		st.Enrolled, st.Plan = csConsole(jsonPart(out))
	}
	if st.Enrolled && pending {
		// Accepted: the lists of the console come after a restart.
		_ = os.Remove(rooted(csEnrollMark))
		pending = false
		if c.manage {
			_, _ = runCmd(ctx, 2*time.Minute, "systemctl", "restart", "crowdsec")
		}
	}
	st.EnrollPending = pending
	c.about, c.aboutAt = st, now
}

// full is the status with both parts.
func (c *crowdsec) full() nodeproto.CrowdSecStatus {
	st := c.about
	st.Ready, st.Note = c.status.Ready, c.status.Note
	st.Alerts, st.AlertsNote = c.alertsOK, c.alertsNote
	return st
}

func csScope() string {
	if sshScoped() {
		return "ssh"
	}
	return "all"
}

// csVersion takes 1.8.3 out of "version: v1.8.3-debian-pragmatic-amd64-…".
func csVersion(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "version:"); ok {
			v, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(v), "v"), "-")
			return v
		}
	}
	return ""
}

// jsonPart cuts off what cscli logs around its JSON.
func jsonPart(out string) []byte {
	i, j := strings.IndexByte(out, '{'), strings.LastIndexByte(out, '}')
	if i < 0 || j < i {
		return nil
	}
	return []byte(out[i : j+1])
}

func csCollections(raw []byte) []string {
	var in struct {
		Collections []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"collections"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var out []string
	for _, c := range in.Collections {
		if strings.HasPrefix(c.Status, "enabled") {
			out = append(out, c.Name)
		}
	}
	slices.Sort(out)
	return out
}

// csLists counts the addresses of the community blocklist and of the lists
// subscribed in the console: reason → origin → action → count.
func csLists(raw []byte) (community int, lists []nodeproto.CrowdSecList) {
	var in struct {
		Decisions map[string]map[string]map[string]int `json:"decisions"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return 0, nil
	}
	by := map[string]int{}
	for reason, origins := range in.Decisions {
		for origin, actions := range origins {
			n := 0
			for _, k := range actions {
				n += k
			}
			switch name, isList := strings.CutPrefix(origin, "lists:"); {
			case origin == "CAPI":
				community += n
			case isList:
				by[name] += n
			case origin == "lists":
				by[reason] += n
			}
		}
	}
	for name, n := range by {
		lists = append(lists, nodeproto.CrowdSecList{Name: name, Count: n})
	}
	slices.SortFunc(lists, func(a, b nodeproto.CrowdSecList) int { return strings.Compare(a.Name, b.Name) })
	return community, lists
}

func csConsole(raw []byte) (enrolled bool, plan string) {
	var in struct {
		Console struct {
			Enrolled bool   `json:"enrolled"`
			Plan     string `json:"plan"`
		} `json:"console"`
	}
	_ = json.Unmarshal(raw, &in)
	return in.Console.Enrolled, in.Console.Plan
}

// crowdsecEnroll asks the console to take this server with the owner's key.
func crowdsecEnroll(ctx context.Context, key, name string) (string, error) {
	if !nodeproto.EnrollKeyOK(key) {
		return "", errors.New("ключ подключения к консоли CrowdSec не похож на настоящий")
	}
	args := []string{"console", "enroll", "--overwrite"}
	if name != "" {
		args = append(args, "--name="+name)
	}
	if out, err := runCmd(ctx, time.Minute, "cscli", append(args, key)...); err != nil {
		text := strings.ReplaceAll(err.Error()+" "+out, key, "…")
		return "", fmt.Errorf("консоль CrowdSec не приняла ключ: %s", text)
	}
	if err := putFile(csEnrollMark, []byte("1\n"), 0o600); err != nil {
		return "", err
	}
	return "осталось принять сервер в консоли: app.crowdsec.net → Security Engines → Accept", nil
}
