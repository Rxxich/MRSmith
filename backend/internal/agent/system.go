package agent

import (
	"context"
	"os"
	"time"

	"mrsmith/internal/nodeproto"
)

// systemEvery is how often the tuning of the server is looked at again
// (and at once after a job).
const systemEvery = 5 * time.Minute

// planKeys are the values the panel shows next to the plan.
var planKeys = []string{
	"net.ipv4.tcp_congestion_control", "net.core.default_qdisc", "net.ipv4.tcp_wmem", "net.ipv4.tcp_rmem", "net.core.somaxconn",
	"net.core.netdev_max_backlog", "net.ipv4.tcp_max_syn_backlog", "net.netfilter.nf_conntrack_max", "net.ipv4.tcp_slow_start_after_idle",
	"net.ipv4.tcp_fastopen", "net.ipv4.tcp_mtu_probing",
}

// systemInfo says how the server is tuned: optimization, sshd, updates.
func (a *Agent) systemInfo(ctx context.Context) *nodeproto.SystemStatus {
	if a.sys != nil && !a.sysDirty.Swap(false) && a.now().Sub(a.sysAt) < systemEvery {
		return a.sys
	}
	h := a.detectHost(ctx)
	p := h.plan()
	st := &nodeproto.SystemStatus{
		Virt: h.virt, Container: h.container, Plan: &p,
		OptForeign:     exists(rooted(rntSysctl)),
		RPS:            exists(rooted(optRPSUnit)),
		RebootRequired: exists(rooted("/run/reboot-required")),
	}
	st.Congestion, _ = sysctlGet("net.ipv4.tcp_congestion_control")
	st.Qdisc, _ = sysctlGet("net.core.default_qdisc")
	st.Now = map[string]string{}
	for _, k := range planKeys {
		if v, ok := sysctlGet(k); ok {
			st.Now[k] = v
		}
	}
	st.Probe, st.Before = readProbe(optProbe), readProbe(optProbeBefore)
	st.Checks = true
	st.Sites, st.Region = readJSON[nodeproto.SitesCheck](optSites), readJSON[nodeproto.RegionCheck](optRegion)
	raw, err := os.ReadFile(rooted(optSysctl))
	if err != nil {
		raw, err = os.ReadFile(rooted(optSysctlOld)) // an observing agent renames nothing
	}
	if err == nil {
		st.Optimized = true
		st.SysctlOK, st.SysctlTotal, st.SysctlBad = verifySysctl(string(raw))
		if len(st.SysctlBad) > 12 {
			st.SysctlBad = st.SysctlBad[:12]
		}
		st.Kept = readJSON[nodeproto.KeptStatus](optKept)
	}
	st.IPv6 = ipv6Status(ctx)
	st.SSH = sshStatus(ctx)
	st.Updates = updatesState(ctx)
	st.Memory = memoryStatus()
	st.CrowdSecUntuned = crowdsecUntuned()
	a.sys, a.sysAt = st, a.now()
	return st
}
