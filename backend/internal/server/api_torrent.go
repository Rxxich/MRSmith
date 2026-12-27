package server

import (
	"cmp"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
	"mrsmith/internal/telemetry"
	"mrsmith/internal/version"
)

// handleNodeTorrents says what a node does about torrents.
func (s *Server) handleNodeTorrents(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(w, r, &in, 1<<10); err != nil {
		return err
	}
	v, err := s.nodes.SetTorrent(r.PathValue("id"), in.Mode)
	if err != nil {
		return err
	}
	s.log.Info("torrents", "node", v.ID, "mode", in.Mode)
	writeJSON(w, http.StatusOK, v)
	return nil
}

// handleTorrentPorts saves the ports of peers that blocking leaves alone.
func (s *Server) handleTorrentPorts(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Ports string `json:"ports"`
	}
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	ports, err := s.nodes.SetTorrentPorts(in.Ports)
	if err != nil {
		return err
	}
	s.log.Info("torrents: ports left alone", "ports", ports)
	writeJSON(w, http.StatusOK, map[string][]int{"ports": ports})
	return nil
}

// torrentAnswer is the report with what Xray itself stopped beside it.
type torrentAnswer struct {
	*telemetry.TorrentReport
	// XrayBlocked counts the connections to bare addresses that went to an
	// outbound letting nothing through: the torrents Xray knows are there.
	XrayBlocked int `json:"xrayBlocked"`
	KeepDays    int `json:"keepDays"`
	// Ports are those of peers that blocking leaves alone.
	Ports []int `json:"ports"`
}

func (s *Server) torrentReport(r *http.Request) (*torrentAnswer, error) {
	q, err := s.xrayQuery(r)
	if err != nil {
		return nil, err
	}
	rep, err := s.tm.Torrents(q.From, q.To, q.Node)
	if err != nil {
		return nil, err
	}
	if info := s.addrInfo(); info != nil {
		for i := range rep.Others {
			rep.Others[i].AddrInfo = info(rep.Others[i].Host)
		}
	}
	out := &torrentAnswer{TorrentReport: rep, KeepDays: s.tm.KeepDays(), Ports: []int{}}
	if ports, err := s.nodes.TorrentPorts(); err != nil {
		return nil, err
	} else if ports != nil {
		out.Ports = ports
	}
	blocked, err := s.tm.QueryDests(telemetry.DestQuery{
		XrayQuery: telemetry.XrayQuery{Node: q.Node, From: q.From, To: q.To, OnlyBlocked: true, Version: q.Version}, Kind: "ip", Limit: 1})
	if err != nil {
		return nil, err
	}
	out.XrayBlocked = blocked.Conns
	return out, nil
}

func (s *Server) handleTorrents(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.torrentReport(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

// handleTorrentReport is the same as a text to hand to somebody: clients,
// their addresses and the names of nodes are left out.
func (s *Server) handleTorrentReport(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.torrentReport(r)
	if err != nil {
		return err
	}
	list, err := s.nodes.List()
	if err != nil {
		return err
	}
	name := "torrents-" + rep.To.Format("2006-01-02") + ".txt"
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Cache-Control", "no-store")
	_, err = w.Write([]byte(torrentText(rep, list)))
	return err
}

// sizeText counts by 1024, as the page and torrent programs do.
func sizeText(n uint64) string {
	switch v := float64(n); {
	case n == 0:
		return "0"
	case v >= 1<<40:
		return fmt.Sprintf("%.2f ТБ", v/(1<<40))
	case v >= 1<<30:
		return fmt.Sprintf("%.2f ГБ", v/(1<<30))
	case v >= 1<<20:
		return fmt.Sprintf("%.1f МБ", v/(1<<20))
	default:
		return fmt.Sprintf("%.1f КБ", v/(1<<10))
	}
}

func share(part, all uint64) string {
	if all == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", min(100, float64(part)*100/float64(all)))
}

func torrentText(rep *torrentAnswer, list []nodes.View) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	const at = "2006-01-02 15:04"
	found := rep.UDP + rep.TCP
	w("Торренты на нодах, MRSmith %s", version.Version)
	w("Период: %s — %s UTC", rep.From.Format(at), rep.To.Format(at))
	w("Клиенты и ноды обезличены: имён, ID и IP клиентов здесь нет.")
	w("")
	w("ИТОГО")
	w("Трафик ноды в интернет: %s", sizeText(rep.All))
	w("Торренты: %s (%s), UDP %s, TCP %s", sizeText(found), share(found, rep.All), sizeText(rep.UDP), sizeText(rep.TCP))
	w("Клиент не найден: %s (%s торрентов)", sizeText(rep.Unknown), share(rep.Unknown, found))
	w("Узнаны по поведению, содержимое зашифровано: %s (%s торрентов)", sizeText(rep.Guess), share(rep.Guess, found))
	w("Похоже на обновления игр: %s (%s торрентов)", sizeText(rep.Game), share(rep.Game, found))
	w("Клиентов с торрентами: %d", rep.ClientsTotal)
	maybe := 0
	for _, c := range rep.Clients {
		maybe += c.Maybe
	}
	w("")
	w("ОСТАЛЬНОЙ ТРАФИК (размеры везде по 1024)")
	w("Под вопросом: %s: клиенты с торрентами, TCP на IP без имени, торрент не доказан (адресов в сумме по пятиминуткам: %d)", sizeText(rep.Maybe), maybe)
	w("Сайты, порты 80 и 443: %s", sizeText(rep.Web))
	w("Другой TCP на порты от 1024: %s", sizeText(rep.Rest))
	w("Прочее, UDP и служебное: %s", sizeText(rep.Other))
	if rep.Blind > 0 {
		w("Не разобрано, агент был старше 1.2.3: %s", sizeText(rep.Blind))
	}
	w("")
	w("БЛОКИРОВКА")
	if rep.Blocked {
		free := make([]string, len(rep.Ports))
		for i, p := range rep.Ports {
			free[i] = fmt.Sprint(p)
		}
		w("Оборвано участников раздач: %d. Исключения по портам: %s", rep.Cut, cmp.Or(strings.Join(free, ", "), "нет"))
		w("Адресов, где оборвало и клиента без торрента: %d", rep.OtherCut)
	} else {
		w("Не включалась, только наблюдение")
	}
	w("Ходили к участникам раздач без признаков торрента: %d соединений, клиентов %d", rep.OtherConns, rep.OtherUsers)
	w("Xray сам заблокировал соединений на IP без имени: %d", rep.XrayBlocked)

	w("")
	w("НОДЫ")
	views := map[string]nodes.View{}
	for _, v := range list {
		views[v.ID] = v
	}
	number := map[string]int{}
	for i, n := range rep.Nodes {
		number[n.Node] = i + 1
		v := views[n.Node]
		note := ""
		if t := v.Info.Torrent; t != nil && t.NoTCP {
			note += ", старое ядро: начало торрента в TCP не видно"
		}
		if v.Torrent == nodeproto.TorrentBlock {
			note += ", сейчас блокирует"
		}
		if v.Info.Xray == nil || v.Info.Xray.AccessLog == "" {
			note += ", нет журнала Xray"
		}
		w("нода %d: наблюдали %s, трафик %s, торренты %s (%s), клиентов %d; агент %s, ядро %s%s", i+1, (time.Duration(n.Secs) * time.Second).String(),
			sizeText(n.All), sizeText(n.UDP+n.TCP), share(n.UDP+n.TCP, n.All), n.Clients, cmp.Or(v.Info.Agent, "?"), cmp.Or(v.Info.Kernel, "?"), note)
	}

	w("")
	w("КЛИЕНТЫ (UDP / TCP / из TCP по поведению / соединений TCP / под вопросом адресов по пятиминуткам / под вопросом объём / минут с торрентом / IP-адресов / ноды / собеседников за 5 минут, до / похоже на обновление игры / порты собеседников / оборвано участников / первый — последний раз)")
	for i, c := range rep.Clients {
		where := make([]string, len(c.Nodes))
		for j, n := range c.Nodes {
			where[j] = fmt.Sprint(number[n])
		}
		slices.Sort(where)
		game := "нет"
		if c.Game > 0 {
			game = fmt.Sprintf("%s, порт %d", share(c.Game, c.UDP+c.TCP), c.GamePort)
		}
		ports := make([]string, len(c.Swarm))
		for j, p := range c.Swarm {
			ports[j] = fmt.Sprintf("%d %s", p.Port, share(uint64(p.N), uint64(c.Met)))
		}
		w("клиент %d: %s / %s / %s / %d / %d / %s / %d / %d / %s / %d / %s / %s / %d / %s — %s", i+1, sizeText(c.UDP), sizeText(c.TCP), sizeText(c.Guess), c.Conns, c.Maybe, sizeText(c.MaybeTCP), c.Times*5, len(c.IPs),
			strings.Join(where, ","), c.Peers, game, cmp.Or(strings.Join(ports, ", "), "—"), c.Cut, c.First.Format(at), c.Last.Format(at))
	}
	if more := rep.ClientsTotal - len(rep.Clients); more > 0 {
		w("и ещё %d", more)
	}

	// Whose addresses these are says what blocking would have broken.
	type owner struct {
		conns, places int
		users         map[string]bool
		ports         []string
	}
	owners := map[string]*owner{}
	for _, o := range rep.Others {
		k := "владелец неизвестен"
		if o.Org != "" {
			k = fmt.Sprintf("AS%d %s, %s", o.ASN, o.Org, cmp.Or(o.Country, "?"))
		}
		x := owners[k]
		if x == nil {
			x = &owner{users: map[string]bool{}}
			owners[k] = x
		}
		x.conns += o.Conns
		x.places++
		for _, u := range o.Users {
			x.users[u] = true
		}
		if p := fmt.Sprint(o.Port); len(x.ports) < 8 && !slices.Contains(x.ports, p) {
			x.ports = append(x.ports, p)
		}
	}
	names := make([]string, 0, len(owners))
	for k := range owners {
		names = append(names, k)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(owners[b].conns, owners[a].conns), strings.Compare(a, b))
	})
	w("")
	w("КЛИЕНТЫ БЕЗ ТОРРЕНТА НА АДРЕСАХ УЧАСТНИКОВ: чьи это адреса (соединений / клиентов / адресов / порты)")
	for _, k := range names {
		x := owners[k]
		w("%s: %d / %d / %d / %s", k, x.conns, len(x.users), x.places, strings.Join(x.ports, ", "))
	}
	if len(names) == 0 {
		w("никого")
	}

	w("")
	w("ПО ВРЕМЕНИ (UTC, шаг %s): UDP / TCP", (time.Duration(rep.Step) * time.Second).String())
	for _, p := range rep.Timeline {
		if p.UDP+p.TCP > 0 {
			w("%s: %s / %s", p.At.Format(at), sizeText(p.UDP), sizeText(p.TCP))
		}
	}
	return b.String()
}
