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
)

// Agent samples the server and reports to the panel.
type Agent struct {
	cfg    *Config
	client *Client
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
	// replaced: a new build of the agent is in place; it starts once the
	// panel has heard the job ended (restart then).
	replaced atomic.Bool
	restart  bool
	// docker: nginx containers with certificates, looked up now and then.
	docker *dockerCache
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
	a.protect = newProtector(a)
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

// sync sends what has gathered and returns when to sync next.
func (a *Agent) sync(ctx context.Context, failures *int) time.Duration {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	info := a.col.Info()
	info.Targets = a.targetInfo()
	info.Xray = a.xrayStatus()
	info.Addrs = publicAddrs()
	csCtx, csCancel := context.WithTimeout(ctx, 20*time.Second)
	a.cs.poll(csCtx)
	csCancel()
	csCtx, csCancel = context.WithTimeout(ctx, 20*time.Second)
	a.cs.pollAlerts(csCtx)
	csCancel()
	csCtx, csCancel = context.WithTimeout(ctx, 20*time.Second)
	a.cs.syncFull(csCtx)
	csCancel()
	csCtx, csCancel = context.WithTimeout(ctx, 30*time.Second)
	a.cs.facts(csCtx)
	csCancel()
	st := a.cs.full()
	info.CrowdSec = &st
	decisions, noDecisions, csHash := a.cs.report()
	alerts := a.cs.takeAlerts()
	a.guard.rates(ctx) // finds the table and its lists
	a.guard.poll(ctx)
	if !a.guard.off {
		gs := a.guard.status
		a.protect.status(&gs)
		gs.Foreign, gs.Flood = exists(rooted(rntGuardUnit)), true
		info.Guard = &gs
	}
	guard := a.guard.report()
	info.Remnanode = a.watch.status(ctx)
	job := a.jobs.report()
	// A job that ended goes out with the server as it left it.
	if job != nil && job.Status != nodeproto.JobRunning {
		a.sysDirty.Store(true)
	}
	sysCtx, sysCancel := context.WithTimeout(ctx, 30*time.Second)
	info.System = a.systemInfo(sysCtx)
	sysCancel()
	var pkgs *nodeproto.PackageList
	var pkgsGen int
	info.Packages, pkgs, pkgsGen = a.pkgs.report()
	report := a.certReport()
	var windows []nodeproto.XrayWindow
	var xerrs []nodeproto.LogLine
	if a.xray != nil {
		windows, xerrs = a.xray.take()
	}
	a.mu.Lock()
	samples := append([]nodeproto.Metrics(nil), a.pending...)
	a.mu.Unlock()
	outs := a.out.report()
	res, err := a.client.Sync(ctx, nodeproto.SyncRequest{
		Info: info, Samples: samples, Certs: report, Xray: windows, XrayErrors: xerrs,
		CrowdSec: decisions, CrowdSecEmpty: noDecisions, CrowdSecAlerts: alerts, Guard: guard, Job: job,
		Unbanned: a.unbanned, Out: outs, Packages: pkgs,
	})
	if err != nil {
		if a.xray != nil {
			a.xray.putBack(windows, xerrs)
		}
		a.cs.putBackAlerts(alerts)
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
			a.log.Warn("панель недоступна, данные копятся", "err", err, "samples", len(samples), "retry", wait)
		}
		return wait
	}
	if *failures > 0 {
		a.log.Info("связь с панелью восстановлена", "after", *failures)
	}
	*failures = 0
	a.delivered(samples)
	a.cs.sent(csHash)
	a.out.sent(outs)
	a.pkgs.delivered(pkgsGen)
	a.unbanned = a.unban(ctx, res.Unban)
	a.guard.sent(guard)
	a.jobs.sent(job)
	if job != nil && job.Kind == nodeproto.JobAgent && job.Status == nodeproto.JobDone && a.replaced.Load() {
		a.restart = true
	}
	a.jobs.take(a.runCtx, res.Job)
	before := a.protect.state()
	a.protect.confirm(ctx)
	a.protect.handle(ctx, res.Guard)
	protectMoved := a.protect.state() != before
	for _, st := range report {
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
	if protectMoved || len(a.unbanned) > 0 {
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
	}
	probeLeftovers()
	go a.xray.run(ctx)
	go a.sampleLoop(ctx)
	go a.waitLoop(ctx)
	go a.out.run(ctx)
	go a.keepLoop(ctx)
	go a.packagesLoop(ctx)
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
