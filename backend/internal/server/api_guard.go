package server

import (
	"net/http"
	"slices"

	"mrsmith/internal/apperr"
	"mrsmith/internal/guard"
	"mrsmith/internal/nodeproto"
)

func (s *Server) guardOn() error {
	if s.guard == nil || s.nodes == nil {
		return apperr.NotFound("защита нод выключена")
	}
	return nil
}

// guardSpec is the profile for protected nodes; the Remnawave panel
// addresses from the node settings always pass, as in remnanode-tools.
// An agent refuses a profile with features it does not know, so an older
// one gets it without them.
func (s *Server) guardSpec(g *nodeproto.GuardStatus) (*nodeproto.GuardSpec, error) {
	var unknown []string
	if g != nil && !g.Flood {
		unknown = []string{nodeproto.FeatFlood}
	}
	sp, err := s.guard.Spec(unknown...)
	if err != nil {
		return nil, err
	}
	if st, err := s.nodes.Settings(); err == nil {
		for _, ip := range st.PanelIPs {
			if !slices.Contains(sp.Whitelist, ip) {
				sp.Whitelist = append(sp.Whitelist, ip)
				sp.Version += "+" + ip
			}
		}
	}
	return sp, nil
}

func (s *Server) agentList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.agentNode(r); err != nil {
		return err
	}
	if s.guard == nil {
		return apperr.NotFound("блок-листов нет")
	}
	var in nodeproto.ListRequest
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	b, err := s.guard.Body(in.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, b)
	return nil
}

type guardNode struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Online  bool                   `json:"online"`
	Mode    string                 `json:"mode"`
	Protect bool                   `json:"protect"`
	Guard   *nodeproto.GuardStatus `json:"guard,omitempty"`
	// Want is the version of the profile this node should have.
	Want string `json:"want,omitempty"`
	// CrowdSec is shown next to it: the other half of the protection.
	CrowdSec *nodeproto.CrowdSecStatus `json:"crowdsec,omitempty"`
}

func (s *Server) handleGuard(w http.ResponseWriter, r *http.Request) error {
	if err := s.guardOn(); err != nil {
		return err
	}
	lists, err := s.guard.Lists()
	if err != nil {
		return err
	}
	views, err := s.nodes.List()
	if err != nil {
		return err
	}
	ns := make([]guardNode, 0, len(views))
	for _, v := range views {
		n := guardNode{ID: v.ID, Name: v.Name, Online: v.Online, Mode: v.Info.Mode, Protect: v.Protect, Guard: v.Info.Guard, CrowdSec: v.Info.CrowdSec}
		if sp, err := s.guardSpec(v.Info.Guard); err == nil {
			n.Want = sp.Version
		}
		ns = append(ns, n)
	}
	sp, _ := s.guardSpec(nil)
	version := ""
	if sp != nil {
		version = sp.Version
	}
	panelIPs := []string{}
	if st, err := s.nodes.Settings(); err == nil {
		panelIPs = st.PanelIPs
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": s.guard.Settings(), "lists": lists, "updating": s.guard.Updating(), "nodes": ns,
		"version": version, "panelIps": panelIPs, "features": nodeproto.GuardFeatures,
	})
	return nil
}

func (s *Server) handleGuardSettings(w http.ResponseWriter, r *http.Request) error {
	if err := s.guardOn(); err != nil {
		return err
	}
	// Lists and nodes left out stay as they are.
	var in struct {
		guard.Settings
		Lists []guard.ListInput `json:"lists"`
		Nodes map[string]bool   `json:"nodes"`
	}
	if err := decodeJSON(w, r, &in, 1<<20); err != nil {
		return err
	}
	for id, on := range in.Nodes {
		v, err := s.nodes.Get(id)
		if err != nil {
			return err
		}
		if on && v.Info.Mode != nodeproto.ModeManage {
			return apperr.Bad("%s: агент в режиме «только наблюдать», защиту ставить нельзя", v.Name)
		}
	}
	st, err := s.guard.Save(in.Settings, in.Lists)
	if err != nil {
		return err
	}
	for id, on := range in.Nodes {
		v, err := s.nodes.SetProtect(id, on)
		if err != nil {
			return err
		}
		s.log.Info("node protection", "node", v.ID, "on", on)
	}
	s.log.Info("protection profile saved", "features", st.Features)
	writeJSON(w, http.StatusOK, st)
	return nil
}

// handleGuardPass lets addresses through the block lists of all nodes.
func (s *Server) handleGuardPass(w http.ResponseWriter, r *http.Request) error {
	if err := s.guardOn(); err != nil {
		return err
	}
	var in struct {
		IPs []string `json:"ips"`
	}
	if err := decodeJSON(w, r, &in, 16<<10); err != nil {
		return err
	}
	if len(in.IPs) == 0 {
		return apperr.Bad("не указан адрес")
	}
	if err := s.guard.Pass(in.IPs); err != nil {
		return err
	}
	s.log.Info("block list exceptions added", "ips", in.IPs)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleGuardUpdate(w http.ResponseWriter, r *http.Request) error {
	if err := s.guardOn(); err != nil {
		return err
	}
	go s.guard.UpdateDue(s.bg, true)
	w.WriteHeader(http.StatusAccepted)
	return nil
}

func (s *Server) handleNodeProtect(w http.ResponseWriter, r *http.Request) error {
	if err := s.guardOn(); err != nil {
		return err
	}
	var in struct {
		On bool `json:"on"`
	}
	if err := decodeJSON(w, r, &in, 1<<10); err != nil {
		return err
	}
	v, err := s.nodes.SetProtect(r.PathValue("id"), in.On)
	if err != nil {
		return err
	}
	s.log.Info("node protection", "node", v.ID, "on", in.On)
	writeJSON(w, http.StatusOK, v)
	return nil
}
