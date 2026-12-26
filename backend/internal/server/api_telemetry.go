package server

import (
	"fmt"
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
	p := prefs.Load(s.db)
	return telemetry.XrayQuery{
		Node: node, From: now.Add(-span(r, 24*time.Hour)), To: now,
		User: truncate(q.Get("user"), 100), IP: truncate(q.Get("ip"), 60), Host: truncate(q.Get("host"), 200),
		Ru: s.ruWhy(p), RuFree: p.RuFree, OnlyRu: q.Get("ru") == "1", OnlyBlocked: q.Get("block") == "1", Version: s.ruVersion(p),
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
func (s *Server) ruWhy(p prefs.Prefs) func(host string) string {
	list, _ := ruDomains(p)
	names := telemetry.NewDomains(list)
	skip := make(map[uint]bool, len(p.RuSkip))
	for _, n := range p.RuSkip {
		skip[n.ASN] = true
	}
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
			case skip[in.ASN]:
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
func (s *Server) ruVersion(p prefs.Prefs) string {
	h := fnv.New64a()
	list, _ := ruDomains(p)
	for _, d := range list {
		_, _ = io.WriteString(h, d+"\n")
	}
	for _, n := range p.RuSkip {
		_, _ = fmt.Fprintf(h, "AS%d\n", n.ASN)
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
	// Free are the nodes left out.
	Free []string `json:"free,omitempty"`
	// Skipped are the entries of a list just saved that are no domains.
	Skipped []string            `json:"skipped,omitempty"`
	Report  *telemetry.RuReport `json:"report,omitempty"`
}

func (s *Server) russianNow() (*ruWatch, error) {
	p := prefs.Load(s.db)
	list, own := ruDomains(p)
	out := &ruWatch{On: !p.RuOff, Owners: s.ipinfo != nil && s.ipinfo.Ready(), Domains: len(list), Own: own, Free: p.RuFree}
	if !out.On {
		return out, nil
	}
	now := time.Now().UTC()
	rep, err := s.tm.Russian(telemetry.RuQuery{From: now.Add(-24 * time.Hour), To: now, Seen: p.RuSeen, Why: s.ruWhy(p), Version: s.ruVersion(p), Free: p.RuFree})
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

// networksText is the list of networks as ParseNetworks reads it.
func networksText(list []prefs.Network) string {
	var b strings.Builder
	for _, n := range list {
		fmt.Fprintf(&b, "AS%d", n.ASN)
		if n.Name != "" {
			b.WriteString(" # " + n.Name)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// handleRussianList returns the list of domains as text to edit.
func (s *Server) handleRussianList(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	p := prefs.Load(s.db)
	list, own := ruDomains(p)
	writeJSON(w, http.StatusOK, map[string]any{"text": strings.Join(list, "\n"), "own": own, "skip": networksText(p.RuSkip), "free": append([]string{}, p.RuFree...)})
	return nil
}

// handleRussianSet marks the news as seen, turns the warning on or off, or
// saves the list of domains (an empty text brings the default one back) and
// the networks left out: the whole list, or one more; and the nodes left out.
func (s *Server) handleRussianSet(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	var in struct {
		On   *bool   `json:"on"`
		Seen bool    `json:"seen"`
		List *string `json:"list"`
		Skip *string `json:"skip"`
		Add  string  `json:"add"`
		// Free: nodes there are no more are passed over.
		Free *[]string `json:"free"`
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
	var nets []prefs.Network
	if text := in.Add; text != "" || in.Skip != nil {
		if in.Skip != nil {
			text = *in.Skip
		} else {
			text = networksText(prefs.Load(s.db).RuSkip) + "\n" + text
		}
		got, bad := telemetry.ParseNetworks(text)
		if len(got) > telemetry.MaxRuNetworks {
			return apperr.Bad("слишком много сетей: %d, а можно %d", len(got), telemetry.MaxRuNetworks)
		}
		if len(bad) > 0 {
			return apperr.Bad("это не номер сети: %s. Нужен номер AS, например AS13238", truncate(strings.Join(bad, ", "), 100))
		}
		for _, n := range got {
			nets = append(nets, prefs.Network{ASN: n.ASN, Name: n.Name})
		}
	}
	var free []string
	if in.Free != nil {
		var err error
		if free, err = s.ruFree(*in.Free); err != nil {
			return err
		}
	}
	if _, err := prefs.Update(s.db, func(p *prefs.Prefs) {
		if in.Free != nil {
			p.RuFree = free
		}
		if in.Skip != nil || in.Add != "" {
			p.RuSkip = nets
		}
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

// ruFree makes a list of nodes to leave out from what the admin ticked. A
// deleted node whose data is kept stays there: it is not shown to be ticked.
func (s *Server) ruFree(ids []string) ([]string, error) {
	if s.nodes == nil {
		return nil, nil
	}
	list, err := s.nodes.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range list {
		if slices.Contains(ids, n.ID) {
			out = append(out, n.ID)
		}
	}
	was := prefs.Load(s.db).RuFree
	for _, k := range s.nodes.Kept() {
		if slices.Contains(was, k.ID) {
			out = append(out, k.ID)
		}
	}
	slices.Sort(out)
	return out, nil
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
	out.Info = s.addrInfo()
	return out, nil
}

// addrInfo tells the owners of addresses for one request; nil without the
// IP databases.
func (s *Server) addrInfo() func(addr string) telemetry.AddrInfo {
	if s.ipinfo == nil || !s.ipinfo.Ready() {
		return nil
	}
	memo := map[string]telemetry.AddrInfo{}
	return func(addr string) telemetry.AddrInfo {
		in, ok := memo[addr]
		if !ok {
			i := s.ipinfo.Lookup(addr)
			in = telemetry.AddrInfo{ASN: i.ASN, Org: i.Org, Country: i.Country, CountryName: i.CountryName, City: i.City}
			memo[addr] = in
		}
		return in
	}
}

// handleXrayVisits is the journal: who went where and when, the latest first.
func (s *Server) handleXrayVisits(w http.ResponseWriter, r *http.Request) error {
	q, err := s.xrayQuery(r)
	if err != nil {
		return err
	}
	off, n := pageOf(r)
	rep, err := s.tm.Visits(telemetry.VisitQuery{XrayQuery: q, Text: truncate(r.URL.Query().Get("q"), 100)}, off, n)
	if err != nil {
		return err
	}
	if info := s.addrInfo(); info != nil {
		rep.Rows = slices.Clone(rep.Rows) // these are remembered for others
		for i := range rep.Rows {
			if v := &rep.Rows[i]; !v.Site {
				v.AddrInfo = info(v.Key)
			}
		}
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

// handleXrayVisit tells one line of the journal in full.
func (s *Server) handleXrayVisit(w http.ResponseWriter, r *http.Request) error {
	q, err := s.xrayQuery(r)
	if err != nil {
		return err
	}
	v := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339, v.Get("from"))
	to, err2 := time.Parse(time.RFC3339, v.Get("to"))
	if err1 != nil || err2 != nil || to.Before(from) {
		return badRequest("непонятное время")
	}
	if early := q.To.AddDate(0, 0, -s.tm.KeepDays()-1); from.Before(early) {
		from = early
	}
	if to.After(q.To) {
		to = q.To
	}
	q.From, q.To = from, to
	rows, more, err := s.tm.VisitRows(q, truncate(v.Get("who"), 100), truncate(v.Get("key"), 255))
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []telemetry.VisitRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows, "more": more})
	return nil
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

// handleClearXrayErrors drops the stored error lines, of one node or of all.
func (s *Server) handleClearXrayErrors(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	if err := s.tm.ClearXrayErrors(node); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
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
	q := telemetry.DecisionQuery{Node: node, Text: truncate(r.URL.Query().Get("q"), 100), Limit: n, Offset: off, OnlyClients: r.URL.Query().Get("clients") == "1", Without: s.keptNodes()}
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
