package nodes

import (
	"testing"

	"mrsmith/internal/nodeproto"
)

// A minute average keeps the details the charts open: CPU parts, cores,
// cache, disk and interfaces; samples of older agents leave them out.
func TestAverageDetails(t *testing.T) {
	a := Average([]nodeproto.Metrics{
		{CPUParts: &nodeproto.CPUParts{User: 10, System: 4}, Cores: []float64{20, 0}, MemCache: 100, DiskRead: 10,
			Ifaces: map[string]nodeproto.IfaceRate{"eth0": {Rx: 100, Tx: 50}}},
		{CPUParts: &nodeproto.CPUParts{User: 20, System: 2}, Cores: []float64{40, 10}, MemCache: 300, DiskRead: 30,
			Ifaces: map[string]nodeproto.IfaceRate{"eth0": {Rx: 300, Tx: 150}}},
		{}, // an older agent
	})
	if a.CPUParts == nil || a.CPUParts.User != 15 || a.CPUParts.System != 3 {
		t.Fatalf("parts: %+v", a.CPUParts)
	}
	if len(a.Cores) != 2 || a.Cores[0] != 30 || a.Cores[1] != 5 {
		t.Fatalf("cores: %v", a.Cores)
	}
	if a.MemCache != 133 || a.DiskRead != 13 || a.Ifaces["eth0"].Rx != 133 {
		t.Fatalf("gauges over all samples: cache %d, read %v, ifaces %v", a.MemCache, a.DiskRead, a.Ifaces)
	}
	if b := Average([]nodeproto.Metrics{{}, {}}); b.CPUParts != nil || b.Cores != nil || b.Ifaces != nil {
		t.Fatalf("old agents get no details: %+v", b)
	}
}
