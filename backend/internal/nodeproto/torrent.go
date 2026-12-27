package nodeproto

import "time"

// TorrentTable is the nftables table for torrents. For TorrentWatch it only
// counts, no rule in it refuses a packet.
const TorrentTable = "inet mrsmith_torrent"

// TorrentWatch counts torrent traffic and tells whose it is.
const TorrentWatch = "watch"

// TorrentBlock counts and also cuts the connections to peers. The client
// stays: all else of his goes on.
const TorrentBlock = "block"

// TorrentSpec is what the panel wants; an empty Mode takes the table off.
type TorrentSpec struct {
	Mode string `json:"mode,omitempty"`
	// Ports of peers that TorrentBlock leaves alone: a launcher without
	// servers of its own updates its game from them.
	Ports []int `json:"ports,omitempty"`
}

type TorrentStatus struct {
	// Mode in force; "": off.
	Mode string `json:"mode,omitempty"`
	// Block: this agent knows TorrentBlock.
	Block bool `json:"block,omitempty"`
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
	// Web are ports 80 and 443, sites as a rule. Rest is TCP to other high
	// ports with no sign of a torrent, Maybe of the users is a part of it.
	Web  uint64 `json:"web,omitempty"`
	Rest uint64 `json:"rest,omitempty"`
	// Block: peers were cut off, not only counted. Cut is how many, each once
	// for a client; those without a torrent are in Others.
	Block bool `json:"block,omitempty"`
	Cut   int  `json:"cut,omitempty"`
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
	// Guess is the part of TCP told only by how the client behaves: encrypted,
	// but to one address after another, all kinds of networks and ports.
	Guess uint64 `json:"guess,omitempty"`
	// Maybe is how many bare addresses on high ports this client had TCP with
	// and nothing was proved, MaybeTCP the bytes: encrypted torrents are among
	// them.
	Maybe    int    `json:"maybe,omitempty"`
	MaybeTCP uint64 `json:"maybeTcp,omitempty"`
	// Cut is how many peers it was cut off from.
	Cut int `json:"cut,omitempty"`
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
	// Cut: TorrentBlock refused it at least once before the address was known
	// to serve others too.
	Cut bool `json:"cut,omitempty"`
}

const (
	MaxTorrentWindows = 80
	MaxTorrentUsers   = 500
	MaxTorrentOthers  = 200
	MaxTorrentPorts   = 3
	// MaxTorrentFree bounds TorrentSpec.Ports.
	MaxTorrentFree = 20
)
