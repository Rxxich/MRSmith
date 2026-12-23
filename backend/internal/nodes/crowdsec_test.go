package nodes

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestCrowdSecSettling(t *testing.T) {
	s, now := newService(t)
	code, _, err := s.CreateCode()
	if err != nil {
		t.Fatal(err)
	}
	info := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage}
	res, err := s.Enroll(code, info, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	id := res.NodeID
	// report syncs after d and returns what the pages get
	report := func(d time.Duration, cs nodeproto.CrowdSecStatus, job *nodeproto.JobState) *nodeproto.CrowdSecStatus {
		t.Helper()
		*now = now.Add(d)
		in := info
		in.CrowdSec = &cs
		if _, err := s.Sync(id, nodeproto.SyncRequest{Info: in, Job: job}, "203.0.113.5"); err != nil {
			t.Fatal(err)
		}
		v, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Info.CrowdSec
	}
	down := nodeproto.CrowdSecStatus{Installed: true, Note: "LAPI недоступен"}
	noBouncer := nodeproto.CrowdSecStatus{Installed: true, Ready: true}
	works := nodeproto.CrowdSecStatus{Installed: true, Ready: true, Bouncer: true}

	// a slow install: nothing it breaks on the way is a failure
	job, err := s.CreateJob(id, JobRequest{Kind: nodeproto.JobCrowdSec, CrowdSec: &nodeproto.CrowdSecSpec{Scope: "all"}})
	if err != nil {
		t.Fatal(err)
	}
	running := &nodeproto.JobState{ID: job.ID, Kind: job.Kind, Status: nodeproto.JobRunning}
	for i := range 10 {
		cs := down
		if i%2 == 1 {
			cs = noBouncer
		}
		if got := report(time.Minute, cs, running); !got.Settling {
			t.Fatalf("report %d of the install: %+v", i, got)
		}
	}
	done := &nodeproto.JobState{ID: job.ID, Kind: job.Kind, Status: nodeproto.JobDone}
	if got := report(2*time.Second, noBouncer, done); !got.Settling {
		t.Fatalf("right after the install: %+v", got)
	}
	if got := report(30*time.Second, works, nil); got.Settling || !got.Bouncer {
		t.Fatalf("it works: %+v", got)
	}

	// a failure that lasts is one, whatever the agent says about it
	lying := down
	lying.Settling = true
	if got := report(time.Hour, lying, nil); !got.Settling {
		t.Fatalf("a restart: %+v", got)
	}
	if got := report(crowdsecGrace, lying, nil); got.Settling {
		t.Fatalf("a failure for two minutes: %+v", got)
	}
	// ... and stays one when the panel restarts
	again, err := New(s.db, s.box, s.log)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	again.now = s.now
	s = again
	if got := report(time.Second, down, nil); got.Settling {
		t.Fatalf("an old failure after a restart of the panel: %+v", got)
	}
	// not installed is no failure
	if got := report(time.Second, nodeproto.CrowdSecStatus{Note: "CrowdSec не установлен"}, nil); got.Settling {
		t.Fatalf("not installed: %+v", got)
	}
}
