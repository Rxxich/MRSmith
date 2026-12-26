package nodeproto

import "time"

// TorrentTable is the nftables table of the torrent watch. It only counts:
// no rule in it refuses a packet.
const TorrentTable = "inet mrsmith_torrent"

// TorrentWatch counts torrent traffic and tells whose it is.
const TorrentWatch = "watch"

// TorrentSpec is what the panel wants of the watch; an empty Mode takes it off.
type TorrentSpec struct {
	Mode string `json:"mode,omitempty"`
}

type TorrentStatus struct {
	// Mode in force; "": off.
	Mode string `json:"mode,omitempty"`
	// NoTCP: the kernel is too old to look for the start of a torrent in TCP.
	NoTCP bool   `json:"noTcp,omitempty"`
	Error string `json:"error,omitempty"`
}

// TorrentWindow sums up five minutes of the watch.
type TorrentWindow struct {
	From time.Time `json:"from"`
	// Secs is how much of the window was watched.
	Secs int `json:"secs"`
	// All is the traffic of everything the node itself connected to, in
	// bytes; UDP and TCP are the torrents in it.
	All uint64 `json:"all"`
	UDP uint64 `json:"udp,omitempty"`
	TCP uint64 `json:"tcp,omitempty"`
	// Users had a torrent proved. One without a name and an address stands
	// for the traffic nobody was found for.
	Users []TorrentUser `json:"users,omitempty"`
	// Others went to the address and port of a peer over TCP with no torrent
	// proved: blocking would have cut these connections too.
	Others []TorrentOther `json:"others,omitempty"`
}

type TorrentUser struct {
	User  string `json:"u,omitempty"`
	IP    string `json:"ip,omitempty"`
	Ports int    `json:"ports,omitempty"` // UDP ports of the node
	Conns int    `json:"conns,omitempty"` // TCP connections to peers
	UDP   uint64 `json:"udp,omitempty"`
	TCP   uint64 `json:"tcp,omitempty"`
	// Maybe counts TCP connections of this client to bare addresses on high
	// ports that were not proved: encrypted torrents are among them.
	Maybe int `json:"maybe,omitempty"`
	// Peers is how many it exchanged data with, over uTP and TCP: those only
	// asked by DHT are not among them. Swarm are the ports most of them have.
	Peers int           `json:"peers,omitempty"`
	Swarm []TorrentPort `json:"swarm,omitempty"`
}

// TorrentPort is a port of peers and how many of them have it.
type TorrentPort struct {
	Port int `json:"p"`
	N    int `json:"n"`
}

type TorrentOther struct {
	User string `json:"u,omitempty"`
	IP   string `json:"ip,omitempty"`
	Host string `json:"h"`
	Port int    `json:"p"`
	N    int    `json:"n"`
}

const (
	MaxTorrentWindows = 80
	MaxTorrentUsers   = 500
	MaxTorrentOthers  = 200
	MaxTorrentPorts   = 3
)
