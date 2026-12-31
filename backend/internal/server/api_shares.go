package server

import (
	"net/http"
	"time"

	"mrsmith/internal/telemetry"
)

// handleShares tells how the last day, or another ?range=, splits: the
// clients by the node each uses most, the addresses the block lists kept out
// by list.
func (s *Server) handleShares(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	now := time.Now().UTC()
	from := now.Add(-span(r, 24*time.Hour))
	clients, err := s.tm.Homes(from, now)
	if err != nil {
		return err
	}
	hits, err := s.tm.BlockListHits(telemetry.ListQuery{Since: from, Limit: 1})
	if err != nil {
		return err
	}
	lists := make([]telemetry.Count, 0, len(hits.Lists))
	for _, l := range hits.Lists {
		lists = append(lists, telemetry.Count{Name: l.ID, Count: l.IPs})
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": clients, "lists": lists, "keepDays": s.tm.KeepDays()})
	return nil
}
