package nodeproto

import "time"

// The quick channel. A sync every half a minute is enough to keep the
// charts, but slow for a person at the panel. So the agent also keeps one
// request open: the panel answers it as soon as it wants something — a sync
// now, samples every second while somebody looks at them, or the answer to a
// read-only question about the containers.
const (
	PathWait   = "/agent/v1/wait"
	PathLive   = "/agent/v1/live"
	PathAnswer = "/agent/v1/answer"
)

// WaitHold is how long the panel holds a wait with nothing to say. It is
// below the 60 seconds after which a proxy gives up.
const WaitHold = 25 * time.Second

type WaitRequest struct {
	// Live: samples are going already, the panel need not ask for them.
	Live bool `json:"live,omitempty"`
}

type WaitResponse struct {
	// Live asks for a sample every second (PathLive) until the panel says
	// it has enough.
	Live bool `json:"live,omitempty"`
	// Sync asks for a sync now: there is a job, a ban to lift, a certificate.
	Sync  bool   `json:"sync,omitempty"`
	Query *Query `json:"query,omitempty"`
}

type LiveReport struct {
	Samples []Metrics `json:"samples"`
}

type LiveResponse struct {
	// More: somebody still looks.
	More bool `json:"more"`
}

// Kinds of questions.
const (
	QueryContainers = "containers" // the containers of the node and their load
	QueryLog        = "log"        // the last lines of one container (manage mode)
)

// Query is a read-only question. Its parameters pick from what the agent
// itself lists; they are never paths or commands.
type Query struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Container string `json:"container,omitempty"` // a name from QueryContainers
	// Lines from the end; Since leaves out the lines up to that moment.
	Lines int       `json:"lines,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

// MaxLogLines bounds Query.Lines.
const MaxLogLines = 2000

// Answer is what the agent found.
type Answer struct {
	ID         string      `json:"id"`
	Error      string      `json:"error,omitempty"`
	Containers []Container `json:"containers,omitempty"`
	Log        []ContLine  `json:"log,omitempty"`
}

// Container is one Docker container of the node.
type Container struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// State is Docker's word: "running", "exited", "restarting"...
	State string `json:"state"`
	// Status is Docker's line: "Up 3 days (healthy)".
	Status  string    `json:"status,omitempty"`
	Created time.Time `json:"created,omitzero"`
	// CPU is percent of one core, as docker stats counts it.
	CPU float64 `json:"cpu"`
	Mem uint64  `json:"mem"`
	// Role: "node" and "nginx" are the parts of Remnanode.
	Role string `json:"role,omitempty"`
}

// ContLine is a line of a container's log.
type ContLine struct {
	At   time.Time `json:"at,omitzero"`
	Err  bool      `json:"err,omitempty"` // written to stderr
	Text string    `json:"text"`
}
