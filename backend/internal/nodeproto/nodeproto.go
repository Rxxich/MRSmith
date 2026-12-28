// Package nodeproto is the wire format between the panel and its node
// agents. The agent always starts the connection: nodes need no open ports.
package nodeproto

import "time"

// Paths of the agent API. They live outside the panel path, next to /r/ and
// /f/, so a node never needs to know where the admin UI is.
const (
	PathInstall = "/agent/install.sh"
	PathBinary  = "/agent/bin/" // + "linux-amd64", "linux-arm64" (and ".sha256")
	PathEnroll  = "/agent/v1/enroll"
	PathSync    = "/agent/v1/sync"
	PathCert    = "/agent/v1/cert"
)

// Modes say how much the panel may do on a node. The mode is chosen on the
// node when the agent is installed; the panel cannot raise it.
const (
	ModeObserve = "observe" // metrics, logs and certificates only
	ModeManage  = "manage"  // the panel may also install and configure services
)

// Info describes the node; the agent sends it with every sync.
type Info struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Kernel   string `json:"kernel"`
	Arch     string `json:"arch"`
	CPUs     int    `json:"cpus"`
	// CPUModel and CPUCores (physical cores; CPUs counts threads) come
	// from /proc/cpuinfo; empty on agents before 1.1.0 and in some VMs.
	CPUModel  string    `json:"cpuModel,omitempty"`
	CPUCores  int       `json:"cpuCores,omitempty"`
	MemTotal  uint64    `json:"memTotal"`
	DiskTotal uint64    `json:"diskTotal"`
	BootTime  time.Time `json:"bootTime,omitzero"`
	Agent     string    `json:"agent"`
	Mode      string    `json:"mode"`
	// Addrs are the public addresses on the node's interfaces: they place
	// the node on the map when it reaches the panel through a tunnel or NAT.
	Addrs []string `json:"addrs,omitempty"`
	// Local is where the agent found the panel on its own server, see near.go.
	Local string `json:"local,omitempty"`
	// Targets are the places this node can put certificates into.
	Targets  []Target        `json:"targets,omitempty"`
	Xray     *XrayStatus     `json:"xray,omitempty"`
	CrowdSec *CrowdSecStatus `json:"crowdsec,omitempty"`
	Guard    *GuardStatus    `json:"guard,omitempty"`
	Torrent  *TorrentStatus  `json:"torrent,omitempty"`
	// Remnanode is the node software, when Docker is there.
	Remnanode *RemnanodeStatus `json:"remnanode,omitempty"`
	// System is the tuning of the server: optimization, sshd, updates.
	System *SystemStatus `json:"system,omitempty"`
	// Packages sums up the pending package updates.
	Packages *PackagesStatus `json:"packages,omitempty"`
	// Breaks: the agent looks after the connection and reports its breaks.
	Breaks bool `json:"breaks,omitempty"`
	// NodeImages: which ExtraImages the agent can install a node from.
	NodeImages []string `json:"nodeImages,omitempty"`
	// Docker is the running containers and the new images for them.
	Docker *ImagesStatus `json:"docker,omitempty"`
}

// Target is a place for certificates on a node. The list is defined by the
// agent (built-in presets and its local config): the panel only picks one
// by name and can never name a path or a command.
type Target struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Path shows where the files go; "{name}" stands for the certificate name.
	Path  string `json:"path"`
	Ready bool   `json:"ready"`
	Note  string `json:"note,omitempty"`
}

// CertSpec tells the agent which certificate should be where.
type CertSpec struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Target      string    `json:"target"`
	Fingerprint string    `json:"fingerprint"`
	NotAfter    time.Time `json:"notAfter"`
}

// CertRequest asks for the files of one assigned certificate.
type CertRequest struct {
	ID string `json:"id"`
}

// CertBundle is a certificate with its key, in PEM.
type CertBundle struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Chain       string `json:"chain"`
	Key         string `json:"key"`
}

// CertStatus is what the agent did with a certificate.
type CertStatus struct {
	ID     string `json:"id"`
	Target string `json:"target"`
	// Fingerprint is what is installed now ("" when nothing is).
	Fingerprint string    `json:"fingerprint,omitempty"`
	Error       string    `json:"error,omitempty"`
	At          time.Time `json:"at"`
}

// Metrics is one sample. Rates are per second over the time since the
// previous sample.
type Metrics struct {
	At        time.Time  `json:"at"`
	CPU       float64    `json:"cpu"` // percent of all cores, 0–100
	Load      [3]float64 `json:"load"`
	MemUsed   uint64     `json:"memUsed"`
	MemTotal  uint64     `json:"memTotal"`
	SwapUsed  uint64     `json:"swapUsed"`
	SwapTotal uint64     `json:"swapTotal"`
	DiskUsed  uint64     `json:"diskUsed"`
	DiskTotal uint64     `json:"diskTotal"`
	RxBps     float64    `json:"rxBps"` // bytes
	TxBps     float64    `json:"txBps"`
	RxPps     float64    `json:"rxPps"` // packets
	TxPps     float64    `json:"txPps"`
	// Conntrack fills up during floods and then drops new connections.
	Conntrack    uint64 `json:"conntrack"`
	ConntrackMax uint64 `json:"conntrackMax"`
	TCPEstab     uint64 `json:"tcpEstab"`
	// SYN cookies and dropped connection attempts show a SYN flood.
	SynCookies  float64 `json:"synCookies"`
	ListenDrops float64 `json:"listenDrops"`
	// NewConns are accepted TCP connections, UDPIn and UDPClosed datagrams
	// received and those to ports nobody listens on, all a second.
	NewConns  float64 `json:"newConns,omitempty"`
	UDPIn     float64 `json:"udpIn,omitempty"`
	UDPClosed float64 `json:"udpClosed,omitempty"`
	// Guard is what the nftables guard dropped, packets per second by
	// counter: "c_synflood", "c_scan", "c_bl_gov"... (nil without the guard).
	Guard map[string]float64 `json:"guard,omitempty"`
	// HTTP is what the node's nginx served (nil without its counters).
	HTTP *HTTPStats `json:"http,omitempty"`
	// The details below are opened from the charts; older agents leave them out.
	CPUParts *CPUParts `json:"cpuParts,omitempty"`
	// Cores is the busy percent of each core.
	Cores []float64 `json:"cores,omitempty"`
	// MemCache is the cache the kernel gives back at once (available beyond
	// free), not counted in MemUsed: used + cache + free = total.
	MemCache uint64 `json:"memCache,omitempty"`
	// DiskRead and DiskWrite are bytes a second of the whole disks.
	DiskRead  float64 `json:"diskRead,omitempty"`
	DiskWrite float64 `json:"diskWrite,omitempty"`
	// Ifaces is the traffic of each physical interface, bytes a second.
	Ifaces map[string]IfaceRate `json:"ifaces,omitempty"`
	// Secs is how many seconds an average has samples for: a node that was
	// on for ten minutes of an hour did not send an hour of traffic. The
	// panel sets it; 0: the whole period.
	Secs int `json:"secs,omitempty"`
	// Peak holds the highest samples behind an average (nil: none was higher,
	// or the point is older than 1.2.2). The panel sets it.
	Peak *Peak `json:"peak,omitempty"`
}

// Peak keeps what an average over ten minutes or an hour hides.
type Peak struct {
	CPU       float64 `json:"cpu,omitempty"`
	MemUsed   uint64  `json:"memUsed,omitempty"`
	RxBps     float64 `json:"rxBps,omitempty"`
	TxBps     float64 `json:"txBps,omitempty"`
	DiskRead  float64 `json:"diskRead,omitempty"`
	DiskWrite float64 `json:"diskWrite,omitempty"`
	TCPEstab  uint64  `json:"tcpEstab,omitempty"`
	Conntrack uint64  `json:"conntrack,omitempty"`
	HTTP      float64 `json:"http,omitempty"`  // requests a second
	Guard     float64 `json:"guard,omitempty"` // dropped by the protection
	Lists     float64 `json:"lists,omitempty"` // dropped by the block lists
}

// CPUParts splits CPU time, percent of all cores; IRQ includes softirq.
// Steal is time the hypervisor gave to other guests.
type CPUParts struct {
	User   float64 `json:"user"`
	Nice   float64 `json:"nice,omitempty"`
	System float64 `json:"system"`
	IOWait float64 `json:"iowait,omitempty"`
	IRQ    float64 `json:"irq,omitempty"`
	Steal  float64 `json:"steal,omitempty"`
}

type IfaceRate struct {
	Rx float64 `json:"rx"`
	Tx float64 `json:"tx"`
}

// HTTPStats: requests a second (refused ones too) and open connections.
type HTTPStats struct {
	Req   float64 `json:"req"`
	Conns uint64  `json:"conns"`
}

type EnrollRequest struct {
	Code string `json:"code"`
	Info Info   `json:"info"`
}

type EnrollResponse struct {
	NodeID string `json:"nodeId"`
	Token  string `json:"token"`
	// Name of the node the server is back on; "": it is a new one.
	Name string `json:"name,omitempty"`
}

type SyncRequest struct {
	Info Info `json:"info"`
	// Samples taken since the last successful sync, oldest first.
	Samples []Metrics `json:"samples"`
	// Certs report the certificates of the last answer.
	Certs []CertStatus `json:"certs,omitempty"`
	// Xray holds finished 5-minute summaries of the Xray access log.
	Xray []XrayWindow `json:"xray,omitempty"`
	// Out says where the server itself connected to.
	Out []OutWindow `json:"out,omitempty"`
	// Torrent holds finished 5-minute windows of the torrent watch.
	Torrent []TorrentWindow `json:"torrent,omitempty"`
	// XrayErrors are new warnings and errors from the Xray error log.
	XrayErrors []LogLine `json:"xrayErrors,omitempty"`
	// CrowdSec is the full list of active local decisions, sent when it
	// changes (nil: unchanged or no CrowdSec).
	CrowdSec []Decision `json:"crowdsec,omitempty"`
	// CrowdSecEmpty says the list is now empty (an empty slice is dropped by JSON).
	CrowdSecEmpty bool `json:"crowdsecEmpty,omitempty"`
	// CrowdSecAlerts are new alerts of local scenarios, oldest first. An
	// alert may come again after an agent restart; the panel keeps one copy.
	CrowdSecAlerts []Alert `json:"crowdsecAlerts,omitempty"`
	// Guard holds new and changed entries of the nftables guard sets (nil:
	// nothing new). Every half hour the agent sends them all, with Full set.
	Guard *GuardReport `json:"guard,omitempty"`
	// Job is the state of the job at hand, sent while it runs and once
	// when it ends.
	Job *JobState `json:"job,omitempty"`
	// Unbanned are the addresses of the last answer's Unban, now lifted.
	Unbanned []string `json:"unbanned,omitempty"`
	// Packages is the list behind Info.Packages, sent when it changes.
	Packages *PackageList `json:"packages,omitempty"`
	// Breaks are the times without a connection since the last good sync.
	Breaks []Break `json:"breaks,omitempty"`
}

// The guard is the nftables table of remnanode-tools (protect.sh): it bans
// scanners and SSH brute force for a while (sets ban4/ban6), drops block
// lists and remembers who hit each list for a day (hit_<list>_4/6).
const (
	GuardBan = "ban" // Kind of a ban for scanning or SSH brute force
)

type GuardReport struct {
	// Full: these are all entries; the panel ends the ones not listed.
	Full    bool         `json:"full,omitempty"`
	Entries []GuardEntry `json:"entries,omitempty"`
}

// GuardEntry is an address in a guard set. Kind is GuardBan or the id of
// the block list it hit ("gov", "skipa"...).
type GuardEntry struct {
	Kind  string    `json:"kind"`
	IP    string    `json:"ip"`
	First time.Time `json:"first"`
	Until time.Time `json:"until"`
	// Last is the latest hit. The agent's own table renews a hit with every
	// packet, so Last moves on while the address keeps knocking; in a table
	// filled with "add" (bans, remnanode-tools) it is the first hit.
	Last time.Time `json:"last,omitzero"`
}

// GuardStatus says whether the agent found the guard table.
type GuardStatus struct {
	Table string `json:"table,omitempty"`
	// Lists are the ids of the block lists in the table.
	Lists []string `json:"lists,omitempty"`
	Note  string   `json:"note,omitempty"`
	// Managed: the agent made this protection; Applied is the version of
	// the spec in force (confirmed by a sync after it was applied),
	// Pending one waiting for that confirmation.
	Managed bool   `json:"managed,omitempty"`
	Applied string `json:"applied,omitempty"`
	Pending string `json:"pending,omitempty"`
	Error   string `json:"error,omitempty"`
	// Foreign: remnanode-tools protects this server; the agent keeps off.
	Foreign bool `json:"foreign,omitempty"`
	// Flood: the agent knows the rules against floods (FeatFlood).
	Flood bool `json:"flood,omitempty"`
}

// Alert is one CrowdSec alert: a scenario fired for an address. It says
// what the address did (a few facts from the events) and what CrowdSec did.
type Alert struct {
	ID       int64  `json:"id"`
	Scenario string `json:"scenario"`
	// Value is the source: an address, or a network for range scenarios.
	Value string `json:"value"`
	Scope string `json:"scope,omitempty"`
	// ASN, AS name, country and coordinates as CrowdSec's own GeoIP saw them
	// (empty without the geoip-enrich parser).
	ASN     string    `json:"asn,omitempty"`
	ASName  string    `json:"asName,omitempty"`
	Country string    `json:"country,omitempty"`
	Lat     float64   `json:"lat,omitempty"`
	Lon     float64   `json:"lon,omitempty"`
	Events  int       `json:"events"`
	Start   time.Time `json:"start"`
	Stop    time.Time `json:"stop"`
	// Decision is what came of it ("ban", "captcha"; empty when nothing
	// did) and DecisionFor its length in seconds.
	Decision    string `json:"decision,omitempty"`
	DecisionFor int64  `json:"decisionFor,omitempty"`
	Simulated   bool   `json:"simulated,omitempty"`
	// Details count values of a few event fields: user names tried, paths
	// asked, services. Most frequent first.
	Details []AlertDetail `json:"details,omitempty"`
}

type AlertDetail struct {
	Key   string `json:"k"`
	Value string `json:"v"`
	N     int    `json:"n"`
}

// Decision is a CrowdSec ban made on the node (by its scenarios or by
// cscli); the community blocklist is left out.
type Decision struct {
	ID       int64     `json:"id"`
	Value    string    `json:"value"`
	Scope    string    `json:"scope"`
	Type     string    `json:"type"`
	Origin   string    `json:"origin"`
	Scenario string    `json:"scenario"`
	Until    time.Time `json:"until"`
	// Ports is what the ban closes: "all", or "ssh" with the SSH scope.
	Ports string `json:"ports,omitempty"`
}

// CrowdSecStatus says whether the agent reads CrowdSec.
type CrowdSecStatus struct {
	Ready bool   `json:"ready"`
	Note  string `json:"note,omitempty"`
	// Alerts: the agent reads alerts too (it logs in to the local API as a
	// machine); AlertsNote says why not.
	Alerts     bool   `json:"alerts,omitempty"`
	AlertsNote string `json:"alertsNote,omitempty"`
	// Installed: CrowdSec is on the server, whether read or not. The rest
	// is known only then.
	Installed bool   `json:"installed,omitempty"`
	Version   string `json:"version,omitempty"`
	// Scope is where its bans work: "ssh" or "all".
	Scope string `json:"scope,omitempty"`
	// Bouncer: the service that puts the bans into nftables runs.
	Bouncer bool `json:"bouncer,omitempty"`
	// Nginx: it reads the logs of the node's nginx, not only sshd.
	Nginx       bool     `json:"nginx,omitempty"`
	Collections []string `json:"collections,omitempty"`
	// Community is the size of the community blocklist on the server, Lists
	// are the ones subscribed in the CrowdSec console.
	Community int            `json:"community,omitempty"`
	Lists     []CrowdSecList `json:"lists,omitempty"`
	// Enrolled: the server belongs to an account of the console;
	// EnrollPending: it asked to, the owner has not accepted it there yet.
	Enrolled      bool   `json:"enrolled,omitempty"`
	EnrollPending bool   `json:"enrollPending,omitempty"`
	Plan          string `json:"plan,omitempty"`
	// Settling is set by the panel: CrowdSec is being set up or has just
	// restarted, so that it does not answer is no failure yet.
	Settling bool `json:"settling,omitempty"`
}

// CrowdSecList is a list of the console and its addresses on the server.
type CrowdSecList struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// XrayWindow sums up the Xray access log over 5 minutes: who connected from
// where and where they went. Lines are counted, not kept.
type XrayWindow struct {
	From  time.Time  `json:"from"`
	Conns []XrayConn `json:"conns,omitempty"`
	Dests []XrayDest `json:"dests,omitempty"`
	// Rejects are refused connections by source address (probes, wrong IDs).
	Rejects []XrayConn `json:"rejects,omitempty"`
	// Dropped counts lines left out because the window was full.
	Dropped int `json:"dropped,omitempty"`
}

// XrayConn: user U connected from IP N times.
type XrayConn struct {
	User string `json:"u,omitempty"`
	IP   string `json:"ip"`
	N    int    `json:"n"`
	// S is the last time, in seconds of the window; old agents leave it out.
	S int `json:"s,omitempty"`
}

// XrayDest: user U went to Host N times.
type XrayDest struct {
	User string `json:"u,omitempty"`
	// IP is the address the client came from; old agents leave it out.
	IP   string `json:"ip,omitempty"`
	Host string `json:"h"`
	// Port and Out (the outbound that took it) are missing from old agents.
	Port int    `json:"p,omitempty"`
	Out  string `json:"o,omitempty"`
	N    int    `json:"n"`
	// S is the last time, in seconds of the window; old agents leave it out.
	S int `json:"s,omitempty"`
}

type LogLine struct {
	At    time.Time `json:"at"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}

// XrayStatus says whether the agent found the Xray logs.
type XrayStatus struct {
	AccessLog string `json:"accessLog,omitempty"`
	ErrorLog  string `json:"errorLog,omitempty"`
	Note      string `json:"note,omitempty"`
	// LogBytes is what the logs take on the disk, the old ones included.
	LogBytes int64 `json:"logBytes,omitempty"`
	// Rotate is the logrotate file that turns them over; "": none was found.
	Rotate string `json:"rotate,omitempty"`
	// LogDays is how long they are kept, where the agent set that up.
	LogDays int `json:"logDays,omitempty"`
}

type SyncResponse struct {
	// Seconds until the next sync.
	Interval int `json:"interval"`
	// Certs are all certificates this node should have.
	Certs []CertSpec `json:"certs"`
	// Job is work to do (only for nodes in manage mode).
	Job *Job `json:"job,omitempty"`
	// Guard is the protection this node should have (nil: no word on it).
	Guard *GuardSpec `json:"guard,omitempty"`
	// Torrent is what this node should do about torrents (nil: no word on it).
	Torrent *TorrentSpec `json:"torrent,omitempty"`
	// Unban lists addresses to let in again: their CrowdSec decisions and
	// guard bans go (only for nodes in manage mode).
	Unban []string `json:"unban,omitempty"`
}

// MaxUnban bounds one answer's Unban.
const MaxUnban = 50

// MaxSamples bounds one sync: an hour of samples taken every 10 seconds.
const MaxSamples = 360

// Error is the body of every non-2xx answer.
type Error struct {
	Error string `json:"error"`
}
