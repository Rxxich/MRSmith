// Package prefs keeps the few panel settings that are changed from the UI
// rather than from environment variables.
package prefs

import (
	"errors"

	"mrsmith/internal/store"
)

const key = "prefs"

type Prefs struct {
	// NotifyErrors sends a Telegram notice when a set's automatic updates
	// keep failing after all retries, and when it works again.
	NotifyErrors bool `json:"notifyErrors"`
	// IPInfoOff turns off the IP databases (on by default); IPCities
	// takes the city database instead of the country one.
	IPInfoOff bool `json:"ipInfoOff"`
	IPCities  bool `json:"ipCities"`
	// Map holds the settings of the map page.
	Map MapSettings `json:"map"`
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
	// Events: rare sights on the map (a rocket launch, meteors, storms, a
	// comet). Off unless turned on.
	Events bool `json:"events,omitempty"`
}

// Tracers are the looks a tracer may have.
var Tracers = []string{"comet", "pulse", "dash", "beam"}

// DefaultVisual is everything on, at normal speed and brightness.
func DefaultVisual() MapVisual {
	return MapVisual{NightLights: true, Atmosphere: true, Spin: true, SpinSpeed: 2, Arcs: true, Heat: true, HeatDays: 7,
		ISS: true, Glow: 100, MaxBursts: 40, Tracer: "comet"}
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
