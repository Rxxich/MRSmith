package server

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodes"
	"mrsmith/internal/reputation"
)

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// handleNodeDomain points a name at the node (an A record through a DNS
// access) or, with an empty name, takes the panel's record away.
func (s *Server) handleNodeDomain(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	if err := s.certsOn(); err != nil {
		return err
	}
	var in struct {
		Domain  string `json:"domain"`
		Account string `json:"account"`
	}
	if err := decodeJSON(w, r, &in, 1<<10); err != nil {
		return err
	}
	id := r.PathValue("id")
	v, err := s.nodes.Get(id)
	if err != nil {
		return err
	}
	oldDomain, oldAccount, oldIP, err := s.nodes.Domain(id)
	if err != nil {
		return err
	}
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Domain)), ".")
	if domain == "" {
		if oldDomain != "" {
			if err := s.certs.DeleteARecord(oldAccount, oldDomain, oldIP); err != nil {
				return err
			}
		}
		out, err := s.nodes.SetDomain(id, "", "", "")
		if err != nil {
			return err
		}
		s.log.Info("node domain removed", "node", id, "domain", oldDomain)
		writeJSON(w, http.StatusOK, out)
		return nil
	}
	if len(domain) > 253 || !hostRe.MatchString(domain) {
		return apperr.Bad("имя вроде node.example.com: латиница, цифры, дефис")
	}
	ip := nodes.PublicIPv4(*v)
	if ip == "" {
		return apperr.Bad("у ноды не видно публичного IPv4: агент его ещё не прислал")
	}
	if err := s.certs.SetARecord(in.Account, domain, ip); err != nil {
		return err
	}
	// The old name goes when the node takes another one.
	if oldDomain != "" && oldDomain != domain {
		if err := s.certs.DeleteARecord(oldAccount, oldDomain, oldIP); err != nil {
			s.log.Warn("old node record not removed", "node", id, "domain", oldDomain, "err", err)
		}
	}
	out, err := s.nodes.SetDomain(id, domain, in.Account, ip)
	if err != nil {
		return err
	}
	s.log.Info("node domain set", "node", id, "domain", domain, "ip", ip)
	writeJSON(w, http.StatusOK, out)
	return nil
}

// repCache keeps block list checks for a while: the lists change slowly and
// some of them limit queries.
type repCache struct {
	mu   sync.Mutex
	last map[string]reputation.Report // node → report
}

const repKeep = 6 * time.Hour

// handleNodeReputation checks the node's address and domain against block
// lists on ?refresh=1, and otherwise returns the last check.
func (s *Server) handleNodeReputation(w http.ResponseWriter, r *http.Request) error {
	if err := s.nodesOn(); err != nil {
		return err
	}
	id := r.PathValue("id")
	v, err := s.nodes.Get(id)
	if err != nil {
		return err
	}
	ip := nodes.PublicIPv4(*v)
	if ip == "" {
		return apperr.Bad("у ноды не видно публичного IPv4")
	}
	s.rep.mu.Lock()
	cached, ok := s.rep.last[id]
	s.rep.mu.Unlock()
	// Without ?refresh only the last check comes back (null when none): the
	// owner starts a check.
	if r.URL.Query().Get("refresh") == "" {
		if ok && cached.IP == ip && cached.Domain == reputation.RegisteredDomain(v.Domain) && time.Since(cached.At) < repKeep {
			writeJSON(w, http.StatusOK, cached)
		} else {
			writeJSON(w, http.StatusOK, nil)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	rep := reputation.Check(ctx, ip, v.Domain, reputation.Resolvers(&http.Client{Timeout: 10 * time.Second}))
	s.rep.mu.Lock()
	if s.rep.last == nil {
		s.rep.last = map[string]reputation.Report{}
	}
	s.rep.last[id] = rep
	s.rep.mu.Unlock()
	writeJSON(w, http.StatusOK, rep)
	return nil
}
