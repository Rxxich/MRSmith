package server

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/prefs"
	"mrsmith/internal/telemetry"
)

// ---- heat ---------------------------------------------------------------------

// heatCell is a place where unwanted traffic came from over the heat days:
// addresses that were refused or banned (block list addresses count only
// when they knocked). Cells are about 0.1° across: a city each.
type heatCell struct {
	Lat    float64        `json:"lat"`
	Lon    float64        `json:"lon"`
	Place  string         `json:"place"`
	Exact  bool           `json:"exact,omitempty"`
	IPs    int            `json:"ips"`
	Events int            `json:"events"`
	Nodes  int            `json:"nodes"`
	Top    string         `json:"top"`
	Kinds  map[string]int `json:"kinds"`
	ips    map[string]int
	nodes  map[string]bool
}

const maxHeatCells = 1500

var heatCache struct {
	sync.Mutex
	key   string
	at    time.Time
	cells []heatCell
}

// mapHeat sums the history of the heat days by place (cached for a minute:
// the map asks every 15 seconds).
func (s *Server) mapHeat(node string, without []string, days int) ([]heatCell, error) {
	key := fmt.Sprintf("%s|%s|%d", node, without, days)
	heatCache.Lock()
	defer heatCache.Unlock()
	if heatCache.key == key && time.Since(heatCache.at) < time.Minute {
		return heatCache.cells, nil
	}
	now := time.Now().UTC()
	pl := s.newPlacer()
	cells := map[string]*heatCell{}
	err := s.tm.EachHistory(now.Add(-time.Duration(days)*24*time.Hour), now, node, func(n, kind, ip string, h telemetry.HistRow) {
		if kind == telemetry.HistClient || kind == telemetry.HistOut || slices.Contains(without, n) {
			return
		}
		p := pl.place(ip)
		if p == nil {
			return
		}
		k := fmt.Sprintf("%.1f|%.1f", p.Lat, p.Lon)
		c := cells[k]
		if c == nil {
			c = &heatCell{Lat: p.Lat, Lon: p.Lon, Place: placeText(p), Exact: p.Exact, Kinds: map[string]int{}, ips: map[string]int{}, nodes: map[string]bool{}}
			cells[k] = c
		}
		c.ips[ip] += h.N
		c.Events += h.N
		c.Kinds[kind] += h.N
		c.nodes[n] = true
	})
	if err != nil {
		return nil, err
	}
	out := make([]heatCell, 0, len(cells))
	for _, c := range cells {
		best := 0
		for ip, n := range c.ips {
			if n > best || n == best && ip < c.Top {
				c.Top, best = ip, n
			}
		}
		c.IPs, c.Nodes = len(c.ips), len(c.nodes)
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IPs > out[j].IPs })
	if len(out) > maxHeatCells {
		out = out[:maxHeatCells]
	}
	heatCache.key, heatCache.at, heatCache.cells = key, time.Now(), out
	return out, nil
}

// handleMapHeat serves the heat layer on its own: it changes slowly, so the
// page asks for it every couple of minutes, not with every map refresh.
func (s *Server) handleMapHeat(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	without, err := mapWithout(r)
	if err != nil {
		return err
	}
	days := map[string]int{"1": 1, "7": 7, "30": 30}[r.URL.Query().Get("days")]
	if days == 0 {
		return apperr.Bad("days: 1, 7 или 30")
	}
	cells, err := s.mapHeat(node, without, days)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"heat": cells, "days": days})
	return nil
}

// ---- settings -----------------------------------------------------------------

// mapSettingsView is the map settings as the page sees them.
func mapSettingsView(m prefs.MapSettings) map[string]any {
	minutes := m.LiveMinutes
	if minutes < 1 || minutes > 1440 {
		minutes = prefs.DefaultLiveMinutes
	}
	return map[string]any{"liveOnly": !m.AllPeriod, "liveMinutes": minutes, "visual": m.VisualOrDefault()}
}

func (s *Server) handleMapSettings(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, mapSettingsView(prefs.Load(s.db).Map))
	return nil
}

func tracerOK(t string) bool { return t == "" || slices.Contains(prefs.Tracers, t) }

func (s *Server) handleSaveMapSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		LiveOnly    bool             `json:"liveOnly"`
		LiveMinutes int              `json:"liveMinutes"`
		Visual      *prefs.MapVisual `json:"visual"`
	}
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	if in.LiveMinutes < 1 || in.LiveMinutes > 1440 {
		return apperr.Bad("сколько держать точку: от 1 до 1440 минут")
	}
	if v := in.Visual; v != nil {
		switch {
		case v.SpinSpeed < 1 || v.SpinSpeed > 3:
			return apperr.Bad("скорость вращения: 1, 2 или 3")
		case v.HeatDays != 1 && v.HeatDays != 7 && v.HeatDays != 30:
			return apperr.Bad("тепловая карта: за 1, 7 или 30 дней")
		case v.Glow < 30 || v.Glow > 150:
			return apperr.Bad("яркость эффектов: от 30 до 150 процентов")
		case v.MaxBursts < 5 || v.MaxBursts > 100:
			return apperr.Bad("вспышек одновременно: от 5 до 100")
		case !tracerOK(v.Tracer) || !tracerOK(v.ClientTracer) || !tracerOK(v.OutTracer):
			return apperr.Bad("вид огней: %s", strings.Join(prefs.Tracers, ", "))
		case !v.Colors.OK():
			return apperr.Bad("цвет слоя: в виде #1a2b3c")
		}
	}
	p, err := prefs.Update(s.db, func(p *prefs.Prefs) {
		p.Map.AllPeriod, p.Map.LiveMinutes = !in.LiveOnly, in.LiveMinutes
		if in.Visual != nil {
			v := *in.Visual
			p.Map.Visual = &v
		}
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, mapSettingsView(p.Map))
	return nil
}

// ---- ISS ----------------------------------------------------------------------

// The ISS flies where its orbital elements say: the panel fetches them from
// CelesTrak at most every six hours and the page computes the position
// itself, so the animation makes no requests.
const (
	issSource = "https://celestrak.org/NORAD/elements/gp.php?CATNR=25544&FORMAT=TLE"
	issEvery  = 6 * time.Hour
)

var issCache struct {
	sync.Mutex
	name, line1, line2 string
	at, tried          time.Time
}

func (s *Server) handleISS(w http.ResponseWriter, r *http.Request) error {
	issCache.Lock()
	defer issCache.Unlock()
	if issCache.line1 == "" || time.Since(issCache.at) > issEvery && time.Since(issCache.tried) > 10*time.Minute {
		issCache.tried = time.Now()
		name, l1, l2, err := s.fetchTLE(r)
		if err != nil && issCache.line1 == "" {
			return apperr.New(http.StatusBadGateway, "орбита МКС недоступна: %v", err)
		}
		if err == nil {
			issCache.name, issCache.line1, issCache.line2, issCache.at = name, l1, l2, time.Now()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": issCache.name, "line1": issCache.line1, "line2": issCache.line2, "fetchedAt": issCache.at.UTC()})
	return nil
}

func (s *Server) fetchTLE(r *http.Request) (name, line1, line2 string, err error) {
	st, err := s.fetch.Open(r.Context(), issSource, "text/plain")
	if err != nil {
		return "", "", "", err
	}
	defer st.Body.Close()
	sc := bufio.NewScanner(io.LimitReader(st.Body, 4096))
	var lines []string
	for sc.Scan() {
		if l := strings.TrimRight(sc.Text(), " \r"); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 3 || !validTLE(lines[1], '1') || !validTLE(lines[2], '2') {
		return "", "", "", fmt.Errorf("CelesTrak ответил не элементами орбиты")
	}
	return strings.TrimSpace(lines[0]), lines[1], lines[2], nil
}

// validTLE checks a line of orbital elements: its number, length and
// checksum (the digits, a minus counting one, modulo 10).
func validTLE(l string, n byte) bool {
	if len(l) != 69 || l[0] != n || l[1] != ' ' {
		return false
	}
	sum := 0
	for _, c := range l[:68] {
		switch {
		case c >= '0' && c <= '9':
			sum += int(c - '0')
		case c == '-':
			sum++
		}
	}
	return int(l[68]-'0') == sum%10
}
