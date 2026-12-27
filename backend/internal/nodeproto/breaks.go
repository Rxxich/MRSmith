package nodeproto

import "time"

// Break is a time the server was cut off or stood still. Most are over long
// before the panel would count the node as lost.
type Break struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Kind string    `json:"kind"`
}

// Kinds of breaks.
const (
	BreakNet    = "net"    // nothing on the internet answered the server
	BreakStall  = "stall"  // the server stood still
	BreakReboot = "reboot" // the server started again: the panel finds it out
)
