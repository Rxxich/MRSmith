// Package prefs keeps the few panel settings that are changed from the UI
// rather than from environment variables.
package prefs

import (
	"errors"
	"regexp"
	"time"

	"mrsmith/internal/store"
)

const key = "prefs"

type Prefs struct {
	// Notices holds the switches of the Telegram notices that were touched,
	// see notices.go. NotifyErrors and AttacksOff are the two there were
	// before 1.2.0, read when Notices says nothing.
	Notices      map[string]bool `json:"notices,omitempty"`
	NotifyErrors bool            `json:"notifyErrors"`
	AttacksOff   bool            `json:"attacksOff,omitempty"`
	// RuOff turns off the warning about clients going to Russian addresses;
	// RuSeen is when the admin last said they saw it.
	RuOff  bool      `json:"ruOff,omitempty"`
	RuSeen time.Time `json:"ruSeen,omitzero"`
	// RuDomains is the admin's own list; nil: the one the panel comes with.
	RuDomains []string `json:"ruDomains,omitempty"`
	// RuSkip are networks whose addresses are not counted as Russian.
	RuSkip []Network `json:"ruSkip,omitempty"`
	// RuFree are nodes where nothing counts as Russian.
	RuFree []string `json:"ruFree,omitempty"`
	// IPInfoOff turns off the IP databases (on by default); IPCities
	// takes the city database instead of the country one, IPPrecise adds a
	// second set of databases to it.
	IPInfoOff bool `json:"ipInfoOff"`
	IPCities  bool `json:"ipCities"`
	IPPrecise bool `json:"ipPrecise,omitempty"`
	// SpareProxy downloads through the proxy from .env what does not come
	// directly.
	SpareProxy bool `json:"spareProxy,omitempty"`
	// Map holds the settings of the map page.
	Map MapSettings `json:"map"`
}

// Network is an autonomous system and what the admin calls it.
type Network struct {
	ASN  uint   `json:"asn"`
	Name string `json:"name,omitempty"`
}

// MapSettings are kept so that the zero value is the default.
type MapSettings struct {
	// AllPeriod shows every source of the chosen period; by default the map
	// shows only sources active within LiveMinutes.
	AllPeriod   bool `json:"allPeriod,omitempty"`
	LiveMinutes int  `json:"liveMinutes,omitempty"`
	// Visual is nil until the effects were saved once: then the defaults.
	Visual *MapVisual `json:"visual,omitempty"`
}

// MapVisual: the look of the map and how much it may cost the browser.
type MapVisual struct {
	NightLights bool `json:"nightLights"` // city lights on the night side
	Atmosphere  bool `json:"atmosphere"`  // the glow around the globe
	Spin        bool `json:"spin"`
	SpinSpeed   int  `json:"spinSpeed"` // 1 slow, 2 normal, 3 fast
	Arcs        bool `json:"arcs"`      // running tracers on arcs
	Heat        bool `json:"heat"`      // the history heat layer
	HeatDays    int  `json:"heatDays"`  // 1, 7 or 30
	ISS         bool `json:"iss"`
	Glow        int  `json:"glow"`      // brightness of effects, percent
	MaxBursts   int  `json:"maxBursts"` // flashes at once
	// Economy: no decorations, 20 frames a second, the globe redrawn only
	// when something moves.
	Economy bool `json:"economy"`
	// Tracer is the look of the lights running along arcs: "comet" (the
	// default; empty means it too), "pulse", "dash" or "beam".
	Tracer string `json:"tracer,omitempty"`
	// ClientTracer and OutTracer are the looks for Xray clients ("flow" by
	// default) and for what the nodes connect to themselves ("wave").
	ClientTracer string `json:"clientTracer,omitempty"`
	OutTracer    string `json:"outTracer,omitempty"`
	// Colors of the layers; an empty one is the panel's own.
	Colors MapColors `json:"colors"`
	// Events: rare sights on the map (a rocket launch, meteors, storms, a
	// comet). Off unless turned on.
	Events bool `json:"events,omitempty"`
	// LandColor gives the land of the living Earth its own colours; by default
	// it is graphite.
	LandColor bool `json:"landColor,omitempty"`
	// Borders of countries on the living Earth, their names and the names of
	// cities. Off unless turned on.
	Borders   bool `json:"borders,omitempty"`
	Countries bool `json:"countries,omitempty"`
	Cities    bool `json:"cities,omitempty"`
}

// Tracers are the looks a tracer may have.
var Tracers = []string{"comet", "pulse", "dash", "beam", "flow", "wave"}

// MapColors are the colours of the map layers, "#rrggbb" or empty.
type MapColors struct {
	CrowdSec string `json:"crowdsec,omitempty"`
	Guard    string `json:"guard,omitempty"`
	List     string `json:"list,omitempty"`
	Client   string `json:"client,omitempty"`
	Out      string `json:"out,omitempty"`
}

var colorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// OK tells whether every colour is empty or "#rrggbb".
func (c MapColors) OK() bool {
	for _, v := range []string{c.CrowdSec, c.Guard, c.List, c.Client, c.Out} {
		if v != "" && !colorRe.MatchString(v) {
			return false
		}
	}
	return true
}

// DefaultVisual is everything on, at normal speed and brightness.
func DefaultVisual() MapVisual {
	return MapVisual{NightLights: true, Atmosphere: true, Spin: true, SpinSpeed: 2, Arcs: true, Heat: true, HeatDays: 7,
		ISS: true, Glow: 100, MaxBursts: 40, Tracer: "comet", ClientTracer: "flow", OutTracer: "wave"}
}

// VisualOrDefault is the saved look, or the default one.
func (m MapSettings) VisualOrDefault() MapVisual {
	if m.Visual == nil {
		return DefaultVisual()
	}
	return *m.Visual
}

// DefaultLiveMinutes is how long a quiet source stays on the map.
const DefaultLiveMinutes = 15

// Live is the window of the map in minutes (0: the whole period).
func (m MapSettings) Live() int {
	if m.AllPeriod {
		return 0
	}
	if m.LiveMinutes < 1 || m.LiveMinutes > 1440 {
		return DefaultLiveMinutes
	}
	return m.LiveMinutes
}

// Load returns the saved settings, or the defaults.
func Load(db *store.DB) Prefs {
	var p Prefs
	if err := db.Get(store.Meta, key, &p); err != nil && !errors.Is(err, store.ErrNotFound) {
		return Prefs{}
	}
	return p
}

// Update changes the settings with fn and saves them.
func Update(db *store.DB, fn func(p *Prefs)) (Prefs, error) {
	p := Load(db)
	fn(&p)
	return p, db.Put(store.Meta, key, p)
}
