package nodes

import (
	"net/netip"
	"slices"

	"mrsmith/internal/nodeproto"
)

// Near proves to the agent of node id that it talks to this panel.
func (s *Service) Near(id, nonce string) (string, error) {
	if len(nonce) < 32 || len(nonce) > 128 {
		return "", ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, node := range s.byHash {
		if node == id {
			return nodeproto.NearProof(hash, id, nonce), nil
		}
	}
	return "", ErrNotFound
}

// SeenFrom notes the public address the agent of a node came from.
func (s *Service) SeenFrom(id, ip string) {
	a, ok := publicIP(ip)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.live[id]; l != nil {
		l.ip = a.String()
	}
}

// outside is the address of a node whose agent came directly, from inside the
// server: the one known so far, unless the server has another one now.
func outside(known string, addrs []string) string {
	was, ok := publicIP(known)
	own := publicIPs(addrs)
	if ok && (slices.Contains(own, was) || !slices.ContainsFunc(own, func(a netip.Addr) bool { return a.Is4() == was.Is4() })) {
		return known
	}
	for _, a := range own {
		if a.Is4() || !slices.ContainsFunc(own, netip.Addr.Is4) {
			return a.String()
		}
	}
	return known
}
