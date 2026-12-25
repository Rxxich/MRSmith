package agent

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const tcpTable = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:01BB 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0 100 0 0 10 0
   1: 0100000A:01BB 08080808:C350 01 00000000:00000000 00:00000000 00000000     0        0 2 1 0 100 0 0 10 0
   2: 0100000A:9C40 08080808:01BB 01 00000000:00000000 00:00000000 00000000     0        0 3 1 0 100 0 0 10 0
   3: 0100000A:9C41 08080808:01BB 06 00000000:00000000 03:00000000 00000000     0        0 0 3 0
   4: 0100000A:9C42 08080808:0050 06 00000000:00000000 03:00000000 00000000     0        0 0 3 0
   5: 0100000A:9C43 01010101:01BB 02 00000000:00000000 00:00000000 00000000     0        0 5 1 0 100 0 0 10 0
   6: 0100000A:9C44 0200000A:01BB 01 00000000:00000000 00:00000000 00000000     0        0 6 1 0 100 0 0 10 0
   7: 0100000A:9C45 04030201:01BB 01 00000000:00000000 00:00000000 00000000     0        0 7 1 0 100 0 0 10 0
`

const tcp6Table = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: B80D0120000000000000000001000000:9C46 0068012A15480000000000008C200000:01BB 01 00000000:00000000 00:00000000 00000000     0        0 8 1 0 100 0 0 10 0
   1: 0000000000000000FFFF00000100000A:9C47 0000000000000000FFFF000004040808:01BB 01 00000000:00000000 00:00000000 00000000     0        0 9 1 0 100 0 0 10 0
`

func TestOutgoing(t *testing.T) {
	old := procRoot
	procRoot = t.TempDir() + "/"
	defer func() { procRoot = old }()
	os.MkdirAll(filepath.Join(procRoot, "proc/net"), 0o755)
	os.WriteFile(filepath.Join(procRoot, "proc/net/tcp"), []byte(tcpTable), 0o644)
	os.WriteFile(filepath.Join(procRoot, "proc/net/tcp6"), []byte(tcp6Table), 0o644)
	got := outgoing(nil, map[netip.Addr]bool{netip.MustParseAddr("1.2.3.4"): true})
	want := []string{"8.8.8.8:443", "8.8.8.8:443", "8.8.8.8:80", "[2a01:6800:4815::208c]:443", "8.8.4.4:443"}
	if len(got) != len(want) {
		t.Fatalf("got %d: %v", len(got), got)
	}
	for i, c := range got {
		if i != 3 && c.peer.String() != want[i] {
			t.Errorf("%d: %s, want %s", i, c.peer, want[i])
		}
	}
	if !got[3].peer.Addr().Is6() || got[3].peer.Port() != 443 {
		t.Errorf("v6: %s", got[3].peer)
	}
}

func TestOutPause(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		time.Millisecond:       5 * time.Second,
		50 * time.Millisecond:  10 * time.Second,
		900 * time.Millisecond: time.Minute,
	} {
		if got := outPause(took); got != want {
			t.Errorf("%s: %s, want %s", took, got, want)
		}
	}
}

func TestOutboundWindows(t *testing.T) {
	old := procRoot
	procRoot = t.TempDir() + "/"
	defer func() { procRoot = old }()
	os.MkdirAll(filepath.Join(procRoot, "proc/net"), 0o755)
	os.WriteFile(filepath.Join(procRoot, "proc/net/tcp"), []byte(tcpTable), 0o644)

	now := time.Date(2026, 12, 22, 10, 1, 0, 0, time.UTC)
	o := newOutbound("http://127.0.0.1:8082", func() time.Time { return now })
	if o.report() != nil {
		t.Fatal("nothing seen yet")
	}
	o.look(context.Background())
	now = now.Add(20 * time.Second)
	o.look(context.Background()) // the same connections count once
	r := o.report()
	if len(r) != 1 || !r[0].From.Equal(now.Truncate(5*time.Minute)) || !r[0].At.Equal(now) || len(r[0].Peers) != 2 {
		t.Fatalf("window: %+v", r)
	}
	if p := r[0].Peers[0]; p.IP != "8.8.8.8" || p.N != 3 || p.Port != 443 {
		t.Fatalf("peer: %+v", p)
	}
	if r[0].Peers[0].S != 80 {
		t.Fatalf("last seen 80 s into the window, got %d", r[0].Peers[0].S)
	}
	o.sent(r) // the current window stays
	now = now.Add(5 * time.Minute)
	o.look(context.Background())
	r = o.report()
	if len(r) != 2 || len(o.done) != 1 {
		t.Fatalf("windows: %+v", r)
	}
	o.sent(r)
	if r = o.report(); len(r) != 1 {
		t.Fatalf("after sent: %+v", r)
	}
}
