package nodeproto

import "regexp"

// Node protection managed by the agent: the nftables guard of
// remnanode-tools (modules/protect.sh) rebuilt in Go, with block lists the
// panel downloads and hands out.

// PathList hands a node the addresses of one block list.
const PathList = "/agent/v1/list"

// ManagedTable is the agent's own guard table; the table of
// remnanode-tools stays "inet remnanode_tools".
const ManagedTable = "inet mrsmith_guard"

// Guard features, as in remnanode-tools.
const (
	FeatScan = "scan" // SYN to closed ports: suspicion, then a ban
	FeatSSH  = "ssh"  // SSH brute force: drop, then a ban
	FeatSYN  = "syn"  // SYN flood from one address: drop the excess
	FeatICMP = "icmp" // ping flood: drop the excess
	FeatBL   = "bl"   // block lists
	FeatConn = "conn" // connections per address
	// UDP nobody asked for, TCP out of any connection; banned addresses are
	// refused before the kernel starts to track them.
	FeatFlood = "flood"
)

var GuardFeatures = []string{FeatScan, FeatSSH, FeatSYN, FeatICMP, FeatFlood, FeatBL, FeatConn}

// GuardSpec is the protection a node should have.
type GuardSpec struct {
	// Enabled false asks the agent to take its protection off.
	Enabled bool `json:"enabled"`
	// Version changes with anything below, list contents included.
	Version   string   `json:"version"`
	Features  []string `json:"features,omitempty"`
	BanTime   string   `json:"banTime,omitempty"`  // "1h", "1d", "7d"
	SSHRate   int      `json:"sshRate,omitempty"`  // new SSH connections a minute
	ScanRate  int      `json:"scanRate,omitempty"` // closed ports one address may try a minute
	SYNRate   int      `json:"synRate,omitempty"`  // new connections a second
	ConnLimit int      `json:"connLimit,omitempty"`
	// Whitelist passes every limit, ban and list.
	Whitelist []string    `json:"whitelist,omitempty"`
	Lists     []GuardList `json:"lists,omitempty"`
	// Exclude are addresses no list blocks.
	Exclude []string `json:"exclude,omitempty"`
}

// GuardList names a block list and the version of its addresses.
type GuardList struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// ListRequest asks for one block list.
type ListRequest struct {
	ID string `json:"id"`
}

// ListBody is a block list: networks and addresses, IPv4 and IPv6.
type ListBody struct {
	ID      string   `json:"id"`
	Version string   `json:"version"`
	V4      []string `json:"v4"`
	V6      []string `json:"v6"`
}

var (
	ListIDRe  = regexp.MustCompile(`^[a-z0-9]{1,10}$`)
	BanTimeRe = regexp.MustCompile(`^[1-9][0-9]{0,3}[hd]$`)
)
