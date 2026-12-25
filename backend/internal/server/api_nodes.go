package server

import (
	"net/http"
	"strconv"
	"time"

	"mrsmith/internal/apperr"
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
		"agent": agentStatus{Builds: s.agentFS.available(), Version: s.version},
	})
	return nil
}

// handleNodeCode makes a one-time code and the command to run on the node.
func (s *Server) handleNodeCode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	code, exp, err := s.nodes.CreateCode()
	if err != nil {
		return err
	}
	base := s.agentBase(r)
	cmd := "curl -fsSL " + base + nodeproto.PathInstall + " | sh -s -- " + code
	writeJSON(w, http.StatusOK, map[string]any{
		"code":      code,
		"expiresAt": exp.UTC().Format(time.RFC3339),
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

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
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
	var after time.Time
	if v := r.URL.Query().Get("after"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return apperr.Bad("неверное время")
		}
		after = t
	}
	out, err := s.nodes.Live(r.Context(), r.PathValue("id"), after)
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
