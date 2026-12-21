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
	if raw, err := os.ReadFile(rooted(optSysctl)); err == nil {
		st.Optimized = true
		st.SysctlOK, st.SysctlTotal, st.SysctlBad = verifySysctl(string(raw))
		if len(st.SysctlBad) > 12 {
			st.SysctlBad = st.SysctlBad[:12]
		}
	}
	st.SSH = sshStatus(ctx)
	st.Updates = updatesState(ctx)
	st.Memory = memoryStatus()
	st.CrowdSecUntuned = crowdsecUntuned()
	a.sys, a.sysAt = st, a.now()
	return st
}
