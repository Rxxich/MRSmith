package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"mrsmith/internal/nodeproto"
)

const (
	sampleEvery     = 10 * time.Second
	defaultInterval = 30 * time.Second
	// A refused token is retried rarely: the node may have been deleted.
	refusedRetry = 10 * time.Minute
	maxBackoff   = 5 * time.Minute

	// Time for the parts of a sync, each on its own: a CrowdSec that hangs
	// must not take the time the panel needs to answer.
	crowdSecTime = 15 * time.Second
	factsTime    = 30 * time.Second // cscli takes seconds on a small server
	serverTime   = 20 * time.Second
	requestTime  = time.Minute
	answerTime   = 5 * time.Minute // protection and certificates from the panel
)

// Agent samples the server and reports to the panel.
type Agent struct {
	cfg    *Config
	client *Client
	nearby *nearby
	col    *Collector
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex          // guards pending
	pending  []nodeproto.Metrics // samples the panel has not got yet
	unbanned []string            // lifted bans the panel has not heard of
	wake     chan struct{}       // the panel asks for a sync now
	liveOn   atomic.Bool         // samples of every second are going

	certState map[string]nodeproto.CertStatus // "id/target" → last outcome
	certDirty map[string]bool                 // outcomes not reported yet
	certTried map[string]time.Time            // last failed attempt

	xray    *xrayLogs
	out     *outbound
	cs      *crowdsec
	guard   *guard
	jobs    *jobs
	watch   *nodeWatch
	protect *protector
	tor     *torrents
	link    *linkWatch
	// runCtx lives as long as the agent: jobs outlast a sync.
	runCtx context.Context

	virt     string
	virtOnce sync.Once
	sys      *nodeproto.SystemStatus
	sysAt    time.Time
	sysDirty atomic.Bool // a job changed the server: look again
	// tuning is held while the kernel's values are changed: by a job or by
	// the check after a reboot.
	tuning sync.Mutex
	pkgs   packages
	imgs   images
	// replaced: a new build of the agent is in place; it starts once the
	// panel has heard the job ended (restart then).
	replaced atomic.Bool
	restart  bool
	// docker: nginx containers with certificates, looked up now and then.
	docker *dockerCache
	// logsTurned is when logrotate was last called for the Xray logs,
	// logsKnown what was found out about them at logsSeen.
	logsTurned time.Time
	logsSeen   time.Time
	logsKnown  nodeproto.XrayStatus
}

func New(cfg *Config, log *slog.Logger) *Agent {
	a := &Agent{
		cfg: cfg, client: NewClient(cfg.Panel, cfg.Token), col: &Collector{Mode: cfg.Mode}, log: log, now: time.Now,
		wake:      make(chan struct{}, 1),
		certState: map[string]nodeproto.CertStatus{}, certDirty: map[string]bool{}, certTried: map[string]time.Time{},
	}
	a.cs = newCrowdSec(cfg, a.now, log)
	a.guard = newGuard(cfg, a.now)
	a.jobs = newJobs(cfg.Mode == nodeproto.ModeManage, a.now, log)
	a.jobs.run = a.runJob
	a.watch = &nodeWatch{}
	a.out = newOutbound(cfg.Panel, a.now)
	a.nearby = newNearby(a.client, cfg, a.now, log)
	a.protect = newProtector(a)
	a.tor = newTorrents(a)
	a.link = newLinkWatch(a)
	a.client.heard = a.link.heard
	a.runCtx = context.Background()
	return a
}

// sampleLoop takes a sample every 10 seconds whatever else the agent does:
// a sync that takes its time must not leave gaps in the charts.
func (a *Agent) sampleLoop(ctx context.Context) {
	s := a.newSampler()
	s.take(ctx) // the first sample only primes the rates
	tick := time.NewTicker(sampleEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.addSample(s.take(ctx))
		}
	}
}

func (a *Agent) addSample(m nodeproto.Metrics) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = append(a.pending, m)
	// Keep the last hour while the panel is away.
	if over := len(a.pending) - nodeproto.MaxSamples; over > 0 {
		a.pending = append([]nodeproto.Metrics(nil), a.pending[over:]...)
	}
}

// delivered drops the samples the panel has got.
func (a *Agent) delivered(ms []nodeproto.Metrics) {
	if len(ms) == 0 {
		return
	}
	last := ms[len(ms)-1].At
	a.mu.Lock()
	defer a.mu.Unlock()
	i := 0
	for i < len(a.pending) && !a.pending[i].At.After(last) {
		i++
	}
	a.pending = append([]nodeproto.Metrics(nil), a.pending[i:]...)
}

// gather collects the next report. However long the programs it asks take,
// the panel must hear from the node in time: with none of them answering this
// ends in about a minute, and the node counts as lost after a minute and a
// half.
func (a *Agent) gather(ctx context.Context) (req nodeproto.SyncRequest, pkgsGen int, csHash string) {
	info := a.col.Info()
	info.Targets = a.targetInfo()
	info.Xray = a.xrayStatus()
	info.Addrs, info.Local = PublicAddrs(), a.nearby.place()
	info.Breaks, req.Breaks = a.link.on.Load(), a.link.report()
	info.NodeImages, info.Docker = nodeproto.ExtraImages, a.imgs.report()
	csCtx, csCancel := context.WithTimeout(ctx, crowdSecTime)
	a.cs.poll(csCtx)
	a.cs.pollAlerts(csCtx)
	a.cs.syncFull(csCtx)
	csCancel()
	csCtx, csCancel = context.WithTimeout(ctx, factsTime)
	a.cs.facts(csCtx)
	csCancel()
	st := a.cs.full()
	info.CrowdSec = &st
	req.CrowdSec, req.CrowdSecEmpty, csHash = a.cs.report()
	req.CrowdSecAlerts = a.cs.takeAlerts()

	sysCtx, sysCancel := context.WithTimeout(ctx, serverTime)
	defer sysCancel()
	a.guard.rates(sysCtx) // finds the table and its lists
	a.guard.poll(sysCtx)
	if !a.guard.off {
		gs := a.guard.status
		a.protect.status(&gs)
		gs.Foreign, gs.Flood = exists(rooted(rntGuardUnit)), true
		info.Guard = &gs
	}
	req.Guard = a.guard.report()
	info.Torrent, req.Torrent = a.tor.status(), a.tor.take()
	info.Remnanode = a.watch.status(sysCtx)
	req.Job = a.jobs.report()
	// A job that ended goes out with the server as it left it.
	if req.Job != nil && req.Job.Status != nodeproto.JobRunning {
		a.sysDirty.Store(true)
	}
	info.System = a.systemInfo(sysCtx)
	info.Packages, req.Packages, pkgsGen = a.pkgs.report()
	req.Certs = a.certReport()
	if a.xray != nil {
		req.Xray, req.XrayErrors = a.xray.take()
	}
	a.mu.Lock()
	req.Samples = append([]nodeproto.Metrics(nil), a.pending...)
	a.mu.Unlock()
	req.Out, req.Unbanned, req.Info = a.out.report(), a.unbanned, info
	return req, pkgsGen, csHash
}

// sync sends what has gathered and returns when to sync next.
func (a *Agent) sync(ctx context.Context, failures *int) time.Duration {
	req, pkgsGen, csHash := a.gather(ctx)
	rctx, cancel := context.WithTimeout(ctx, requestTime)
	res, err := a.client.Sync(rctx, req)
	cancel()
	if err != nil {
		if a.xray != nil {
			a.xray.putBack(req.Xray, req.XrayErrors)
		}
		a.cs.putBackAlerts(req.CrowdSecAlerts)
		a.tor.putBack(req.Torrent)
		*failures++
		var se *StatusError
		if errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden) {
			a.log.Error("панель не принимает агента: нода удалена или токен отозван; подключите заново командой из панели", "err", se.Msg)
			return refusedRetry
		}
		wait := time.Duration(*failures) * 15 * time.Second
		if wait > maxBackoff {
			wait = maxBackoff
		}
		if *failures == 1 || *failures%10 == 0 {
			a.log.Warn("панель недоступна, данные копятся", "err", err, "samples", len(req.Samples), "retry", wait)
		}
		return wait
	}
	if *failures > 0 {
		a.log.Info("связь с панелью восстановлена", "after", *failures)
	}
	*failures = 0
	a.delivered(req.Samples)
	a.cs.sent(csHash)
	a.out.sent(req.Out)
	a.link.sent(req.Breaks)
	a.pkgs.delivered(pkgsGen)
	ctx, cancel = context.WithTimeout(ctx, answerTime)
	defer cancel()
	a.unbanned = a.unban(ctx, res.Unban)
	a.guard.sent(req.Guard)
	job := req.Job
	a.jobs.sent(job)
	if job != nil && job.Kind == nodeproto.JobAgent && job.Status == nodeproto.JobDone && a.replaced.Load() {
		a.restart = true
	}
	a.jobs.take(a.runCtx, res.Job)
	before := a.protect.state()
	a.protect.confirm(ctx)
	a.protect.handle(ctx, res.Guard)
	protectMoved := a.protect.state() != before
	watched := *a.tor.status()
	a.tor.handle(ctx, res.Torrent)
	torrentMoved := *a.tor.status() != watched
	for _, st := range req.Certs {
		if cur := a.certState[st.ID+"/"+st.Target]; cur == st {
			delete(a.certDirty, st.ID+"/"+st.Target)
		}
	}
	interval := time.Duration(res.Interval) * time.Second
	if interval < 5*time.Second || interval > 10*time.Minute {
		interval = defaultInterval
	}
	a.syncCerts(ctx, res.Certs)
	// A new outcome goes to the panel soon, not in half a minute; a job
	// shows its steps as they go.
	if len(a.certDirty) > 0 {
		interval = 3 * time.Second
	}
	if a.jobs.busy() {
		interval = jobPollFast
	}
	// The panel hears at once that a protection is applied or confirmed.
	if protectMoved || torrentMoved || len(a.unbanned) > 0 {
		interval = 3 * time.Second
	}
	return interval
}

// Run works until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	a.log.Info("агент запущен", "panel", a.cfg.Panel, "node", a.cfg.NodeID, "mode", a.cfg.Mode)
	a.runCtx = ctx
	dir := a.xrayLogDir()
	a.xray = &xrayLogs{
		access: &tailer{path: rooted(dir + "/access.log")},
		errs:   &tailer{path: rooted(dir + "/error.log")},
		now:    a.now,
		visit:  a.tor.visit,
		pace:   a.tor.pace,
	}
	probeLeftovers()
	go a.xray.run(ctx)
	go a.sampleLoop(ctx)
	go a.nearby.run(ctx)
	go a.waitLoop(ctx)
	go a.out.run(ctx)
	go a.link.run(ctx)
	go a.tor.run(ctx)
	go a.keepLoop(ctx)
	go a.packagesLoop(ctx)
	go a.imagesLoop(ctx)
	ports := time.NewTicker(sampleEvery)
	defer ports.Stop()
	// The first report goes out soon, so the node shows up at once.
	next := time.NewTimer(sampleEvery + time.Second)
	defer next.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ports.C:
			pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			a.protect.syncPorts(pctx)
			cancel()
		case <-a.wake:
			next.Reset(0)
		case <-next.C:
			next.Reset(a.sync(ctx, &failures))
			if a.restart {
				// systemd (Restart=always) starts the new build in a few seconds.
				a.log.Info("агент обновлён, перезапуск")
				return nil
			}
		}
	}
}
