package certs

import (
	"errors"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

var ErrNotAssigned = apperr.NotFound("этот сертификат не назначен ноде")

// ForNode lists the issued certificates a node should have.
func (s *Service) ForNode(node string) ([]nodeproto.CertSpec, error) {
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	out := []nodeproto.CertSpec{}
	for _, c := range all {
		if c.Issued == nil {
			continue
		}
		for _, d := range c.Deploy {
			if d.Node == node {
				out = append(out, nodeproto.CertSpec{ID: c.ID, Name: c.Name, Target: d.Target, Fingerprint: c.Issued.Fingerprint, NotAfter: c.Issued.NotAfter})
			}
		}
	}
	return out, nil
}

// Bundle hands a node the files of a certificate assigned to it.
func (s *Service) Bundle(node, id string) (*nodeproto.CertBundle, error) {
	c, err := s.get(id)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotAssigned
	}
	if err != nil {
		return nil, err
	}
	assigned := false
	for _, d := range c.Deploy {
		assigned = assigned || d.Node == node
	}
	if !assigned || c.Issued == nil {
		return nil, ErrNotAssigned
	}
	key, err := s.box.Open(c.Issued.Key, "cert/"+c.ID)
	if err != nil {
		return nil, err
	}
	return &nodeproto.CertBundle{ID: c.ID, Fingerprint: c.Issued.Fingerprint, Chain: c.Issued.Chain, Key: string(key)}, nil
}

// Report records what a node did with its certificates. The record changes
// only when the outcome does; a new error is sent to the admins once.
func (s *Service) Report(node, nodeName string, list []nodeproto.CertStatus) {
	for _, st := range list {
		if !store.IsID(st.ID) {
			continue
		}
		var notify string
		_, err := store.Modify(s.db, store.Certs, st.ID, func(c *Cert) error {
			changed := false
			for i := range c.Deploy {
				d := &c.Deploy[i]
				if d.Node != node || d.Target != st.Target {
					continue
				}
				errText := clip(st.Error, 500)
				if d.Fingerprint == st.Fingerprint && d.Error == errText {
					continue
				}
				if errText != "" && errText != d.Error {
					notify = fmt.Sprintf("⚠️ Нода <b>%s</b> не поставила сертификат <b>%s</b>: %s",
						html.EscapeString(nodeName), html.EscapeString(c.Name), html.EscapeString(errText))
				}
				d.Fingerprint, d.Error, d.At = st.Fingerprint, errText, st.At.UTC()
				if d.At.IsZero() || d.At.After(s.now().Add(time.Minute)) {
					d.At = s.now().UTC()
				}
				changed = true
			}
			if !changed {
				return errUnchanged
			}
			return nil
		})
		if err != nil && !errors.Is(err, errUnchanged) && !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("certificate report", "node", node, "err", err)
		}
		if notify != "" {
			s.notify(notify)
		}
	}
}

var errUnchanged = errors.New("unchanged")

var errSame = errors.New("same")

// Assign makes sure a certificate goes to a node at a target, e.g. the
// nginx of a Remnanode the agent installs.
func (s *Service) Assign(id, node, target string) error {
	// A place with fixed files holds one certificate: the others leave it.
	if s.SingleSlot != nil && s.SingleSlot(node, target) {
		all, err := s.load()
		if err != nil {
			return err
		}
		for _, o := range all {
			if o.ID == id || !slices.ContainsFunc(o.Deploy, func(d Deploy) bool { return d.Node == node && d.Target == target }) {
				continue
			}
			if _, err := store.Modify(s.db, store.Certs, o.ID, func(c *Cert) error {
				c.Deploy = slices.DeleteFunc(c.Deploy, func(d Deploy) bool { return d.Node == node && d.Target == target })
				c.UpdatedAt = s.now().UTC()
				return nil
			}); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
	}
	_, err := store.Modify(s.db, store.Certs, id, func(c *Cert) error {
		for _, d := range c.Deploy {
			if d.Node == node && d.Target == target {
				return errSame
			}
		}
		c.Deploy = append(c.Deploy, Deploy{Node: node, Target: target})
		c.UpdatedAt = s.now().UTC()
		return nil
	})
	if errors.Is(err, errSame) {
		return nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// Covers says whether a name matches one of the certificate's names
// ("*.example.com" covers one label).
func Covers(names []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, n := range names {
		n = strings.ToLower(n)
		if n == host {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if i := strings.IndexByte(host, '.'); i > 0 && host[i+1:] == rest {
				return true
			}
		}
	}
	return false
}
