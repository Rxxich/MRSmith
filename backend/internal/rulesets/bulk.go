package rulesets

import (
	"errors"
	"time"

	"mrsmith/internal/store"
)

// Bulk changes apply to many sets at once from the list of sets. They touch
// only settings that do not change the rules, so nothing is rebuilt.

// MaxBulk caps how many sets one bulk request may name.
const MaxBulk = 1000

// SetInterval changes how often the given sets check their sources. The
// next check is counted from the last one, as when editing a single set.
func (m *Manager) SetInterval(ids []string, minutes int) (int, error) {
	if minutes != 0 && (minutes < MinIntervalM || minutes > MaxIntervalM) {
		return 0, invalid("интервал: от %d минут до 4 недель или только вручную", MinIntervalM)
	}
	return m.modifyMany(ids, func(rs *Ruleset) {
		if rs.IntervalMin == minutes {
			return
		}
		rs.IntervalMin = minutes
		rs.State.NextRunAt = nextRun(rs.State.LastRunAt, minutes)
		// A planned retry stays: it is sooner than any interval.
		if rs.Retry.Retrying() && minutes > 0 {
			rs.State.NextRunAt = rs.Retry.NextAt
		}
		if minutes == 0 {
			rs.Retry = RetryState{}
		}
	})
}

// SetNotify turns Telegram notices about changes on or off for the sets.
func (m *Manager) SetNotify(ids []string, on bool) (int, error) {
	return m.modifyMany(ids, func(rs *Ruleset) { rs.Notify = on })
}

// DeleteMany removes the sets and reports how many were removed.
func (m *Manager) DeleteMany(ids []string) (int, error) {
	n := 0
	for _, id := range ids {
		err := m.Delete(id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RefreshMany puts the sets in the update queue, as if the refresh button
// was pressed on each. Sets already waiting or being built are skipped.
func (m *Manager) RefreshMany(ids []string) int {
	n := 0
	for _, id := range ids {
		if _, err := m.Get(id); err != nil {
			continue
		}
		if m.Enqueue(id, "manual") {
			n++
		}
	}
	return n
}

func (m *Manager) modifyMany(ids []string, fn func(rs *Ruleset)) (int, error) {
	n := 0
	now := time.Now().UTC()
	err := store.ModifyEach(m.db, store.Rulesets, ids, func(_ string, rs *Ruleset) {
		fn(rs)
		rs.UpdatedAt = now
		n++
	})
	return n, err
}
