package agent

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The Xray logs on the disk. logrotate turns them over, but by itself it
// looks once a day, and a busy node writes gigabytes in that time. So the
// agent also calls it every hour and as soon as a log has grown past logMax.

const (
	logMaxMB  = 500
	logsEvery = time.Hour
	// logFiles is the least number of old logs kept: with logMax and
	// compression it bounds the disk they take, whatever the traffic.
	logFiles = 40
	logsInfo = 5 * time.Minute
)

var logMax int64 = logMaxMB << 20

// logrotateConf keeps old logs for so many days. The hour in the name lets
// a log turn over several times a day.
func logrotateConf(dir string, days int) string {
	return fmt.Sprintf(`%s/*.log {
    daily
    rotate %d
    maxage %d
    maxsize %dM
    compress
    missingok
    notifempty
    copytruncate
    dateext
    dateformat -%%Y%%m%%d%%H
}
`, dir, max(days, logFiles), days, logMaxMB)
}

// oldLogrotateConf is what agents before 1.2.1 wrote: the log of yesterday
// stayed uncompressed, and a second turn on the same day had no name.
func oldLogrotateConf(dir string, days int) string {
	return fmt.Sprintf(`%s/*.log {
    daily
    rotate %d
    maxsize 500M
    compress
    delaycompress
    missingok
    notifempty
    copytruncate
    dateext
}
`, dir, days)
}

var (
	rotateRe  = regexp.MustCompile(`(?m)^\s*rotate (\d+)$`)
	maxageRe  = regexp.MustCompile(`(?m)^\s*maxage (\d+)$`)
	dayLogRe  = regexp.MustCompile(`^(.+\.log-\d{8})(\.gz)?$`)
	hourLogRe = regexp.MustCompile(`^.+\.log-\d{10}$`)
)

func confDays(conf string, re *regexp.Regexp) int {
	if m := re.FindStringSubmatch(conf); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// logsConf is the logrotate file of a node the agent installed: its name and
// whether it is still as the agent writes it. An older one is renewed.
func (a *Agent) logsConf(s *nodeState) (string, bool) {
	file := "/etc/logrotate.d/" + s.Base
	raw, err := os.ReadFile(rooted(file))
	if err != nil {
		return file, false
	}
	conf := string(raw)
	if conf == logrotateConf(s.LogDir, confDays(conf, maxageRe)) {
		return file, true
	}
	days := confDays(conf, rotateRe)
	if days < 1 || conf != oldLogrotateConf(s.LogDir, days) {
		return file, false // changed by the admin
	}
	// logrotate knows its old logs by the form of their names.
	dir := rooted(s.LogDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		m := dayLogRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		to := filepath.Join(dir, m[1]+"00"+m[2])
		if _, err := os.Lstat(to); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(dir, e.Name()), to); err != nil {
			a.log.Warn("старый лог не переименован", "file", e.Name(), "err", err)
			return file, false
		}
	}
	if err := putFile(file, []byte(logrotateConf(s.LogDir, days)), 0o644); err != nil {
		a.log.Warn("logrotate не обновлён", "err", err)
		return file, false
	}
	a.log.Info("logrotate: старые логи Xray теперь сжимаются сразу", "file", file)
	return file, true
}

// logsLoop has its own time: packing a big log takes minutes.
func (a *Agent) logsLoop(ctx context.Context) {
	for {
		a.keepXrayLogs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(keepEvery):
		}
	}
}

// keepXrayLogs turns the logs over when it is time.
func (a *Agent) keepXrayLogs(ctx context.Context) {
	s := readNodeState()
	if s == nil || s.LogDir == "" {
		return
	}
	file, ours := a.logsConf(s)
	if !ours {
		return
	}
	dir := rooted(s.LogDir)
	due := a.now().Sub(a.logsTurned) >= logsEvery
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".log") && fi.Size() > logMax {
			due = true
		}
	}
	if !due {
		return
	}
	a.logsTurned = a.now()
	// Left by the older settings or by a turn that was cut short: logrotate
	// itself would never touch them again.
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && hourLogRe.MatchString(e.Name()) && fi.Mode().IsRegular() && a.now().Sub(fi.ModTime()) > 10*time.Minute {
			if _, err := runCmd(ctx, 30*time.Minute, "gzip", "-f", filepath.Join(dir, e.Name())); err != nil {
				a.log.Warn("старый лог не сжат", "file", e.Name(), "err", err)
			}
		}
	}
	if out, err := runCmd(ctx, 30*time.Minute, "logrotate", rooted(file)); err != nil {
		a.log.Warn("logrotate", "err", err, "out", strings.TrimSpace(out))
	}
}

// logsDisk says how much the Xray logs take and who turns them over.
func (a *Agent) logsDisk(dir string, st *nodeproto.XrayStatus) {
	if a.logsSeen.IsZero() || a.now().Sub(a.logsSeen) >= logsInfo {
		a.logsSeen = a.now()
		a.logsKnown = nodeproto.XrayStatus{}
		entries, _ := os.ReadDir(rooted(dir))
		for _, e := range entries {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && strings.Contains(e.Name(), ".log") {
				a.logsKnown.LogBytes += fi.Size()
			}
		}
		a.logsKnown.Rotate, a.logsKnown.LogDays = findRotation(dir)
	}
	st.LogBytes, st.Rotate, st.LogDays = a.logsKnown.LogBytes, a.logsKnown.Rotate, a.logsKnown.LogDays
}

// findRotation looks for the logrotate rule of a folder. days is known only
// for the agent's own rule.
func findRotation(dir string) (file string, days int) {
	files := []string{"/etc/logrotate.conf"}
	entries, _ := os.ReadDir(rooted("/etc/logrotate.d"))
	for _, e := range entries {
		files = append(files, "/etc/logrotate.d/"+e.Name())
	}
	for _, f := range files {
		raw, err := os.ReadFile(rooted(f))
		if err != nil || len(raw) > 64<<10 {
			continue
		}
		conf := string(raw)
		for _, line := range strings.Split(conf, "\n") {
			line, _, _ = strings.Cut(line, "#")
			for _, w := range strings.Fields(strings.ReplaceAll(line, "{", " ")) {
				w = strings.Trim(w, `"'`)
				if !strings.HasPrefix(w, "/") {
					continue
				}
				if ok, _ := path.Match(w, dir+"/access.log"); !ok {
					continue
				}
				if d := confDays(conf, maxageRe); d > 0 && conf == logrotateConf(dir, d) {
					return f, d
				}
				if d := confDays(conf, rotateRe); d > 0 && conf == oldLogrotateConf(dir, d) {
					return f, d
				}
				return f, 0
			}
		}
	}
	return "", 0
}
