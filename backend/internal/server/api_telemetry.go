package server

import (
	"net/http"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
)

func (s *Server) telemetryOn() error {
	if s.tm == nil {
		return apperr.NotFound("журналы нод выключены")
	}
	return nil
}

// span reads ?range=hour|day|week|month.
func span(r *http.Request, def time.Duration) time.Duration {
	switch r.URL.Query().Get("range") {
	case "month":
		return 30 * 24 * time.Hour
	case "hour":
		return time.Hour
	case "day":
		return 24 * time.Hour
	case "week":
		return 7 * 24 * time.Hour
	}
	return def
}

func queryNode(r *http.Request) (string, error) {
	n := r.URL.Query().Get("node")
	if n != "" && !store.IsID(n) {
		return "", apperr.Bad("неизвестная нода")
	}
	return n, nil
}

func (s *Server) handleXray(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	now := time.Now().UTC()
	rep, err := s.tm.QueryXray(telemetry.XrayQuery{
		Node: node, From: now.Add(-span(r, 24*time.Hour)), To: now,
		User: truncate(q.Get("user"), 100), IP: truncate(q.Get("ip"), 60), Host: truncate(q.Get("host"), 200), Limit: 100,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "keepDays": s.tm.KeepDays()})
	return nil
}

// destQuery reads the filters of the destination lists.
func (s *Server) destQuery(r *http.Request) (telemetry.DestQuery, error) {
	if err := s.telemetryOn(); err != nil {
		return telemetry.DestQuery{}, err
	}
	node, err := queryNode(r)
	if err != nil {
		return telemetry.DestQuery{}, err
	}
	q := r.URL.Query()
	now := time.Now().UTC()
	out := telemetry.DestQuery{
		XrayQuery: telemetry.XrayQuery{
			Node: node, From: now.Add(-span(r, 24*time.Hour)), To: now,
			User: truncate(q.Get("user"), 100), IP: truncate(q.Get("ip"), 60), Host: truncate(q.Get("host"), 200), Limit: PageSize,
		},
		Kind: q.Get("kind"), Text: truncate(q.Get("q"), 100), Sort: q.Get("sort"), Offset: pageOffset(r),
	}
	switch out.Kind {
	case telemetry.DestSite, telemetry.DestIP, telemetry.DestNet:
	default:
		return out, badRequest("неизвестный вид списка")
	}
	if s.ipinfo != nil && s.ipinfo.Ready() {
		memo := map[string]telemetry.AddrInfo{}
		out.Info = func(addr string) telemetry.AddrInfo {
			in, ok := memo[addr]
			if !ok {
				i := s.ipinfo.Lookup(addr)
				in = telemetry.AddrInfo{ASN: i.ASN, Org: i.Org, Country: i.Country, CountryName: i.CountryName, City: i.City}
				memo[addr] = in
			}
			return in
		}
	}
	return out, nil
}

// handleXrayDests lists where clients went: sites, addresses or networks.
func (s *Server) handleXrayDests(w http.ResponseWriter, r *http.Request) error {
	q, err := s.destQuery(r)
	if err != nil {
		return err
	}
	rep, err := s.tm.QueryDests(q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "owners": q.Info != nil})
	return nil
}

// handleXrayDest tells the names and clients of one row of that list.
func (s *Server) handleXrayDest(w http.ResponseWriter, r *http.Request) error {
	q, err := s.destQuery(r)
	if err != nil {
		return err
	}
	q.Limit = 200
	d, err := s.tm.Dest(q, truncate(r.URL.Query().Get("key"), 255))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

func (s *Server) handleXrayErrors(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	lines, err := s.tm.XrayErrors(node, 200)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, lines)
	return nil
}

func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	q := telemetry.DecisionQuery{Node: node, Text: truncate(r.URL.Query().Get("q"), 100), Limit: PageSize, Offset: pageOffset(r)}
	if r.URL.Query().Get("range") != "" && r.URL.Query().Get("range") != "active" {
		q.Since = time.Now().Add(-span(r, 24*time.Hour))
	}
	rep, err := s.tm.Decisions(q)
	if err != nil {
		return err
	}
	out := struct {
		*telemetry.DecisionReport
		// Unbanning: node → addresses its agent has yet to lift.
		Unbanning map[string][]string `json:"unbanning,omitempty"`
	}{DecisionReport: rep}
	if s.nodes != nil {
		for _, d := range rep.Items {
			if _, ok := out.Unbanning[d.Node]; ok {
				continue
			}
			if list := s.nodes.Unbanning(d.Node); len(list) > 0 {
				if out.Unbanning == nil {
					out.Unbanning = map[string][]string{}
				}
				out.Unbanning[d.Node] = list
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// handleUnban asks a node's agent to lift the bans of an address.
func (s *Server) handleUnban(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var in struct {
		Node string `json:"node"`
		IP   string `json:"ip"`
	}
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	if err := s.nodes.Unban(in.Node, in.IP); err != nil {
		return err
	}
	s.log.Info("unban requested", "node", in.Node, "ip", in.IP)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	return nil
}
