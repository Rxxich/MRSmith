package nodeproto

import "time"

// Server tuning as in remnanode-tools: optimize.sh (network and kernel) and
// the SSH and auto-update parts of protect.sh.
const (
	JobOptimize = "optimize" // sysctl, limits, journal, RPS, fq, swap; or their rollback
	JobIPv6     = "ipv6"     // turns IPv6 off for good, or on again
	JobSSH      = "ssh"      // sshd limits, key-only login, ports; or rollback
	JobUpdates  = "updates"  // automatic security updates on or off
	JobProbe    = "probe"    // measures the server, so the tuning fits it
	JobCleanup  = "cleanup"  // package cache, journal, old logs, temp files; Docker and memory caches on request
)

// CleanupSpec says what a cleanup may touch beyond the always-safe part
// (apt cache, journal older than a week, old rotated logs, temp files).
type CleanupSpec struct {
	// Packages: apt autoremove --purge (unused packages and old kernels).
	Packages bool `json:"packages,omitempty"`
	// Docker: images no container uses, and the build cache.
	Docker bool `json:"docker,omitempty"`
	// Caches: drop the page cache. The panel counts memory without it, so
	// this frees what the kernel would give away anyway.
	Caches bool `json:"caches,omitempty"`
}

// OptimizeSpec: Rollback puts back the values saved before the first apply
// and removes the agent's files; Swap makes a swap file when there is none.
type OptimizeSpec struct {
	Rollback bool `json:"rollback,omitempty"`
	Swap     bool `json:"swap,omitempty"`
}

// IPv6Spec: Off turns IPv6 off, now and after a reboot; ::1 stays.
type IPv6Spec struct {
	Off bool `json:"off,omitempty"`
}

// SSHSpec is the whole wanted state of the agent's sshd drop-in.
type SSHSpec struct {
	Rollback bool `json:"rollback,omitempty"`
	// KeyOnly turns off password login (the agent refuses it without keys).
	KeyOnly bool `json:"keyOnly,omitempty"`
	// AddKey is a public key for authorized_keys of KeyUser (root).
	AddKey  string `json:"addKey,omitempty"`
	KeyUser string `json:"keyUser,omitempty"`
	// Ports sshd listens on (empty: as the system has it). A new port comes
	// next to the old ones; the old go in a second job, once the owner has
	// logged in on the new one.
	Ports []int `json:"ports,omitempty"`
}

// UpdatesSpec: unattended security upgrades without Docker and reboots.
type UpdatesSpec struct {
	Off bool `json:"off,omitempty"`
}

// MaxSSHPorts bounds SSHSpec.Ports.
const MaxSSHPorts = 4

// SystemStatus is how the server is tuned, as the agent sees it.
type SystemStatus struct {
	// Virt is the virtualization (systemd-detect-virt); in a container the
	// kernel belongs to the host and much of the tuning does not apply.
	Virt      string `json:"virt,omitempty"`
	Container bool   `json:"container,omitempty"`
	// Optimized: the agent's sysctl file is there. SysctlOK of SysctlTotal
	// keys hold the wanted value; SysctlBad are the others ("key=got (want)").
	Optimized   bool     `json:"optimized,omitempty"`
	SysctlOK    int      `json:"sysctlOk,omitempty"`
	SysctlTotal int      `json:"sysctlTotal,omitempty"`
	SysctlBad   []string `json:"sysctlBad,omitempty"`
	// Kept is the check of these values after the last reboot; nil when
	// they have not been through one.
	Kept *KeptStatus `json:"kept,omitempty"`
	IPv6 *IPv6Status `json:"ipv6,omitempty"`
	// OptForeign: remnanode-tools tuned this server; the agent keeps off.
	OptForeign bool   `json:"optForeign,omitempty"`
	Congestion string `json:"congestion,omitempty"`
	Qdisc      string `json:"qdisc,omitempty"`
	RPS        bool   `json:"rps,omitempty"`
	// Plan is what an apply would set on this server.
	Plan *OptimizePlan `json:"plan,omitempty"`
	// Now are the kernel values the plan is about, as they are.
	Now map[string]string `json:"now,omitempty"`
	// Probe is the last check of the server; Before the last one made before
	// the optimization, to compare with.
	Probe  *Probe `json:"probe,omitempty"`
	Before *Probe `json:"before,omitempty"`
	// Sites and Region are the last checks of the world outside; Checks
	// says the agent can make them.
	Checks bool         `json:"checks,omitempty"`
	Sites  *SitesCheck  `json:"sites,omitempty"`
	Region *RegionCheck `json:"region,omitempty"`
	SSH    *SSHStatus   `json:"ssh,omitempty"`
	// Updates: "" off, "agent" set up by the agent, "os" on as the image has it.
	Updates        string `json:"updates,omitempty"`
	RebootRequired bool   `json:"rebootRequired,omitempty"`
	// Memory: what holds it, the busiest programs first.
	Memory *MemoryStatus `json:"memory,omitempty"`
	// CrowdSecUntuned: CrowdSec runs without the agent's tuning (RE2 costs
	// about 200 MB; on one core it parses a log flood 40 times slower); the
	// optimization tunes it.
	CrowdSecUntuned bool `json:"crowdsecUntuned,omitempty"`
}

// KeptStatus: what a reboot left of the tuning.
type KeptStatus struct {
	Boot string    `json:"boot"` // boot_id of the kernel
	At   time.Time `json:"at"`   // when it was checked
	// Fixed were lost ("key=got") and the agent put them back.
	Fixed []string `json:"fixed,omitempty"`
}

// IPv6Status is IPv6 on the server's outer interfaces.
type IPv6Status struct {
	// State: "on", "off", "partial" (turned off, but on again on Live) or
	// "kernel" (ipv6.disable=1: the kernel has none).
	State string   `json:"state"`
	Live  []string `json:"live,omitempty"`
	Addrs []string `json:"addrs,omitempty"` // public addresses
	// Ours: the agent turned it off; Foreign: remnanode-tools did.
	Ours    bool `json:"ours,omitempty"`
	Foreign bool `json:"foreign,omitempty"`
	// What a clumsy switch-off leaves behind. NoLoopback: there is no ::1,
	// and services on it fail. Broken: /etc/network/interfaces still has inet6,
	// and networking.service fails at boot.
	NoLoopback bool `json:"noLoopback,omitempty"`
	Broken     bool `json:"broken,omitempty"`
}

// MemoryStatus splits the memory of the server (bytes).
type MemoryStatus struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
	// Cache is file cache the kernel gives to programs when they need it.
	Cache uint64 `json:"cache"`
	// Kernel is what the kernel keeps for itself (unreclaimable slab, tables).
	Kernel uint64 `json:"kernel"`
	// Top are programs by resident memory, processes of one name together.
	Top []ProcMem `json:"top,omitempty"`
}

type ProcMem struct {
	Name string `json:"name"`
	RSS  uint64 `json:"rss"`
	N    int    `json:"n"`
}

// SSHStatus is sshd as it runs now ("sshd -T").
type SSHStatus struct {
	// Hardened: the agent's drop-in is there; Foreign: the one of remnanode-tools.
	Hardened bool `json:"hardened,omitempty"`
	Foreign  bool `json:"foreign,omitempty"`
	// NoInclude: sshd_config does not read sshd_config.d, nothing can be set.
	NoInclude bool  `json:"noInclude,omitempty"`
	Ports     []int `json:"ports,omitempty"`
	// ManagedPorts are the ports of the agent's drop-in (nil: it sets none).
	ManagedPorts []int `json:"managedPorts,omitempty"`
	// PortsFrom is the file that sets Port itself: then the panel cannot
	// change the ports (sshd adds up Port lines of all files).
	PortsFrom    string `json:"portsFrom,omitempty"`
	PasswordAuth bool   `json:"passwordAuth,omitempty"`
	RootLogin    string `json:"rootLogin,omitempty"`
	// KeyUsers have keys in authorized_keys (root and /home/*).
	KeyUsers []string `json:"keyUsers,omitempty"`
	// CanAddKey: the agent knows SSHSpec.AddKey.
	CanAddKey bool `json:"canAddKey,omitempty"`
	// Socket: sshd starts from ssh.socket (Ubuntu 24.04).
	Socket bool   `json:"socket,omitempty"`
	Note   string `json:"note,omitempty"`
}

// OptimizePlan is the tuning for the amount of RAM, as in optimize.sh.
type OptimizePlan struct {
	MemMB      int `json:"memMb"`
	Tier       int `json:"tier"`
	SockMax    int `json:"sockMax"`
	SockDef    int `json:"sockDef"`
	Backlog    int `json:"backlog"`
	SynBacklog int `json:"synBacklog"`
	TimeWait   int `json:"timeWait"`
	Conntrack  int `json:"conntrack"`
	// JournalMB bounds the systemd journal.
	JournalMB int `json:"journalMb"`
	// SwapMB is the swap file an apply offers (0: none needed).
	SwapMB int `json:"swapMb,omitempty"`
	// RPS: packets get spread over the cores (more cores than NIC queues).
	RPS bool `json:"rps,omitempty"`
	// TCPMem is net.ipv4.tcp_mem in pages ("" leaves the kernel's own).
	TCPMem string `json:"tcpMem,omitempty"`
	// Budget is net.core.netdev_budget: packets taken from the card at once.
	Budget int `json:"budget"`
	// Notes say what the check of the server changed and why.
	Notes []PlanNote `json:"notes,omitempty"`
}

// PlanNote is one decision taken from the numbers of the check.
type PlanNote struct {
	What string `json:"what"`
	Why  string `json:"why"`
	// Changed: the value differs from the one for the amount of RAM.
	Changed bool `json:"changed,omitempty"`
}

// PlanFor is the tuning for memMB of RAM (swapMB of swap now, cpus cores,
// rxQueues receive queues of the main interface).
func PlanFor(memMB, swapMB, cpus, rxQueues int, container bool) OptimizePlan {
	p := OptimizePlan{MemMB: memMB, Budget: 600}
	switch {
	case memMB <= 1200:
		p.Tier, p.SockMax, p.SockDef, p.Backlog, p.SynBacklog, p.TimeWait = 1, 16<<20, 256<<10, 16384, 8192, 262144
	case memMB <= 2500:
		p.Tier, p.SockMax, p.SockDef, p.Backlog, p.SynBacklog, p.TimeWait = 2, 32<<20, 512<<10, 32768, 16384, 524288
	case memMB <= 8500:
		p.Tier, p.SockMax, p.SockDef, p.Backlog, p.SynBacklog, p.TimeWait = 3, 64<<20, 1<<20, 65536, 32768, 1048576
	default:
		p.Tier, p.SockMax, p.SockDef, p.Backlog, p.SynBacklog, p.TimeWait = 4, 128<<20, 2<<20, 131072, 65535, 2000000
	}
	// A conntrack entry takes about 320 bytes: an eighth of RAM at most.
	p.Conntrack = min(max(memMB*1024*1024/8/320, 65536), 2000000)
	p.JournalMB = 300
	if p.Tier >= 3 {
		p.JournalMB = 800
	}
	if swapMB == 0 && memMB <= 2500 && !container {
		p.SwapMB = 2048
		if memMB <= 1200 {
			p.SwapMB = 1024
		}
	}
	p.RPS = cpus > 1 && rxQueues < cpus
	return p
}
