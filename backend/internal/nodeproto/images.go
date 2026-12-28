package nodeproto

import (
	"regexp"
	"time"
)

// JobImages asks the registries about the images of the running containers,
// and puts the new ones into the chosen containers.
const JobImages = "images"

// MaxImages bounds the containers of a status and of one job.
const MaxImages = 60

// ImagesSpec: Names are containers of the agent's own list; with none the
// job only asks the registries. What a container is made of is not for the
// panel to say: the agent takes the image its compose file names.
type ImagesSpec struct {
	Names []string `json:"names,omitempty"`
}

// ImagesStatus is the running containers and whether the registry has
// another image under their tag (nil: no Docker, or an old agent).
type ImagesStatus struct {
	// At is when the registries were asked (zero: not yet).
	At time.Time `json:"at,omitzero"`
	// Every is how often, in hours, the agent asks them itself.
	Every int              `json:"every,omitempty"`
	Error string           `json:"error,omitempty"`
	Items []ContainerImage `json:"items"`
}

// ContainerImage is a running container and its image.
type ContainerImage struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// Role is "node" or "nginx" for those of Remnanode, "panel" for MRSmith.
	Role string `json:"role,omitempty"`
	// Built is when the image it runs was made, Version is what it says of
	// itself.
	Built   time.Time `json:"built,omitzero"`
	Version string    `json:"version,omitempty"`
	// New: the registry has another image under the same tag.
	New bool `json:"new,omitempty"`
	// Fixed: it cannot be updated from here. Note says why, or why nothing
	// is known of a new one.
	Fixed bool   `json:"fixed,omitempty"`
	Note  string `json:"note,omitempty"`
}

// ContainerNameRe is what Docker takes for a name.
var ContainerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
