package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/catalog"
	"mrsmith/internal/ipinfo"
)

func (s *Server) ipinfoReady() error {
	if s.ipinfo == nil {
		return apperr.NotFound("сведения об IP недоступны")
	}
	return nil
}

func (s *Server) handleIPInfo(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.ipinfo.Status())
	return nil
}

func (s *Server) handleIPInfoSettings(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	var in ipinfo.Settings
	if err := decodeJSON(w, r, &in, 1<<10); err != nil {
		return err
	}
	if err := s.ipinfo.SetSettings(in); err != nil {
		return err
	}
	st := s.ipinfo.Status()
	st.Updating = st.Updating || in.Enabled // the download starts right away
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) handleIPInfoUpdate(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	s.builds.Add(1)
	go func() {
		defer s.builds.Done()
		s.ipinfo.Update(s.bg, true)
	}()
	st := s.ipinfo.Status()
	st.Updating = true
	writeJSON(w, http.StatusOK, st)
	return nil
}

// handleIPLookup tells the owner, country and city of up to a page of
// addresses or rules at once.
func (s *Server) handleIPLookup(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	var in struct {
		Items []string `json:"items"`
	}
	if err := decodeJSON(w, r, &in, 256<<10); err != nil {
		return err
	}
	if len(in.Items) > 500 {
		return badRequest("не больше 500 адресов за раз")
	}
	for i, it := range in.Items {
		in.Items[i] = truncate(it, 300)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ready": s.ipinfo.Ready(), "items": s.ipinfo.LookupMany(in.Items)})
	return nil
}

func (s *Server) handleFindAS(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	if !s.ipinfo.Ready() {
		return apperr.New(http.StatusServiceUnavailable, "база владельцев сетей ещё не скачана: включите сведения об IP в настройках")
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	writeJSON(w, http.StatusOK, s.ipinfo.FindAS(truncate(r.URL.Query().Get("q"), 100), limit))
	return nil
}

type ownersCache struct {
	key string
	sum ipinfo.Summary
}

// handleOwners tells whom the networks of a set belong to.
func (s *Server) handleOwners(w http.ResponseWriter, r *http.Request) error {
	if err := s.ipinfoReady(); err != nil {
		return err
	}
	id, err := pathID(r)
	if err != nil {
		return err
	}
	rs, err := s.rs.Get(id)
	if err != nil {
		return err
	}
	st := s.ipinfo.Status()
	key := rs.State.Hash
	for _, b := range st.Bases {
		key += "|" + string(b.Kind) + b.Month
	}
	if c, ok := s.owners.Load(id); ok && c.(ownersCache).key == key {
		writeJSON(w, http.StatusOK, map[string]any{"ready": s.ipinfo.Ready(), "summary": c.(ownersCache).sum})
		return nil
	}
	lines, err := s.rs.AllEntries(id)
	if err != nil {
		return err
	}
	sum := s.ipinfo.Summarize(lines)
	if s.ipinfo.Ready() {
		s.owners.Store(id, ownersCache{key: key, sum: sum})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ready": s.ipinfo.Ready(), "summary": sum})
	return nil
}

// ---- MetaCubeX catalog --------------------------------------------------------

func (s *Server) catalogReady() error {
	if s.catalog == nil {
		return apperr.NotFound("каталог недоступен")
	}
	return nil
}

func (s *Server) handleCatalog(w http.ResponseWriter, r *http.Request) error {
	if err := s.catalogReady(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	l, err := s.catalog.Names(ctx)
	if err != nil {
		return apperr.New(http.StatusBadGateway, "%s", err.Error())
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) handleCatalogPreview(w http.ResponseWriter, r *http.Request) error {
	if err := s.catalogReady(); err != nil {
		return err
	}
	var in struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in, 1<<10); err != nil {
		return err
	}
	if in.Kind != catalog.Sites && in.Kind != catalog.IPs && in.Kind != catalog.ASN {
		return badRequest("неизвестный вид списка")
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	p, err := s.catalog.Preview(ctx, in.Kind, strings.TrimSpace(in.Name))
	if err != nil {
		return apperr.New(http.StatusBadGateway, "%s", err.Error())
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}
