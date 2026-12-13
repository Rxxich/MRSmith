package server

import (
	"context"
	"net/http"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/mirror"
)

type mirrorView struct {
	*mirror.Mirror
	Syncing bool `json:"syncing"`
	// Link is the mirror's own address: the manifest copy, or the file.
	Link string `json:"link,omitempty"`
	// FixedBase: links come from MRSMITH_PUBLIC_URL, not the browser.
	FixedBase bool `json:"fixedBase"`
}

func (s *Server) mirrorView(m *mirror.Mirror) mirrorView {
	v := mirrorView{Mirror: m, Syncing: s.mirrors.Syncing(m.ID), FixedBase: s.cfg.PublicURL != ""}
	base := m.BaseURL
	if s.cfg.PublicURL != "" {
		base = s.cfg.PublicURL
	}
	if base != "" {
		switch {
		case m.Kind == mirror.KindManifest && !m.State.SyncedAt.IsZero():
			v.Link = mirror.Link(base, m.ID+"/manifest.json")
		case m.Kind == mirror.KindFile && len(m.State.Files) == 1 && m.State.Files[0].Mirrored:
			v.Link = mirror.Link(base, m.State.Files[0].Key)
		}
	}
	return v
}

func (s *Server) mirrorsReady() error {
	if s.mirrors == nil {
		return apperr.NotFound("зеркала недоступны")
	}
	return nil
}

func (s *Server) handleMirrors(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	list, err := s.mirrors.List()
	if err != nil {
		return err
	}
	out := make([]mirrorView, 0, len(list))
	for i := range list {
		out = append(out, s.mirrorView(&list[i]))
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	m, err := s.mirrors.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.mirrorView(m))
	return nil
}

func (s *Server) handleCreateMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	var in mirror.Input
	if err := decodeJSON(w, r, &in, 1<<20); err != nil {
		return err
	}
	m, err := s.mirrors.Create(in)
	if err != nil {
		return err
	}
	v := s.mirrorView(m)
	v.Syncing = true
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) handleUpdateMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	var in mirror.Input
	if err := decodeJSON(w, r, &in, 1<<20); err != nil {
		return err
	}
	m, err := s.mirrors.Update(r.PathValue("id"), in)
	if err != nil {
		return err
	}
	v := s.mirrorView(m)
	v.Syncing = true
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) handleDeleteMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	if err := s.mirrors.Delete(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleSyncMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	var in struct {
		BaseURL string `json:"baseUrl"`
	}
	if err := decodeJSON(w, r, &in, 1<<12); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := s.mirrors.Sync(id, in.BaseURL); err != nil {
		return err
	}
	m, err := s.mirrors.Get(id)
	if err != nil {
		return err
	}
	v := s.mirrorView(m)
	v.Syncing = true
	writeJSON(w, http.StatusOK, v)
	return nil
}

// handleInspectMirror tells whether a link is a manifest or a file and
// lists what can be mirrored, before the mirror is created.
func (s *Server) handleInspectMirror(w http.ResponseWriter, r *http.Request) error {
	if err := s.mirrorsReady(); err != nil {
		return err
	}
	var in struct {
		URL        string `json:"url"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := decodeJSON(w, r, &in, 1<<12); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	p, err := s.mirrors.Inspect(ctx, in.URL, in.Prerelease)
	if err != nil {
		if p != nil {
			// The repository has only pre-releases: the form needs to know
			// so it can offer the switch.
			writeJSON(w, http.StatusBadGateway, struct {
				Error   string          `json:"error"`
				Preview *mirror.Preview `json:"preview"`
			}{err.Error(), p})
			return nil
		}
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}
