package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// CrowdSec tuned for a small node:
//   - RE2 off for grok patterns: CrowdSec 1.8 keeps about 200 MB for it, and
//     a node with a few log lines a second does not need it;
//   - two Go threads on a one-core server: with one, the loop that pours
//     events into scenario buckets spins while the bucket waits for the same
//     thread, about 50 lines a second — 30 s of HTTP flood kept the core busy
//     for 7 minutes and the flood raised no alert; with two, 2000 lines a second;
//   - a lower CPU weight, so under a flood the node itself (Xray) goes first.

const (
	csFeatureFile = "/etc/crowdsec/feature.yaml"
	csNoRE2       = "re2_disable_grok_support"
	csDropIn      = "/etc/systemd/system/crowdsec.service.d/50-mrsmith.conf"
	csTuneMark    = optStateDir + "/crowdsec-tune.ours"
)

func csDropInBody() string {
	var b strings.Builder
	b.WriteString("# MRSmith: CrowdSec на маленькой ноде. Файл пишет агент.\n[Service]\n")
	if runtime.NumCPU() == 1 {
		b.WriteString("# одно ядро: с одним потоком Go раскладка событий по сценариям крутится вхолостую\nEnvironment=GOMAXPROCS=2\n")
	}
	b.WriteString("# под флудом процессор сначала ноде\nCPUWeight=50\n")
	return b.String()
}

// crowdsecUntuned: CrowdSec is here without the agent's tuning.
func crowdsecUntuned() bool {
	if _, ok := lookPath("cscli"); !ok {
		return false
	}
	raw, _ := os.ReadFile(rooted(csFeatureFile))
	drop, _ := os.ReadFile(rooted(csDropIn))
	flood, _ := os.ReadFile(rooted(csFloodScenario))
	return !featureListed(raw, csNoRE2) || string(drop) != csDropInBody() || exists(rooted(csNginxAcquis)) && string(flood) != csFloodYAML
}

func featureListed(raw []byte, name string) bool {
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-")) == name {
			return true
		}
	}
	return false
}

// crowdsecTune tunes CrowdSec when it is installed.
func crowdsecTune(ctx context.Context) (string, error) {
	if _, ok := lookPath("cscli"); !ok {
		return "CrowdSec не установлен", errSkip
	}
	return crowdsecApplyTune(ctx)
}

// crowdsecApplyTune does it on a server where CrowdSec is known to be, and
// restarts it (flags and the environment are read at start).
func crowdsecApplyTune(ctx context.Context) (string, error) {
	raw, _ := os.ReadFile(rooted(csFeatureFile))
	drop, _ := os.ReadFile(rooted(csDropIn))
	want := csDropInBody()
	flood, err := crowdsecFloodScenario(ctx)
	if err != nil {
		return "", err
	}
	if featureListed(raw, csNoRE2) && string(drop) == want && !flood {
		return "уже настроен", errSkip
	}
	if !featureListed(raw, csNoRE2) {
		out := append([]byte(nil), raw...)
		if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		out = append(out, "- "+csNoRE2+"\n"...)
		if err := putFile(csFeatureFile, out, 0o644); err != nil {
			return "", err
		}
		if _, err := runCmd(ctx, time.Minute, "crowdsec", "-t"); err != nil {
			_ = putFile(csFeatureFile, raw, 0o644)
			return "", fmt.Errorf("crowdsec -t не принял флаг, всё как было: %v", err)
		}
	}
	if err := putFile(csDropIn, []byte(want), 0o644); err != nil {
		return "", err
	}
	_ = putFile(csTuneMark, []byte("1\n"), 0o600)
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	if _, err := runCmd(ctx, 2*time.Minute, "systemctl", "restart", "crowdsec"); err != nil {
		return "", err
	}
	note := "RE2 выключен (около 200 МБ памяти обратно), приоритет CPU ниже ноды"
	if exists(rooted(csFloodScenario)) {
		note += ", сценарий HTTP-флуда"
	}
	if runtime.NumCPU() == 1 {
		note += ", два потока на одном ядре: флуд в логах разбирается в 40 раз быстрее"
	}
	return note, nil
}

// crowdsecUntune undoes the tuning when the agent did it.
func crowdsecUntune(ctx context.Context) {
	if !exists(rooted(csTuneMark)) {
		return
	}
	_ = os.Remove(rooted(csTuneMark))
	_ = os.Remove(rooted(csDropIn))
	if raw, err := os.ReadFile(rooted(csFeatureFile)); err == nil && featureListed(raw, csNoRE2) {
		var keep []string
		for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-")) != csNoRE2 {
				keep = append(keep, line)
			}
		}
		if len(keep) == 0 {
			_ = os.Remove(rooted(csFeatureFile))
		} else {
			_ = putFile(csFeatureFile, []byte(strings.Join(keep, "\n")+"\n"), 0o644)
		}
	}
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	_, _ = runCmd(ctx, 2*time.Minute, "systemctl", "restart", "crowdsec")
}

// ---- HTTP flood ----------------------------------------------------------------

// The hub has no scenario for a flood of one path: the crawler counts
// distinct paths. The node's nginx answers a flood with 429 and logs one
// refused request in 256, so five such lines within a minute are over a
// thousand refused requests from one address.
const (
	csFloodScenario = "/etc/crowdsec/scenarios/mrsmith-http-flood.yaml"
	csFloodName     = "mrsmith/http-flood"
	csNginxAcquis   = "/etc/crowdsec/acquis.d/nginx-docker.yaml"
	csFloodYAML     = `# MRSmith: HTTP flood. nginx answers it with 429 and logs one refused request
# in 256, so five such lines a minute are over a thousand refused requests.
type: leaky
name: mrsmith/http-flood
description: "HTTP flood: nginx refused many requests from one address"
filter: "evt.Meta.log_type == 'http_access-log' && evt.Meta.http_status == '429'"
groupby: "evt.Meta.source_ip"
capacity: 5
leakspeed: 10s
blackhole: 5m
labels:
  service: http
  type: dos
  remediation: true
  behavior: "http:dos"
  label: "HTTP flood"
  confidence: 3
  spoofable: 0
  classification:
    - attack.T1498
`
)

// crowdsecFloodScenario puts the flood scenario where CrowdSec reads the
// node's nginx; changed says CrowdSec must reload.
func crowdsecFloodScenario(ctx context.Context) (changed bool, err error) {
	if !exists(rooted(csNginxAcquis)) {
		return false, nil
	}
	if raw, err := os.ReadFile(rooted(csFloodScenario)); err == nil && string(raw) == csFloodYAML {
		return false, nil
	}
	if err := putFile(csFloodScenario, []byte(csFloodYAML), 0o644); err != nil {
		return false, err
	}
	if _, err := runCmd(ctx, time.Minute, "crowdsec", "-t"); err != nil {
		_ = os.Remove(rooted(csFloodScenario))
		return false, fmt.Errorf("сценарий HTTP-флуда не прошёл crowdsec -t: %v", err)
	}
	return true, nil
}
