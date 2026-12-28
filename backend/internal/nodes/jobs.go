package nodes

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// Job is work for a node agent and what came of it.
type Job struct {
	ID       string                  `json:"id"`
	Node     string                  `json:"node"`
	Kind     string                  `json:"kind"`
	Install  *nodeproto.InstallSpec  `json:"install,omitempty"`
	CrowdSec *nodeproto.CrowdSecSpec `json:"crowdsec,omitempty"`
	Optimize *nodeproto.OptimizeSpec `json:"optimize,omitempty"`
	Probe    *nodeproto.ProbeSpec    `json:"probe,omitempty"`
	SSH      *nodeproto.SSHSpec      `json:"ssh,omitempty"`
	Updates  *nodeproto.UpdatesSpec  `json:"updates,omitempty"`
	Cleanup  *nodeproto.CleanupSpec  `json:"cleanup,omitempty"`
	IPv6     *nodeproto.IPv6Spec     `json:"ipv6,omitempty"`
	Packages *nodeproto.PackagesSpec `json:"packages,omitempty"`
	Core     *nodeproto.CoreSpec     `json:"core,omitempty"`
	Images   *nodeproto.ImagesSpec   `json:"images,omitempty"`
	// Secret is the sealed SECRET_KEY of an install or the key of the
	// CrowdSec console; it never leaves the panel except to the agent, and
	// goes when the job ends.
	Secret    string              `json:"secret,omitempty"`
	Status    string              `json:"status"` // queued, running, done, failed
	State     *nodeproto.JobState `json:"state,omitempty"`
	CreatedAt time.Time           `json:"createdAt"`
	UpdatedAt time.Time           `json:"updatedAt"`
}

const (
	JobQueued = "queued"
	// A job the agent did not take within this time is dropped; a running
	// job without news this long has failed.
	jobPickup   = time.Hour
	jobSilence  = 20 * time.Minute
	jobsPerNode = 30
)

var ErrJobBusy = apperr.New(409, "у ноды уже идёт задание: дождитесь его конца")

// view hides the sealed secret.
func (j Job) view() Job {
	j.Secret = ""
	if j.Install != nil {
		sp := *j.Install
		sp.SecretKey = ""
		j.Install = &sp
	}
	return j
}

// settle marks jobs that will not move any more. An ended one has no use for
// its secret.
func (s *Service) settle(j *Job) bool {
	now := s.now()
	switch {
	case j.Status == JobQueued && now.Sub(j.CreatedAt) > jobPickup:
		j.Status, j.UpdatedAt = nodeproto.JobFailed, now.UTC()
		j.State = &nodeproto.JobState{ID: j.ID, Kind: j.Kind, Status: nodeproto.JobFailed, Error: "агент не забрал задание за час: нода не на связи?", Steps: []nodeproto.JobStep{}}
	case j.Status == nodeproto.JobRunning && now.Sub(j.UpdatedAt) > jobSilence:
		j.Status, j.UpdatedAt = nodeproto.JobFailed, now.UTC()
		if j.State != nil {
			j.State.Status, j.State.Error = nodeproto.JobFailed, "агент перестал сообщать о ходе работы"
		}
	case active(*j) || j.Secret == "":
		return false
	}
	j.Secret = ""
	return true
}

// settled is a job as it stands now; a change is saved.
func (s *Service) settled(j Job) Job {
	if !s.settle(&j) {
		return j
	}
	// The agent may have reported meanwhile, or the job was deleted: only
	// what the database holds is settled.
	cur, err := store.Modify(s.db, store.NodeJobs, j.ID, func(x *Job) error {
		s.settle(x)
		return nil
	})
	if err != nil {
		return j
	}
	return *cur
}

func (s *Service) nodeJobs(node string) ([]Job, error) {
	all, err := store.List[Job](s.db, store.NodeJobs, "")
	if err != nil {
		return nil, err
	}
	out := []Job{}
	for _, j := range all {
		if j.Node == node {
			out = append(out, s.settled(j))
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	return out, nil
}

// working: a job runs on the node, or ended a moment ago (its load is still
// in the samples that come now). crowdsec: one that restarts CrowdSec runs.
func (s *Service) working(node string) (busy, crowdsec bool) {
	list, err := s.nodeJobs(node)
	if err != nil {
		return false, false
	}
	for _, j := range list {
		busy = busy || active(j) || s.now().Sub(j.UpdatedAt) < 30*time.Second
		crowdsec = crowdsec || active(j) && slices.Contains(crowdsecJobs, j.Kind)
	}
	return busy, crowdsec
}

func active(j Job) bool { return j.Status == JobQueued || j.Status == nodeproto.JobRunning }

// JobRequest is work asked of a node: the kind and its parameters.
type JobRequest struct {
	Kind     string
	Install  *nodeproto.InstallSpec
	CrowdSec *nodeproto.CrowdSecSpec
	Optimize *nodeproto.OptimizeSpec
	Probe    *nodeproto.ProbeSpec
	SSH      *nodeproto.SSHSpec
	Updates  *nodeproto.UpdatesSpec
	Cleanup  *nodeproto.CleanupSpec
	IPv6     *nodeproto.IPv6Spec
	Packages *nodeproto.PackagesSpec
	Core     *nodeproto.CoreSpec
	Images   *nodeproto.ImagesSpec
}

// CreateJob queues work for a node. An install takes the saved SECRET_KEY.
func (s *Service) CreateJob(node string, req JobRequest) (*Job, error) {
	n, err := s.get(node)
	if err != nil {
		return nil, err
	}
	if n.Info.Mode != nodeproto.ModeManage {
		return nil, apperr.Bad("агент на этой ноде поставлен в режиме «только наблюдать»: переустановите его с --manage")
	}
	kind, spec, cs := req.Kind, req.Install, req.CrowdSec
	switch kind {
	case nodeproto.JobInstall, nodeproto.JobRestart, nodeproto.JobUpdate, nodeproto.JobLogs, nodeproto.JobCrowdSec, nodeproto.JobAgent:
	case nodeproto.JobOptimize, nodeproto.JobSSH, nodeproto.JobUpdates, nodeproto.JobCleanup, nodeproto.JobProbe:
		if n.Info.System == nil {
			return nil, apperr.Bad("агент этой ноды не умеет настраивать сервер: обновите его")
		}
	case nodeproto.JobIPv6:
		if n.Info.System == nil || n.Info.System.IPv6 == nil {
			return nil, apperr.Bad("агент этой ноды не умеет управлять IPv6: обновите его")
		}
		if req.IPv6 == nil {
			return nil, apperr.Bad("не сказано, выключить IPv6 или включить")
		}
	case nodeproto.JobPackages:
		if n.Info.Packages == nil {
			return nil, apperr.Bad("агент этой ноды не умеет обновлять пакеты: обновите его")
		}
	case nodeproto.JobCore:
		if len(n.Info.NodeImages) == 0 {
			return nil, apperr.Bad("агент этой ноды не умеет обновлять ядро: обновите его")
		}
		if n.Info.Remnanode == nil || !n.Info.Remnanode.CustomCore {
			return nil, apperr.Bad("на этой ноде нет кастомного ядра")
		}
	case nodeproto.JobImages:
		if len(n.Info.NodeImages) == 0 {
			return nil, apperr.Bad("агент этой ноды не умеет проверять образы Docker: обновите его")
		}
	default:
		return nil, apperr.Bad("неизвестное задание")
	}
	list, err := s.nodeJobs(node)
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		if active(j) {
			return nil, ErrJobBusy
		}
	}
	now := s.now().UTC()
	j := Job{ID: store.NewID(), Node: node, Kind: kind, Status: JobQueued, CreatedAt: now, UpdatedAt: now}
	if kind == nodeproto.JobInstall {
		if spec == nil {
			return nil, apperr.Bad("нет параметров установки")
		}
		if r := n.Info.Remnanode; spec.Replace && r != nil && !r.CanReplace {
			return nil, apperr.Bad("агент этой ноды не умеет заменять чужую Remnanode: обновите его")
		}
		if spec.Image != "" && !slices.Contains(n.Info.NodeImages, spec.Image) {
			return nil, apperr.Bad("агент этой ноды не умеет ставить образ %s: обновите его", spec.Image)
		}
		key, err := s.SecretKey()
		if err != nil {
			return nil, err
		}
		if key == "" {
			return nil, apperr.Bad("сначала сохраните SECRET_KEY в «Настройках», вкладка «Ноды»")
		}
		sp := *spec
		sp.SecretKey = ""
		j.Install = &sp
		j.Secret = s.box.Seal([]byte(key), "job/"+j.ID)
	}
	if kind == nodeproto.JobCrowdSec {
		if cs == nil || (cs.Scope != "ssh" && cs.Scope != "all") {
			return nil, apperr.Bad("выберите, где блокировать: только SSH или все порты")
		}
		sp := *cs
		if sp.Enroll != "" {
			if !nodeproto.EnrollKeyOK(sp.Enroll) {
				return nil, apperr.Bad("ключ подключения к консоли CrowdSec: только латиница, цифры и дефис")
			}
			j.Secret = s.box.Seal([]byte(sp.Enroll), "job/"+j.ID)
			sp.Enroll, sp.Name = "", clip(n.Name, 60)
		}
		j.CrowdSec = &sp
	}
	switch kind {
	case nodeproto.JobOptimize:
		sp := nodeproto.OptimizeSpec{}
		if req.Optimize != nil {
			sp = *req.Optimize
		}
		if sp.Rollback {
			sp.Swap = false
		}
		j.Optimize = &sp
	case nodeproto.JobProbe:
		sp := nodeproto.ProbeSpec{}
		if req.Probe != nil {
			sp.Network, sp.Sites, sp.Region, sp.Only = req.Probe.Network, req.Probe.Sites, req.Probe.Region, req.Probe.Only
			if sp.Only && !sp.Sites && !sp.Region {
				return nil, apperr.Bad("не выбрано, что проверять")
			}
		}
		sp.ConntrackPeak = s.conntrackPeak(node)
		j.Probe = &sp
	case nodeproto.JobSSH:
		if req.SSH == nil {
			return nil, apperr.Bad("нет параметров SSH")
		}
		sp, err := CleanSSHSpec(*req.SSH)
		if err != nil {
			return nil, err
		}
		if h := n.Info.System.SSH; sp.AddKey != "" && (h == nil || !h.CanAddKey) {
			return nil, apperr.Bad("агент этой ноды не умеет добавлять ключи: обновите его")
		}
		j.SSH = &sp
	case nodeproto.JobUpdates:
		sp := nodeproto.UpdatesSpec{}
		if req.Updates != nil {
			sp = *req.Updates
		}
		j.Updates = &sp
	case nodeproto.JobCleanup:
		sp := nodeproto.CleanupSpec{}
		if req.Cleanup != nil {
			sp = *req.Cleanup
		}
		j.Cleanup = &sp
	case nodeproto.JobIPv6:
		sp := *req.IPv6
		j.IPv6 = &sp
	case nodeproto.JobPackages:
		sp := nodeproto.PackagesSpec{}
		if req.Packages != nil {
			sp.Names = slices.Compact(slices.Sorted(slices.Values(req.Packages.Names)))
		}
		if len(sp.Names) > nodeproto.MaxPackages {
			return nil, apperr.Bad("не больше %d пакетов за раз", nodeproto.MaxPackages)
		}
		for _, name := range sp.Names {
			if !nodeproto.PackageNameOK(name) {
				return nil, apperr.Bad("неверное имя пакета")
			}
		}
		j.Packages = &sp
	case nodeproto.JobCore:
		sp := nodeproto.CoreSpec{}
		if req.Core != nil {
			sp = *req.Core
		}
		if sp.Tag != "" && !nodeproto.CoreTagRe.MatchString(sp.Tag) {
			return nil, apperr.Bad("тег ядра, например v26.7.29")
		}
		j.Core = &sp
	case nodeproto.JobImages:
		sp := nodeproto.ImagesSpec{}
		if req.Images != nil {
			sp.Names = slices.Compact(slices.Sorted(slices.Values(req.Images.Names)))
		}
		if len(sp.Names) > nodeproto.MaxImages {
			return nil, apperr.Bad("не больше %d контейнеров за раз", nodeproto.MaxImages)
		}
		for _, name := range sp.Names {
			if !nodeproto.ContainerNameRe.MatchString(name) {
				return nil, apperr.Bad("неверное имя контейнера")
			}
		}
		j.Images = &sp
	}
	if err := s.db.Put(store.NodeJobs, j.ID, j); err != nil {
		return nil, err
	}
	// Old jobs of the node go.
	for i, old := range list {
		if i >= jobsPerNode-1 {
			_ = s.db.Delete(store.NodeJobs, old.ID)
		}
	}
	s.log.Info("node job queued", "node", node, "kind", kind, "job", j.ID)
	s.Kick(node)
	v := j.view()
	return &v, nil
}

// conntrackPeak is the most connections the node had in the last month.
func (s *Service) conntrackPeak(node string) int {
	now := s.now()
	list, _, err := s.Window(node, now.Add(-30*24*time.Hour), now)
	if err != nil {
		return 0
	}
	peak := 0
	for i := range list {
		peak = max(peak, int(peakOf(&list[i]).Conntrack))
	}
	return peak
}

// Jobs lists the jobs of a node, newest first.
func (s *Service) Jobs(node string) ([]Job, error) {
	if _, err := s.get(node); err != nil {
		return nil, err
	}
	list, err := s.nodeJobs(node)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = list[i].view()
	}
	return list, nil
}

// Job returns one job of a node.
func (s *Service) Job(node, id string) (*Job, error) {
	var j Job
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	if err := s.db.Get(store.NodeJobs, id, &j); err != nil || j.Node != node {
		if err == nil || errors.Is(err, store.ErrNotFound) {
			return nil, apperr.NotFound("задание не найдено")
		}
		return nil, err
	}
	v := s.settled(j).view()
	return &v, nil
}

// jobForAgent records the agent's report and returns a job to start.
func (s *Service) jobForAgent(node string, report *nodeproto.JobState) *nodeproto.Job {
	if report != nil && store.IsID(report.ID) {
		_, _ = store.Modify(s.db, store.NodeJobs, report.ID, func(j *Job) error {
			if j.Node != node {
				return errUnchanged
			}
			st := cleanJobState(*report)
			j.State, j.UpdatedAt = &st, s.now().UTC()
			switch st.Status {
			case nodeproto.JobRunning, nodeproto.JobDone, nodeproto.JobFailed:
				j.Status = st.Status
			}
			if j.Status != nodeproto.JobRunning && j.Status != JobQueued {
				j.Secret = ""
			}
			return nil
		})
	}
	list, err := s.nodeJobs(node)
	if err != nil {
		return nil
	}
	for _, j := range list {
		if j.Status != JobQueued {
			continue
		}
		out := &nodeproto.Job{ID: j.ID, Kind: j.Kind, CrowdSec: j.CrowdSec, Optimize: j.Optimize, Probe: j.Probe, SSH: j.SSH, Updates: j.Updates, Cleanup: j.Cleanup, IPv6: j.IPv6, Packages: j.Packages, Core: j.Core, Images: j.Images}
		if j.Install != nil {
			key, err := s.box.Open(j.Secret, "job/"+j.ID)
			if err != nil {
				s.log.Warn("job secret unreadable", "job", j.ID, "err", err)
				return nil
			}
			sp := *j.Install
			sp.SecretKey = string(key)
			out.Install = &sp
		}
		if j.CrowdSec != nil && j.Secret != "" {
			key, err := s.box.Open(j.Secret, "job/"+j.ID)
			if err != nil {
				s.log.Warn("job secret unreadable", "job", j.ID, "err", err)
				return nil
			}
			sp := *j.CrowdSec
			sp.Enroll = string(key)
			out.CrowdSec = &sp
		}
		return out
	}
	return nil
}

// CleanSSHSpec checks the wanted sshd ports; a rollback needs nothing else.
func CleanSSHSpec(sp nodeproto.SSHSpec) (nodeproto.SSHSpec, error) {
	if sp.Rollback {
		return nodeproto.SSHSpec{Rollback: true}, nil
	}
	if len(sp.Ports) > nodeproto.MaxSSHPorts {
		return sp, apperr.Bad("не больше %d портов SSH", nodeproto.MaxSSHPorts)
	}
	if sp.AddKey != "" {
		line, _, err := nodeproto.ParseSSHKey(sp.AddKey)
		if err != nil {
			return sp, apperr.Bad("%s", err.Error())
		}
		sp.AddKey, sp.KeyUser = line, strings.TrimSpace(sp.KeyUser)
		if sp.KeyUser == "" {
			sp.KeyUser = "root"
		}
		if !nodeproto.SSHUserRe.MatchString(sp.KeyUser) {
			return sp, apperr.Bad("имя пользователя: строчные латинские буквы, цифры, точка, _ и -")
		}
	} else {
		sp.KeyUser = ""
	}
	seen := map[int]bool{}
	var ports []int
	for _, p := range sp.Ports {
		switch {
		case p < 1 || p > 65535:
			return sp, apperr.Bad("порт SSH %d: нужен от 1 до 65535", p)
		case p == 80 || p == 443:
			return sp, apperr.Bad("порт %d занят nginx ноды", p)
		case seen[p]:
			continue
		}
		seen[p] = true
		ports = append(ports, p)
	}
	sort.Ints(ports)
	sp.Ports = ports
	return sp, nil
}

func cleanJobState(st nodeproto.JobState) nodeproto.JobState {
	st.Error = clip(st.Error, 1000)
	if len(st.Output) > 160<<10 {
		st.Output = st.Output[len(st.Output)-160<<10:]
	}
	if len(st.Steps) > 40 {
		st.Steps = st.Steps[:40]
	}
	for i := range st.Steps {
		p := &st.Steps[i]
		p.Name, p.Title, p.Note, p.Status = clip(p.Name, 40), clip(p.Title, 200), clip(p.Note, 800), clip(p.Status, 10)
	}
	return st
}

// dropJobs drops the jobs of a node: all, or those which says.
func (s *Service) dropJobs(node string, which func(Job) bool) {
	all, err := store.List[Job](s.db, store.NodeJobs, "")
	if err != nil {
		return
	}
	for _, j := range all {
		if j.Node == node && (which == nil || which(j)) {
			_ = s.db.Delete(store.NodeJobs, j.ID)
		}
	}
}
