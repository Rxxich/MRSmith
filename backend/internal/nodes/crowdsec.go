package nodes

import (
	"time"

	"mrsmith/internal/nodeproto"
)

// CrowdSec and its bouncer restart several times while they are set up, and
// the agent reports every two seconds then. What it sees in between is no
// failure: the panel calls it one only when it lasts.

const crowdsecGrace = 2 * time.Minute

// crowdsecJobs restart CrowdSec.
var crowdsecJobs = []string{nodeproto.JobCrowdSec, nodeproto.JobInstall, nodeproto.JobOptimize, nodeproto.JobPackages}

// crowdsecDown: it is installed and does not work. Agents before 1.1.1 do
// not say that it is installed.
func crowdsecDown(cs *nodeproto.CrowdSecStatus) bool {
	return cs != nil && cs.Installed && (!cs.Ready || !cs.Bouncer)
}

// crowdsec notes since when CrowdSec fails; the time of a job (busy) does
// not count.
func (l *live) crowdsec(cs *nodeproto.CrowdSecStatus, busy bool, now time.Time) {
	switch {
	case !crowdsecDown(cs):
		l.csDown = time.Time{}
	case busy || l.csDown.IsZero():
		l.csDown = now
	}
}

// settling marks a failure too young to be one.
func (l *live) settling(cs *nodeproto.CrowdSecStatus, now time.Time) *nodeproto.CrowdSecStatus {
	if !crowdsecDown(cs) || l.csDown.IsZero() || now.Sub(l.csDown) >= crowdsecGrace {
		return cs
	}
	out := *cs
	out.Settling = true
	return &out
}
