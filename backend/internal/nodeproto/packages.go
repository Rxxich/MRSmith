package nodeproto

import (
	"regexp"
	"strings"
	"time"
)

// JobPackages checks for package updates and installs the chosen ones.
const JobPackages = "packages"

// PackagesSpec: Names are packages of the agent's own list of updates; with
// none the job only refreshes the list.
type PackagesSpec struct {
	Names []string `json:"names,omitempty"`
}

// PackagesStatus sums up the pending updates (nil: no apt, or an old agent).
type PackagesStatus struct {
	// At is when the agent looked; Lists is when the server last fetched
	// the package lists (zero: never).
	At       time.Time `json:"at"`
	Lists    time.Time `json:"lists,omitzero"`
	Total    int       `json:"total"`
	Security int       `json:"security,omitempty"`
	// Held are updates apt keeps back: on hold, or something would have to go.
	Held  []string `json:"held,omitempty"`
	Error string   `json:"error,omitempty"`
	// Every is how often, in hours, the agent fetches the lists itself (0:
	// it does not). Gone are the repositories that did not answer it last
	// time, Failed is why it got nothing at all.
	Every  int      `json:"every,omitempty"`
	Gone   []string `json:"gone,omitempty"`
	Failed string   `json:"failed,omitempty"`
}

// What an update does beyond replacing files.
const (
	EffectNode   = "node"   // restarts Docker, so the node too
	EffectReboot = "reboot" // works only after a reboot
)

// PackageUpdate is one pending update.
type PackageUpdate struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
	// Security: a version newer than the installed one came as a security fix.
	Security bool   `json:"security,omitempty"`
	Effect   string `json:"effect,omitempty"`
	// Source is the repository: Debian, Docker CE...
	Source string `json:"source,omitempty"`
}

// PackageList is the whole list, sent when it changes.
type PackageList struct {
	Items []PackageUpdate `json:"items"`
}

// MaxPackages bounds the list and the names of one job.
const MaxPackages = 1500

var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,99}(:[a-z0-9-]{1,20})?$`)

// PackageNameOK: a Debian package name, never something apt could take for
// a flag, a version ("a=1"), a pattern or a removal ("a-").
func PackageNameOK(n string) bool { return packageName.MatchString(n) && !strings.HasSuffix(n, "-") }
