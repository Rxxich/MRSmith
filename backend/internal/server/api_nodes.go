package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/certs"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
)

func (s *Server) nodesOn() error {
	if s.nodes == nil {
		return apperr.NotFound("ноды выключены")
	}
	return nil
}

type agentStatus struct {
	// Builds lists the architectures the panel can hand out.
	Builds  []string `json:"builds"`
	Version string   `json:"version"`
}

func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	list, err := s.nodes.List()
	if err != nil {
		return err
	}
	// The list of nodes is open: their figures come every 10 seconds.
	if r.URL.Query().Get("view") == "1" {
		ids := make([]string, len(list))
		for i, n := range list {
			ids[i] = n.ID
		}
		s.nodes.Viewed(ids...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes": list,
		"kept":  s.nodes.Kept(),
		"agent": agentStatus{Builds: s.agentFS.available(), Version: s.version},
	})
	return nil
}

// handleNodeCode makes a one-time code and the command to run on the node.
// By default the panel finds out itself whether it knows the server; the
// body may name the node whose place it takes, or say that it is a new one.
func (s *Server) handleNodeCode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var in struct {
		Node  string `json:"node"`
		Fresh bool   `json:"fresh"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &in, 4<<10); err != nil {
			return err
		}
	}
	code, exp, err := s.nodes.CreateCodeFor(in.Node, in.Fresh)
	if err != nil {
		return err
	}
	base := s.agentBase(r)
	cmd := "curl -fsSL " + base + nodeproto.PathInstall + " | sh -s -- " + code
	writeJSON(w, http.StatusOK, map[string]any{
		"code":      code,
		"expiresAt": exp.UTC().Format(time.RFC3339),
		"now":       time.Now().UTC().Format(time.RFC3339Nano),
		"command":   cmd,
		"panel":     base,
	})
	return nil
}

func (s *Server) handleNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	v, err := s.nodes.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) handleRenameNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	v, err := s.nodes.Rename(r.PathValue("id"), in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// handleArrangeNodes keeps the order in which the admin put the nodes.
func (s *Server) handleArrangeNodes(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(w, r, &in, 256<<10); err != nil {
		return err
	}
	if len(in.IDs) == 0 {
		return apperr.Bad("не указан порядок нод")
	}
	if err := s.nodes.Arrange(in.IDs); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleDeleteNode forgets a node, or with ?keep=1 puts it aside for some
// days with everything known about it.
func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	if r.URL.Query().Get("keep") == "1" {
		if err := s.shelveNode(r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if err := s.nodes.Delete(r.PathValue("id")); err != nil {
		return err
	}
	if s.certs != nil {
		if err := s.certs.ForgetNode(r.PathValue("id")); err != nil {
			return err
		}
	}
	if s.tm != nil {
		if err := s.tm.ForgetNode(r.PathValue("id")); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) shelveNode(id string) error {
	var certs []nodes.Placed
	if s.certs != nil {
		places, err := s.certs.PlacesOn(id)
		if err != nil {
			return err
		}
		for _, p := range places {
			certs = append(certs, nodes.Placed(p))
		}
	}
	if err := s.nodes.Shelve(id, certs); err != nil {
		return err
	}
	if s.certs != nil {
		return s.certs.ForgetNode(id)
	}
	return nil
}

// nodeReturned puts together again what is kept outside of the node service.
func (s *Server) nodeReturned(r nodes.Return) {
	if s.certs != nil {
		var places []certs.Place
		for _, p := range r.Certs {
			places = append(places, certs.Place(p))
		}
		if err := s.certs.NodeReturned(r.Node, places, r.Fresh); err != nil {
			s.log.Warn("сертификаты вернувшейся ноды не назначены", "node", r.Node, "err", err)
		}
	}
	if s.tm != nil && r.Fresh {
		// Its bans went with the old system; the log of them stays.
		err := s.tm.SetDecisions(r.Node, nil)
		if err == nil {
			err = s.tm.SetGuard(r.Node, &nodeproto.GuardReport{Full: true})
		}
		if err != nil {
			s.log.Warn("прежние баны вернувшейся ноды не закрыты", "node", r.Node, "err", err)
		}
	}
}

// keptNodes are the deleted nodes that are still remembered.
func (s *Server) keptNodes() []string {
	if s.nodes == nil {
		return nil
	}
	var out []string
	for _, k := range s.nodes.Kept() {
		out = append(out, k.ID)
	}
	return out
}

func (s *Server) handleRestoreNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	if err := s.nodes.Restore(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleEraseNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	if err := s.eraseNode(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) eraseNode(id string) error {
	if err := s.nodes.Erase(id); err != nil {
		return err
	}
	if s.tm != nil {
		return s.tm.ForgetNode(id)
	}
	return nil
}

// RunKept erases deleted nodes when their time is over, until ctx ends.
func (s *Server) RunKept(ctx context.Context) {
	if s.nodes == nil {
		return
	}
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		for _, id := range s.nodes.Expired() {
			if err := s.eraseNode(id); err != nil {
				s.log.Warn("данные удалённой ноды не стёрты", "node", id, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) handleNodeAttacks(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	list, err := s.nodes.Attacks(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"attacks": list})
	return nil
}

func (s *Server) handleNodeBreaks(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	b, err := s.nodes.Breaks(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, b)
	return nil
}

func (s *Server) handleNodePackages(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	list, err := s.nodes.Packages(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"packages": list})
	return nil
}

// handleFleet returns the figures of all nodes together, or of ?node=, from
// ?from= to ?to= (milliseconds).
func (s *Server) handleFleet(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if err1 != nil || err2 != nil {
		return apperr.Bad("неверный отрезок времени")
	}
	f, err := s.nodes.Fleet(time.UnixMilli(from), time.UnixMilli(to), node)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, f)
	return nil
}

func (s *Server) handleNodeMetrics(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	id, q := r.PathValue("id"), r.URL.Query()
	// A stretch picked on a chart, in milliseconds.
	if q.Has("from") {
		from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
		to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
		if err1 != nil || err2 != nil {
			return apperr.Bad("неверный отрезок времени")
		}
		list, step, err := s.nodes.Window(id, time.UnixMilli(from), time.UnixMilli(to))
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"samples": list, "step": step})
		return nil
	}
	rng := nodes.Range(q.Get("range"))
	if nodes.RangeStep(rng) == 10 {
		rng = nodes.RangeHour
		s.nodes.Viewed(id)
	}
	list, err := s.nodes.History(id, rng)
	if err != nil {
		return err
	}
	out := map[string]any{"samples": list, "step": nodes.RangeStep(rng)}
	// The page has the hour already and wants what was added to it.
	if at, err := time.Parse(time.RFC3339Nano, q.Get("after")); err == nil && rng == nodes.RangeHour {
		if more, ok := nodes.After(list, at); ok {
			out["samples"], out["after"] = more, true
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// handleNodeLive holds until the agent sends the next samples of a second.
func (s *Server) handleNodeLive(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var after, usual time.Time
	for k, to := range map[string]*time.Time{"after": &after, "usual": &usual} {
		if v := r.URL.Query().Get(k); v != "" {
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return apperr.Bad("неверное время")
			}
			*to = t
		}
	}
	// A page opened before 1.2.6 never says which ordinary samples it has: it
	// would get the same ones at once, over and over.
	if usual.IsZero() && !after.IsZero() {
		usual = time.Now().Add(time.Hour)
	}
	out, err := s.nodes.Live(r.Context(), r.PathValue("id"), after, usual)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleNodeContainers(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	a, err := s.nodes.Ask(r.Context(), r.PathValue("id"), nodeproto.Query{Kind: nodeproto.QueryContainers})
	if err != nil {
		return err
	}
	if a.Containers == nil {
		a.Containers = []nodeproto.Container{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": a.Containers})
	return nil
}

// handleContainerLog returns the last lines of a container, or the ones
// after ?since= for a log that is being followed.
func (s *Server) handleContainerLog(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	q := nodeproto.Query{Kind: nodeproto.QueryLog, Container: r.PathValue("name"), Lines: 300}
	if v := r.URL.Query().Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > nodeproto.MaxLogLines {
			return apperr.Bad("строк: от 1 до %d", nodeproto.MaxLogLines)
		}
		q.Lines = n
	}
	if v := r.URL.Query().Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return apperr.Bad("неверное время")
		}
		q.Since = t
	}
	a, err := s.nodes.Ask(r.Context(), r.PathValue("id"), q)
	if err != nil {
		return err
	}
	if a.Log == nil {
		a.Log = []nodeproto.ContLine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": a.Log})
	return nil
}

func (s *Server) handleNodeSettings(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	st, err := s.nodes.Settings()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) handleSetNodeSettings(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	var in nodes.SettingsInput
	if err := decodeJSON(w, r, &in, 32<<10); err != nil {
		return err
	}
	st, err := s.nodes.SetSettings(in)
	if err != nil {
		return err
	}
	s.log.Info("node settings saved", "secretKey", st.SecretKeySet, "panelIps", len(st.PanelIPs), "nodePort", st.NodePort)
	writeJSON(w, http.StatusOK, st)
	return nil
}
