package server

import (
	"net/http"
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

func (s *Server) handleNodeMetrics(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	rng := nodes.Range(r.URL.Query().Get("range"))
	if nodes.RangeStep(rng) == 10 {
		rng = nodes.RangeHour
	}
	list, err := s.nodes.History(r.PathValue("id"), rng)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"samples": list, "step": nodes.RangeStep(rng)})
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
