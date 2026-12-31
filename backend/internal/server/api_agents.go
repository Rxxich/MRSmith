package server

import (
	"net/http"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
)

// What may become of the agent of a node when all are updated.
const (
	agentReady   = "ready"   // it can be updated now
	agentFailed  = "failed"  // the last try did not work out, another may
	agentQueued  = "queued"  // the agent has yet to take the job
	agentRunning = "running" // it works on it
	agentRestart = "restart" // it is replaced and starts anew
	agentDone    = "done"
	agentBusy    = "busy"    // the node has another job
	agentWaiting = "waiting" // the panel has just started and has not heard from it
	agentOffline = "offline"
	agentObserve = "observe" // it may change nothing on the server
	agentNoBuild = "nobuild" // the panel has none for this processor
)

const (
	// A replaced agent is back within seconds; later it is an old one again.
	agentReturn = 2 * time.Minute
	// How long the outcome of an update is told.
	agentNews = 10 * time.Minute
)

type agentRow struct {
	attentionJob
	Agent string `json:"agent"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// agentRows lists the nodes whose agent is not the panel's version, and those
// updated a moment ago.
func (s *Server) agentRows() ([]agentRow, error) {
	list, err := s.nodes.List()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	jobs, err := s.nodes.RecentJobs(now.Add(-24 * time.Hour))
	if err != nil {
		return nil, err
	}
	last, busy := map[string]nodes.Job{}, map[string]bool{}
	for _, j := range jobs { // the newest first
		if _, ok := last[j.Node]; !ok && j.Kind == nodeproto.JobAgent {
			last[j.Node] = j
		}
		if j.Status == nodes.JobQueued || j.Status == nodeproto.JobRunning {
			busy[j.Node] = true
		}
	}
	out := []agentRow{}
	for _, n := range list {
		if n.Info.Agent == "" {
			continue
		}
		j, tried := last[n.ID]
		ago := now.Sub(j.UpdatedAt)
		row := agentRow{attentionJob: attentionJob{Node: n.ID, Name: n.Name}, Agent: n.Info.Agent}
		sum, _ := s.agentFS.checksum(n.Info.Arch)
		switch old := n.Info.Agent != s.version; {
		case tried && j.Status == nodes.JobQueued:
			row.State = agentQueued
		case tried && j.Status == nodeproto.JobRunning:
			row.attentionJob, row.State = jobProgress(j, n.Name), agentRunning
		case !old && tried && j.Status == nodeproto.JobDone && ago < agentNews:
			row.State = agentDone
		case !old:
			continue
		case tried && j.Status == nodeproto.JobDone && ago < agentReturn:
			row.State = agentRestart
		case n.Waiting:
			row.State = agentWaiting
		case !n.Online:
			row.State = agentOffline
		case n.Info.Mode != nodeproto.ModeManage:
			row.State = agentObserve
		case sum == "":
			row.State = agentNoBuild
		case busy[n.ID]:
			row.State = agentBusy
		case tried && j.Status == nodeproto.JobFailed:
			row.State = agentFailed
			if j.State != nil {
				row.Error = j.State.Error
			}
		default:
			row.State = agentReady
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) handleAgents(w http.ResponseWriter, _ *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	rows, err := s.agentRows()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": s.version, "nodes": rows})
	return nil
}

// handleUpdateAgents gives the job to every node that can take it now.
func (s *Server) handleUpdateAgents(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	rows, err := s.agentRows()
	if err != nil {
		return err
	}
	for _, x := range rows {
		if x.State != agentReady && x.State != agentFailed {
			continue
		}
		// One that got another job meanwhile must not stop the rest.
		if _, err := s.nodes.CreateJob(x.Node, nodes.JobRequest{Kind: nodeproto.JobAgent}); err != nil {
			s.log.Warn("agent not updated", "node", x.Node, "err", err)
		}
	}
	return s.handleAgents(w, r)
}
