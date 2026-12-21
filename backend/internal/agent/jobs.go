package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// Jobs are named pieces of work from the panel (install, restart, update,
// logs). Each runs once; its state is kept on disk so a restart of the
// agent neither repeats nor forgets it.
const (
	jobsDir     = "/var/lib/mrsmith-agent/jobs"
	jobKeep     = 30 * 24 * time.Hour
	jobPollFast = 2 * time.Second
)

var jobIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

type jobFile struct {
	State    nodeproto.JobState `json:"state"`
	Reported bool               `json:"reported"`
}

type jobs struct {
	mu      sync.Mutex
	manage  bool
	now     func() time.Time
	log     interface{ Warn(string, ...any) }
	known   map[string]bool // job ids run here (done or running)
	cur     *jobFile        // the job at hand: running, or ended and not reported
	running bool
	// run does the work; tests replace it.
	run func(ctx context.Context, job nodeproto.Job, st *stepper) error
}

func newJobs(manage bool, now func() time.Time, log interface{ Warn(string, ...any) }) *jobs {
	j := &jobs{manage: manage, now: now, log: log, known: map[string]bool{}}
	j.load()
	return j
}

// load reads the jobs of earlier runs. One that was running when the agent
// stopped has failed.
func (j *jobs) load() {
	dir := rooted(jobsDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !jobIDRe.MatchString(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var f jobFile
		if err != nil || json.Unmarshal(raw, &f) != nil {
			continue
		}
		if j.now().Sub(f.State.Started) > jobKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
			continue
		}
		j.known[id] = true
		if f.State.Status == nodeproto.JobRunning {
			f.State.Status, f.State.Error, f.State.Finished = nodeproto.JobFailed, "агент перезапустился во время работы", j.now().UTC()
			for i := range f.State.Steps {
				if f.State.Steps[i].Status == nodeproto.StepRun {
					f.State.Steps[i].Status = nodeproto.StepFail
				}
			}
			f.Reported = false
			j.save(&f)
		}
		if !f.Reported && (j.cur == nil || f.State.Started.After(j.cur.State.Started)) {
			cp := f
			j.cur = &cp
		}
	}
}

func (j *jobs) save(f *jobFile) {
	dir := rooted(jobsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		j.log.Warn("состояние задания не сохранено", "err", err)
		return
	}
	raw, _ := json.Marshal(f)
	tmp := filepath.Join(dir, f.State.ID+".json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, filepath.Join(dir, f.State.ID+".json"))
	}
}

// take starts a job from the panel unless it ran here already.
func (j *jobs) take(ctx context.Context, job *nodeproto.Job) {
	if job == nil || !jobIDRe.MatchString(job.ID) {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.known[job.ID] || j.running {
		return
	}
	j.known[job.ID] = true
	now := j.now().UTC()
	f := &jobFile{State: nodeproto.JobState{ID: job.ID, Kind: job.Kind, Status: nodeproto.JobRunning, Started: now, Steps: []nodeproto.JobStep{}}}
	j.cur = f
	if !j.manage {
		f.State.Status, f.State.Finished = nodeproto.JobFailed, now
		f.State.Error = "агент поставлен в режиме «только наблюдать»: панель не может ставить и менять программы на этой ноде"
		j.save(f)
		return
	}
	j.running = true
	j.save(f)
	go j.work(ctx, *job, f)
}

func (j *jobs) work(ctx context.Context, job nodeproto.Job, f *jobFile) {
	st := &stepper{j: j, f: f}
	run := j.run
	err := func() (err error) {
		if run == nil {
			return errors.New("агент не умеет выполнять задания")
		}
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("сбой агента: %v", r)
			}
		}()
		return run(ctx, job, st)
	}()
	j.mu.Lock()
	defer j.mu.Unlock()
	f.State.Finished = j.now().UTC()
	if err != nil {
		f.State.Status, f.State.Error = nodeproto.JobFailed, err.Error()
		for i := range f.State.Steps {
			s := &f.State.Steps[i]
			if s.Status == nodeproto.StepRun {
				s.Status, s.Ended = nodeproto.StepFail, f.State.Finished
			}
		}
	} else {
		f.State.Status = nodeproto.JobDone
	}
	j.running = false
	j.save(f)
}

// report returns the state to send: while running, and once after the end.
func (j *jobs) report() *nodeproto.JobState {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cur == nil || j.cur.Reported {
		return nil
	}
	st := j.cur.State
	st.Steps = append([]nodeproto.JobStep{}, st.Steps...) // [] not null: older panels expect a list
	return &st
}

// sent marks a final state as delivered.
func (j *jobs) sent(st *nodeproto.JobState) {
	if st == nil || st.Status == nodeproto.JobRunning {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cur != nil && j.cur.State.ID == st.ID && j.cur.State.Status == st.Status {
		j.cur.Reported = true
		j.save(j.cur)
	}
}

// installing: an install runs now (it puts the node's certificate itself).
func (j *jobs) installing() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running && j.cur != nil && j.cur.State.Kind == nodeproto.JobInstall
}

func (j *jobs) busy() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running || (j.cur != nil && !j.cur.Reported)
}

// stepper records the steps of a job as they go.
type stepper struct {
	j *jobs
	f *jobFile
}

// plan lists the steps ahead, so the panel shows them all from the start.
func (s *stepper) plan(steps ...[2]string) {
	s.j.mu.Lock()
	defer s.j.mu.Unlock()
	for _, st := range steps {
		s.f.State.Steps = append(s.f.State.Steps, nodeproto.JobStep{Name: st[0], Title: st[1], Status: nodeproto.StepWait})
	}
	s.j.save(s.f)
}

func (s *stepper) set(name, status, note string) {
	s.j.mu.Lock()
	defer s.j.mu.Unlock()
	now := s.j.now().UTC()
	for i := range s.f.State.Steps {
		st := &s.f.State.Steps[i]
		if st.Name != name {
			continue
		}
		st.Status = status
		if note != "" || status == nodeproto.StepRun {
			st.Note = clean(note, 600)
		}
		switch status {
		case nodeproto.StepRun:
			st.Started = now
		case nodeproto.StepOK, nodeproto.StepFail, nodeproto.StepSkip:
			st.Ended = now
		}
		s.j.save(s.f)
		return
	}
}

// do runs one step of the plan.
func (s *stepper) do(name string, fn func() (string, error)) error {
	s.set(name, nodeproto.StepRun, "")
	note, err := fn()
	if errors.Is(err, errSkip) {
		s.set(name, nodeproto.StepSkip, note)
		return nil
	}
	if err != nil {
		s.set(name, nodeproto.StepFail, err.Error())
		return err
	}
	s.set(name, nodeproto.StepOK, note)
	return nil
}

func (s *stepper) skip(name, note string) { s.set(name, nodeproto.StepSkip, note) }

func (s *stepper) output(text string) {
	s.j.mu.Lock()
	defer s.j.mu.Unlock()
	s.f.State.Output = text
	s.j.save(s.f)
}

var errSkip = errors.New("skip")

// runCmd runs a fixed command and returns its output; a failure carries the
// last lines of it. Tests replace it.
var runCmd = func(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return string(out), fmt.Errorf("%s: не уложилось в %s", name, timeout)
		}
		return string(out), fmt.Errorf("%s %s: %v: %s", name, strings.Join(firstN(args, 3), " "), err, tail(string(out), 6))
	}
	return string(out), nil
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// tail keeps the last n non-empty lines.
func tail(s string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
