package nodes

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestUnbanQueue(t *testing.T) {
	s, now := newService(t)
	code, _, _ := s.CreateCode()
	info := nodeproto.Info{Hostname: "de-1", Agent: "1.1.0", Mode: "manage"}
	res, err := s.Enroll(code, info, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	id := res.NodeID
	if err := s.Unban(id, "not-an-ip"); err == nil {
		t.Fatal("a wrong address must be refused")
	}
	if err := s.Unban(id, "198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	out, err := s.Sync(id, nodeproto.SyncRequest{Info: info}, "203.0.113.5")
	if err != nil || len(out.Unban) != 1 || out.Unban[0] != "198.51.100.7" {
		t.Fatalf("the agent must be asked to unban: %+v %v", out, err)
	}
	// asked again until the agent says it is done
	out, _ = s.Sync(id, nodeproto.SyncRequest{Info: info}, "203.0.113.5")
	if len(out.Unban) != 1 {
		t.Fatalf("still waiting: %+v", out.Unban)
	}
	out, _ = s.Sync(id, nodeproto.SyncRequest{Info: info, Unbanned: []string{"198.51.100.7"}}, "203.0.113.5")
	if len(out.Unban) != 0 || len(s.Unbanning(id)) != 0 {
		t.Fatalf("done means done: %+v", out.Unban)
	}
	// a request a node never takes is dropped after a while
	s.Unban(id, "198.51.100.8")
	*now = now.Add(unbanWait + time.Minute)
	if out, _ = s.Sync(id, nodeproto.SyncRequest{Info: info}, "203.0.113.5"); len(out.Unban) != 0 {
		t.Fatalf("a stale request must go: %+v", out.Unban)
	}
	// observe mode: no unban from the panel
	info.Mode = "observe"
	s.Sync(id, nodeproto.SyncRequest{Info: info}, "203.0.113.5")
	if err := s.Unban(id, "198.51.100.9"); err == nil {
		t.Fatal("observe mode must refuse")
	}
}
