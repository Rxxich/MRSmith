package agent

import (
	"os"
	"syscall"
)

// standBack is done by the agent itself, not in its systemd unit: a node
// updated from the panel keeps the unit it was installed with.
func standBack() {
	// Under systemd the agent leads a process group of its own: this reaches
	// all its threads, and what it starts later inherits both values.
	if os.Getenv("INVOCATION_ID") == "" {
		return
	}
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("300"), 0o644)
	_ = syscall.Setpriority(syscall.PRIO_PGRP, 0, 5)
}
