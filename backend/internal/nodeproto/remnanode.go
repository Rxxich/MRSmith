package nodeproto

import (
	"regexp"
	"time"
)

// Jobs are work the panel asks of a node in manage mode: installing
// Remnanode, restarting or updating it. What each kind may do is fixed in
// the agent; the panel sends only parameters, never commands or paths.
const (
	JobInstall = "install" // Docker, Remnanode, nginx, stub, extras
	JobRestart = "restart" // restart the node and nginx containers
	JobUpdate  = "update"  // pull fresh images and start them
	JobLogs    = "logs"    // the last lines of the node and nginx logs
	// JobCrowdSec installs CrowdSec with the nftables bouncer.
	JobCrowdSec = "crowdsec"
	// JobCore puts another version of the core fork into a node that runs it.
	JobCore = "core"
	// JobAgent replaces the agent with the panel's build of it and restarts it.
	JobAgent = "agent"
)

// Job states and step states.
const (
	JobRunning = "running"
	JobDone    = "done"
	JobFailed  = "failed"

	StepWait = "wait"
	StepRun  = "run"
	StepOK   = "ok"
	StepFail = "fail"
	StepSkip = "skip"
)

// Job is one piece of work for the agent; it runs once.
type Job struct {
	ID       string        `json:"id"`
	Kind     string        `json:"kind"`
	Install  *InstallSpec  `json:"install,omitempty"`
	CrowdSec *CrowdSecSpec `json:"crowdsec,omitempty"`
	Optimize *OptimizeSpec `json:"optimize,omitempty"`
	Probe    *ProbeSpec    `json:"probe,omitempty"`
	SSH      *SSHSpec      `json:"ssh,omitempty"`
	Updates  *UpdatesSpec  `json:"updates,omitempty"`
	Cleanup  *CleanupSpec  `json:"cleanup,omitempty"`
	IPv6     *IPv6Spec     `json:"ipv6,omitempty"`
	Packages *PackagesSpec `json:"packages,omitempty"`
	Core     *CoreSpec     `json:"core,omitempty"`
	Images   *ImagesSpec   `json:"images,omitempty"`
}

// CoreSpec names the release of CoreRepo to put in; empty: the latest.
type CoreSpec struct {
	Tag string `json:"tag,omitempty"`
}

// CrowdSecSpec is how CrowdSec is set up (as in remnanode-tools).
type CrowdSecSpec struct {
	// Scope: "ssh" bans only on the SSH ports (mobile carriers keep thousands
	// of users behind one address), "all" on every port.
	Scope string `json:"scope"`
	// Whitelist is never banned: the panel addresses and the owner's.
	Whitelist []string `json:"whitelist,omitempty"`
	// Enroll is the owner's key of the CrowdSec console: the server joins
	// their account and gets the lists chosen there. Name is shown there.
	Enroll string `json:"enroll,omitempty"`
	Name   string `json:"name,omitempty"`
}

// EnrollKeyOK: letters, digits and dashes, never something cscli could
// take for a flag.
func EnrollKeyOK(k string) bool { return enrollKey.MatchString(k) }

var enrollKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{7,99}$`)

// Stub kinds: what a visitor of the domain sees.
const (
	StubNone   = "none"    // location / answers 401
	StubStatic = "static"  // a site template from TemplateRepo
	StubApp    = "service" // a harmless web app in Docker behind nginx
)

// InstallSpec mirrors the remnanode-tools install wizard.
type InstallSpec struct {
	Domain string `json:"domain"`
	// CertID is the panel certificate for the domain; it is assigned to the
	// node (target "remnanode") so renewals reach it too.
	CertID    string `json:"certId"`
	SecretKey string `json:"secretKey,omitempty"`
	// Image is one of ExtraImages; empty: the official one.
	Image string `json:"image,omitempty"`
	// Version is the tag of the image.
	Version  string `json:"version"`
	NodePort int    `json:"nodePort"`
	// Stealth renames containers, folders and the image after BaseName.
	Stealth  bool   `json:"stealth,omitempty"`
	BaseName string `json:"baseName,omitempty"`
	Stub     string `json:"stub"`
	Template string `json:"template,omitempty"`
	// Uniquify gives the template its own class names and hashes.
	Uniquify bool   `json:"uniquify,omitempty"`
	Service  string `json:"service,omitempty"`
	AppPort  int    `json:"appPort,omitempty"`
	// XHTTPPath and GRPCPath are the transport locations in nginx.
	XHTTPPath string `json:"xhttpPath"`
	GRPCPath  string `json:"grpcPath"`
	// Core swaps in the Xray core fork of CoreRepo (CoreTag, or the latest).
	// Not with ImageLegiz: it has the fork inside.
	Core    bool   `json:"core,omitempty"`
	CoreTag string `json:"coreTag,omitempty"`
	// Logs keeps Xray access and error logs on the host for LogDays.
	Logs    bool `json:"logs,omitempty"`
	LogDays int  `json:"logDays,omitempty"`
	// Firewall turns on ufw: SSH, 80, 443, and the node port only from PanelIPs
	// (open to all when the list is empty).
	Firewall bool     `json:"firewall,omitempty"`
	PanelIPs []string `json:"panelIps,omitempty"`
	// Replace allows the agent to put this node in place of one it did not
	// make; the old folder stays as a copy.
	Replace bool `json:"replace,omitempty"`
}

// JobState is what the agent reports about a job.
type JobState struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Status   string    `json:"status"`
	Steps    []JobStep `json:"steps"`
	Error    string    `json:"error,omitempty"`
	Output   string    `json:"output,omitempty"` // logs for JobLogs
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
}

type JobStep struct {
	Name    string    `json:"name"`
	Title   string    `json:"title"`
	Status  string    `json:"status"`
	Note    string    `json:"note,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

// RemnanodeStatus is the node as the agent sees it.
type RemnanodeStatus struct {
	// Installed: a Remnanode layout was found; ByAgent: the agent made it.
	Installed bool   `json:"installed"`
	ByAgent   bool   `json:"byAgent,omitempty"`
	Base      string `json:"base,omitempty"`
	Domain    string `json:"domain,omitempty"`
	Image     string `json:"image,omitempty"`
	// State of the node container ("running", "restarting", "exited"...).
	State     string    `json:"state,omitempty"`
	Restarts  int       `json:"restarts,omitempty"`
	StartedAt time.Time `json:"startedAt,omitzero"`
	Proxy     string    `json:"proxy,omitempty"` // state of the nginx container
	Core      string    `json:"core,omitempty"`  // Xray version inside the node
	Stealth   bool      `json:"stealth,omitempty"`
	Docker    string    `json:"docker,omitempty"`
	Note      string    `json:"note,omitempty"`
	// CanReplace: the agent knows InstallSpec.Replace.
	CanReplace bool `json:"canReplace,omitempty"`
	// CustomCore: the core fork is mounted over the one of the image, and the
	// agent knows JobCore.
	CustomCore bool `json:"customCore,omitempty"`
	// Setup is how the agent installed the node.
	Setup *RemnanodeSetup `json:"setup,omitempty"`
}

// RemnanodeSetup is what the wizard starts from when a node is installed again.
type RemnanodeSetup struct {
	Image     string `json:"image,omitempty"`
	Version   string `json:"version"`
	NodePort  int    `json:"nodePort"`
	Stub      string `json:"stub"`
	Template  string `json:"template,omitempty"` // agents since 1.2.7
	Uniquify  bool   `json:"uniquify,omitempty"` // known when Template is
	Service   string `json:"service,omitempty"`
	AppPort   int    `json:"appPort,omitempty"`
	XHTTPPath string `json:"xhttpPath"`
	GRPCPath  string `json:"grpcPath"`
	Core      bool   `json:"core,omitempty"`
	Logs      bool   `json:"logs,omitempty"`
	LogDays   int    `json:"logDays,omitempty"` // agents since 1.2.7
	Firewall  bool   `json:"firewall,omitempty"`
}

// Fixed sources: the agent takes these and nothing the panel names.
const (
	NodeImage    = "remnawave/node"
	CoreRepo     = "Jolymmiles/Xray-core"
	TemplateRepo = "Mrvibecodic/node-templates"

	// ImageLegiz is the official node built with the core of CoreRepo inside.
	ImageLegiz = "legiz"
	LegizImage = "ghcr.io/legiz-ru/remnanode-smux"
	LegizRepo  = "legiz-ru/remnanode-smux"
)

// ExtraImages are the images an agent can take besides the official one.
var ExtraImages = []string{ImageLegiz}

// NodeImageOf is the image InstallSpec.Image names; empty when unknown.
func NodeImageOf(name string) string {
	switch name {
	case "":
		return NodeImage
	case ImageLegiz:
		return LegizImage
	}
	return ""
}

// NodeVersions are the image tags offered first (as in remnanode-tools).
var NodeVersions = []string{"latest", "3.4.3", "3.2.2", "2.8.0"}

// StubService is a web app that can stand in front of the node.
type StubService struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	Port  int    `json:"port"`
	Note  string `json:"note"`
}

// StubServices is the fixed list of stand-in apps.
var StubServices = []StubService{
	{"filebrowser", "filebrowser/filebrowser", 80, "веб-файловый менеджер"},
	{"memos", "neosmemo/memos:stable", 5230, "заметки"},
	{"pingvin-share", "stonith404/pingvin-share", 3000, "обмен файлами"},
	{"excalidraw", "excalidraw/excalidraw", 80, "доска для схем"},
	{"searxng", "searxng/searxng", 8080, "метапоисковик"},
	{"sharry", "jlesage/sharry", 9090, "обмен файлами"},
	{"audiobookshelf", "advplyr/audiobookshelf", 80, "аудиокниги"},
	{"kavita", "jvmilazz0/kavita", 5000, "читалка"},
	{"kodbox", "kodcloud/kodbox", 80, "облачный диск"},
	{"navidrome", "deluan/navidrome", 4533, "музыкальный сервер"},
	{"gitea", "gitea/gitea", 3000, "git-хостинг"},
	{"fluffy-web", "aceberg/fluffychat", 80, "matrix-клиент"},
}

// StealthNames are suggested base names for stealth mode.
var StealthNames = []string{"webcache", "edge-cache", "app-worker", "media-cache", "site-proxy", "data-sync", "cache-node", "static-edge", "web-app", "content-cdn"}

// Defaults of the wizard.
const (
	DefaultNodePort  = 2222
	DefaultAppPort   = 9977
	DefaultXHTTPPath = "/xhttppath/"
	DefaultGRPCPath  = "/grpcpath"
	DefaultLogDays   = 30
)

var (
	VersionRe  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,40}$`)
	BaseNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	URLPathRe  = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{1,128}$`)
	TemplateRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
	CoreTagRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	secretRe   = regexp.MustCompile(`^[A-Za-z0-9+/=._-]+$`)
	DomainRe   = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$`)
)

// FindService returns a stand-in app by name.
func FindService(name string) (StubService, bool) {
	for _, s := range StubServices {
		if s.Name == name {
			return s, true
		}
	}
	return StubService{}, false
}

// ValidSecret checks a Remnawave SECRET_KEY (base64 of the node keys).
func ValidSecret(v string) bool { return len(v) >= 16 && len(v) <= 16384 && secretRe.MatchString(v) }
