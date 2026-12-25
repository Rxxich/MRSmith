package server

import (
	"hash/fnv"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/prefs"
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

// xrayQuery reads the filters all Xray lists share.
func (s *Server) xrayQuery(r *http.Request) (telemetry.XrayQuery, error) {
	if err := s.telemetryOn(); err != nil {
		return telemetry.XrayQuery{}, err
	}
	node, err := queryNode(r)
	if err != nil {
		return telemetry.XrayQuery{}, err
	}
	q := r.URL.Query()
	now := time.Now().UTC()
	list, _ := ruDomains(prefs.Load(s.db))
	return telemetry.XrayQuery{
		Node: node, From: now.Add(-span(r, 24*time.Hour)), To: now,
		User: truncate(q.Get("user"), 100), IP: truncate(q.Get("ip"), 60), Host: truncate(q.Get("host"), 200),
		Ru: s.ruWhy(list), OnlyRu: q.Get("ru") == "1", OnlyBlocked: q.Get("block") == "1", Version: s.ruVersion(list),
	}, nil
}

func (s *Server) handleXray(w http.ResponseWriter, r *http.Request) error {
	q, err := s.xrayQuery(r)
	if err != nil {
		return err
	}
	rep, err := s.tm.QueryXray(q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "keepDays": s.tm.KeepDays()})
	return nil
}

// handleXrayClients lists the clients with their addresses, page by page.
func (s *Server) handleXrayClients(w http.ResponseWriter, r *http.Request) error {
	q, err := s.xrayQuery(r)
	if err != nil {
		return err
	}
	rep, err := s.tm.QueryXray(q)
	if err != nil {
		return err
	}
	rows := rep.Clients
	if text := strings.ToLower(strings.TrimSpace(truncate(r.URL.Query().Get("q"), 100))); text != "" {
		rows = slices.DeleteFunc(rows, func(u telemetry.UserRow) bool {
			return !strings.Contains(strings.ToLower(u.User), text) &&
				!slices.ContainsFunc(u.Addrs, func(a telemetry.ClientAddr) bool { return strings.HasPrefix(a.IP, text) })
		})
	}
	telemetry.SortClients(rows, r.URL.Query().Get("sort"))
	off, n := pageOf(r)
	writeJSON(w, http.StatusOK, telemetry.PageOf(rows, off, n))
	return nil
}

// handleXrayRejects lists the addresses Xray refused, page by page.
func (s *Server) handleXrayRejects(w http.ResponseWriter, r *http.Request) error {
	q, err := s.xrayQuery(r)
	if err != nil {
		return err
	}
	rep, err := s.tm.QueryXray(q)
	if err != nil {
		return err
	}
	off, n := pageOf(r)
	writeJSON(w, http.StatusOK, telemetry.PageOf(rep.Rejects, off, n))
	return nil
}

// ruDomains is the list in force, and whether it is the admin's own.
func ruDomains(p prefs.Prefs) (list []string, own bool) {
	if p.RuDomains != nil {
		return p.RuDomains, true
	}
	list, _ = telemetry.ParseDomains(telemetry.RuDefault)
	return list, false
}

// ruWhy tells why a destination is Russian: the list of domains for a name,
// the owner or the place for an address. It remembers the answers of one
// request.
func (s *Server) ruWhy(list []string) func(host string) string {
	names := telemetry.NewDomains(list)
	memo := map[string]string{}
	owners := s.ipinfo != nil && s.ipinfo.Ready()
	return func(host string) string {
		why, ok := memo[host]
		if ok {
			return why
		}
		if a, err := netip.ParseAddr(host); err != nil {
			why = names.Why(host)
		} else if owners && !a.IsPrivate() && !a.IsLoopback() {
			switch in := s.ipinfo.Lookup(host); {
			case in.ASN != 0 && s.ipinfo.RussianAS(in.ASN):
				why = telemetry.RuAS
			case in.Country == "RU":
				why = telemetry.RuGeo
			}
		}
		memo[host] = why
		return why
	}
}

// ruVersion changes when the answers of ruWhy may.
func (s *Server) ruVersion(list []string) string {
	h := fnv.New64a()
	for _, d := range list {
		_, _ = io.WriteString(h, d+"\n")
	}
	version := strconv.FormatUint(h.Sum64(), 16)
	if s.ipinfo != nil {
		version += s.ipinfo.Version()
	}
	return version
}

// handleRussian tells whether clients went to Russian addresses the admin
// has not seen yet, over a day.
func (s *Server) handleRussian(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	return s.writeRussian(w, nil)
}

// ruWatch is the warning about Russian addresses and what it is made from.
type ruWatch struct {
	On bool `json:"on"`
	// Owners: without the IP databases only names are looked at.
	Owners bool `json:"owners"`
	// Domains is the size of the list, Own: it is not the default one.
	Domains int  `json:"domains"`
	Own     bool `json:"own"`
	// Skipped are the entries of a list just saved that are no domains.
	Skipped []string            `json:"skipped,omitempty"`
	Report  *telemetry.RuReport `json:"report,omitempty"`
}

func (s *Server) russianNow() (*ruWatch, error) {
	p := prefs.Load(s.db)
	list, own := ruDomains(p)
	out := &ruWatch{On: !p.RuOff, Owners: s.ipinfo != nil && s.ipinfo.Ready(), Domains: len(list), Own: own}
	if !out.On {
		return out, nil
	}
	now := time.Now().UTC()
	rep, err := s.tm.Russian(telemetry.RuQuery{From: now.Add(-24 * time.Hour), To: now, Seen: p.RuSeen, Why: s.ruWhy(list), Version: s.ruVersion(list)})
	if err != nil {
		return nil, err
	}
	out.Report = rep
	return out, nil
}

func (s *Server) writeRussian(w http.ResponseWriter, skipped []string) error {
	out, err := s.russianNow()
	if err != nil {
		return err
	}
	out.Skipped = skipped
	writeJSON(w, http.StatusOK, out)
	return nil
}

// handleRussianList returns the list of domains as text to edit.
func (s *Server) handleRussianList(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	list, own := ruDomains(prefs.Load(s.db))
	writeJSON(w, http.StatusOK, map[string]any{"text": strings.Join(list, "\n"), "own": own})
	return nil
}

// handleRussianSet marks the news as seen, turns the warning on or off, or
// saves the list of domains (an empty text brings the default one back).
func (s *Server) handleRussianSet(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	var in struct {
		On   *bool   `json:"on"`
		Seen bool    `json:"seen"`
		List *string `json:"list"`
	}
	if err := decodeJSON(w, r, &in, 256<<10); err != nil {
		return err
	}
	var list, skipped []string
	if in.List != nil {
		list, skipped = telemetry.ParseDomains(*in.List)
		if len(list) > telemetry.MaxRuDomains {
			return apperr.Bad("слишком много доменов: %d, а можно %d", len(list), telemetry.MaxRuDomains)
		}
		if len(list) == 0 && strings.TrimSpace(*in.List) != "" {
			return apperr.Bad("в списке нет ни одного домена")
		}
		if base, _ := telemetry.ParseDomains(telemetry.RuDefault); slices.Equal(base, list) {
			list = nil
		}
	}
	if _, err := prefs.Update(s.db, func(p *prefs.Prefs) {
		if in.On != nil {
			p.RuOff = !*in.On
		}
		if in.Seen {
			p.RuSeen = time.Now().UTC()
		}
		if in.List != nil {
			p.RuDomains = list
		}
	}); err != nil {
		return err
	}
	return s.writeRussian(w, skipped[:min(len(skipped), 20)])
}

// destQuery reads the filters of the destination lists.
func (s *Server) destQuery(r *http.Request) (telemetry.DestQuery, error) {
	xq, err := s.xrayQuery(r)
	if err != nil {
		return telemetry.DestQuery{}, err
	}
	q := r.URL.Query()
	off, n := pageOf(r)
	out := telemetry.DestQuery{XrayQuery: xq, Kind: q.Get("kind"), Text: truncate(q.Get("q"), 100), Sort: q.Get("sort"), Offset: off, Limit: n}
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
	level := r.URL.Query().Get("level")
	if level != "" && level != "error" && level != "warning" {
		return badRequest("неизвестный уровень")
	}
	off, n := pageOf(r)
	lines, err := s.tm.XrayErrors(node, truncate(r.URL.Query().Get("q"), 100), level, off, n)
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
	off, n := pageOf(r)
	q := telemetry.DecisionQuery{Node: node, Text: truncate(r.URL.Query().Get("q"), 100), Limit: n, Offset: off, OnlyClients: r.URL.Query().Get("clients") == "1"}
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
