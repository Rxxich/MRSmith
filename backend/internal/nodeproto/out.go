package nodeproto

import "time"

// OutWindowLen is how long one OutWindow lasts.
const OutWindowLen = 5 * time.Minute

// MaxOutPeers bounds the addresses of one window: the busiest stay.
const MaxOutPeers = 300

// OutWindow says where the server itself connected to within five minutes:
// for a proxy node, the sites its clients opened. The window grows until
// its time is over; a later report of the same window replaces the earlier.
type OutWindow struct {
	From time.Time `json:"from"`
	// At is the last look at the connections in this window.
	At    time.Time `json:"at"`
	Peers []OutPeer `json:"peers"`
	// More counts the addresses beyond the list.
	More int `json:"more,omitempty"`
}

// OutPeer is an address connected to: N TCP connections seen (very short
// ones may be missed), Port the most used port.
type OutPeer struct {
	IP   string `json:"i"`
	Port int    `json:"p,omitempty"`
	N    int    `json:"n"`
	// S is when it was last seen connected, in seconds of the window; old
	// agents leave it out.
	S int `json:"s,omitempty"`
}

// SecOf says how far into a window t is, from 1 up: 0 means unknown.
func SecOf(from, t time.Time) int {
	return min(max(int(t.Sub(from)/time.Second), 1), int(OutWindowLen/time.Second))
}

// LastIn is the moment s seconds into a window, or end when s is unknown.
func LastIn(from time.Time, s int, end time.Time) time.Time {
	if at := from.Add(time.Duration(s) * time.Second); s > 0 && at.Before(end) {
		return at
	}
	return end
}
