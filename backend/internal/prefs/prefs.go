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
