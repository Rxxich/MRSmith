package server

import (
	"encoding/json"
	"os"
	"testing"

	"mrsmith/internal/nodeproto"
)

func TestUpdateAllAgents(t *testing.T) {
	e := newEnv(t, "/")
	if r, _ := e.do("POST", "/api/nodes/agents", nil, nil); r.StatusCode != 401 && r.StatusCode != 403 {
		t.Fatalf("without a sign-in: %d", r.StatusCode)
	}
	e.login("/")
	if err := os.MkdirAll(e.cfg.AgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.cfg.AgentDir+"/mrsmith-agent-linux-amd64", []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The panel's version is "test".
	info := func(host, agent, mode, arch string) nodeproto.Info {
		return nodeproto.Info{Hostname: host, Agent: agent, Mode: mode, Arch: arch}
	}
	tokens, ids := map[string]string{}, map[string]string{}
	sync := func(in nodeproto.Info, job *nodeproto.JobState) *nodeproto.Job {
		t.Helper()
		r, b := e.agentDo(nodeproto.PathSync, tokens[in.Hostname], nodeproto.SyncRequest{Info: in, Job: job})
		var res nodeproto.SyncResponse
		if err := json.Unmarshal(b, &res); err != nil || r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", in.Hostname, r.StatusCode, b)
		}
		return res.Job
	}
	all := []nodeproto.Info{
		info("old", "1.0", nodeproto.ModeManage, "amd64"),
		info("old2", "1.0", nodeproto.ModeManage, "amd64"),
		info("same", "test", nodeproto.ModeManage, "amd64"),
		info("watch", "1.0", nodeproto.ModeObserve, "amd64"),
		info("arm", "1.0", nodeproto.ModeManage, "arm64"),
		info("busy", "1.0", nodeproto.ModeManage, "amd64"),
	}
	for _, in := range all {
		n := e.enrollNode(in.Hostname)
		tokens[in.Hostname], ids[in.Hostname] = n.Token, n.NodeID
		sync(in, nil)
	}
	if r, b := e.do("POST", "/api/nodes/"+ids["busy"]+"/jobs", map[string]any{"kind": "restart"}, nil); r.StatusCode != 200 {
		t.Fatalf("a job: %d %s", r.StatusCode, b)
	}
	states := func(method string) map[string]string {
		t.Helper()
		r, b := e.do(method, "/api/nodes/agents", nil, nil)
		var res struct {
			Version string
			Nodes   []struct{ Name, State, Error, Step string }
		}
		if err := json.Unmarshal(b, &res); err != nil || r.StatusCode != 200 || res.Version != "test" {
			t.Fatalf("%s: %d %s", method, r.StatusCode, b)
		}
		out := map[string]string{}
		for _, n := range res.Nodes {
			out[n.Name] = n.State + n.Error + n.Step
		}
		return out
	}
	is := func(got map[string]string, want map[string]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("%s is %q, want %q", k, got[k], v)
			}
		}
	}
	is(states("GET"), map[string]string{"old": "ready", "old2": "ready", "watch": "observe", "arm": "nobuild", "busy": "busy"})
	is(states("POST"), map[string]string{"old": "queued", "old2": "queued", "watch": "observe", "arm": "nobuild", "busy": "busy"})
	is(states("POST"), map[string]string{"old": "queued", "old2": "queued", "watch": "observe", "arm": "nobuild", "busy": "busy"})

	// One goes well, the other does not and is tried again.
	one, two := sync(all[0], nil), sync(all[1], nil)
	if one == nil || one.Kind != nodeproto.JobAgent || two == nil || two.Kind != nodeproto.JobAgent {
		t.Fatalf("the agents got %+v and %+v", one, two)
	}
	if j := sync(all[3], nil); j != nil {
		t.Fatalf("a node that is only watched got %+v", j)
	}
	st := nodeproto.JobState{ID: one.ID, Kind: one.Kind, Status: nodeproto.JobRunning, Steps: []nodeproto.JobStep{{Title: "step", Status: nodeproto.StepRun}}}
	sync(all[0], &st)
	sync(all[1], &nodeproto.JobState{ID: two.ID, Kind: two.Kind, Status: nodeproto.JobFailed, Error: "no room"})
	is(states("GET"), map[string]string{"old": "runningstep", "old2": "failedno room", "watch": "observe", "arm": "nobuild", "busy": "busy"})
	st.Status = nodeproto.JobDone
	sync(all[0], &st)
	is(states("POST"), map[string]string{"old": "restart", "old2": "queued", "watch": "observe", "arm": "nobuild", "busy": "busy"})
	all[0].Agent = "test"
	sync(all[0], nil)
	if got := states("GET"); got["old"] != "done" {
		t.Fatalf("after the restart: %v", got)
	}
}
