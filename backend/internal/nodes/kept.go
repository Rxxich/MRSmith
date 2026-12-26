package nodes

import (
	"errors"
	"net/netip"
	"slices"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// A deleted node may be remembered for a while: its charts, logs, history
// and settings stay under its ID. It comes back when the admin says so, or
// when the same server joins again, say after its system was installed anew.

// KeepDeleted is how long a deleted node is remembered.
const KeepDeleted = 3 * 24 * time.Hour

// Placed is a certificate the node was to have, and where.
type Placed struct {
	Cert   string `json:"cert"`
	Target string `json:"target"`
}

type kept struct {
	Node
	DeletedAt time.Time `json:"deletedAt"`
	Certs     []Placed  `json:"certs,omitempty"`
}

func (k kept) until() time.Time { return k.DeletedAt.Add(KeepDeleted) }

// KeptView is a deleted node that is still remembered.
type KeptView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	IP        string    `json:"ip,omitempty"`
	DeletedAt time.Time `json:"deletedAt"`
	Until     time.Time `json:"until"`
}

// Return is a node that is back.
type Return struct {
	Node  string
	Certs []Placed // of a deleted one
	// Fresh: a new agent took its place, what the old one said of the
	// present is over.
	Fresh bool
}

func (s *Service) keptAll() []kept {
	list, err := store.List[kept](s.db, store.NodesKept, "")
	if err != nil {
		s.log.Warn("удалённые ноды не прочитаны", "err", err)
	}
	return list
}

// Kept lists the deleted nodes that are remembered, the newest first.
func (s *Service) Kept() []KeptView {
	out := []KeptView{}
	for _, k := range s.keptAll() {
		ip := k.LastIP
		if len(k.Info.Addrs) > 0 {
			ip = k.Info.Addrs[0]
		}
		out = append(out, KeptView{ID: k.ID, Name: k.Name, IP: ip, DeletedAt: k.DeletedAt, Until: k.until()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	return out
}

// Shelve deletes the node but remembers it for KeepDeleted; its agent is
// refused meanwhile. certs are what it is to have again when it returns.
func (s *Service) Shelve(id string, certs []Placed) error {
	n, err := s.get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if l := s.live[id]; l != nil {
		n.LastSeen, n.LastIP = l.lastSeen.UTC(), l.ip
	}
	s.mu.Unlock()
	if err := s.db.Put(store.NodesKept, id, kept{Node: *n, DeletedAt: s.now().UTC(), Certs: certs}); err != nil {
		return err
	}
	if err := s.drop(n); err != nil {
		return err
	}
	s.dropJobs(id, active)
	s.log.Info("node deleted, remembered", "node", id, "name", n.Name)
	return nil
}

// drop takes the node off the list.
func (s *Service) drop(n *Node) error {
	if err := s.db.Delete(store.Nodes, n.ID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byHash, n.TokenHash)
	if l := s.linkOf(n.ID); l != nil {
		l.wake()
	}
	delete(s.live, n.ID)
	delete(s.unban, n.ID)
	return nil
}

// Restore puts a deleted node back as it was: with its agent, if that still
// runs on the server.
func (s *Service) Restore(id string) error {
	var k kept
	if !store.IsID(id) || s.db.Get(store.NodesKept, id, &k) != nil {
		return ErrNotFound
	}
	if s.db.Count(store.Nodes) >= maxNodes {
		return apperr.Bad("слишком много нод")
	}
	if err := s.putBack(k.Node, false); err != nil {
		return err
	}
	s.log.Info("node restored", "node", id, "name", k.Name)
	s.returned(Return{Node: id, Certs: k.Certs})
	return nil
}

func (s *Service) returned(r Return) {
	if s.OnReturn != nil {
		s.OnReturn(r)
	}
}

// putBack makes a remembered node live again. heard: its agent is here.
func (s *Service) putBack(n Node, heard bool) error {
	if err := s.db.Put(store.Nodes, n.ID, n); err != nil {
		return err
	}
	if err := s.db.Delete(store.NodesKept, n.ID); err != nil {
		return err
	}
	l := &live{lastSeen: n.LastSeen, ip: n.LastIP, saved: n.LastSeen, heard: heard, near: n.Info.Local != ""}
	s.resumeAttack(n.ID, l)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hist != nil {
		if err := s.hist.View(func(tx *bolt.Tx) error {
			s.loadHistory(tx, n.ID, l, now)
			return nil
		}); err != nil {
			s.log.Warn("графики вернувшейся ноды не прочитаны", "node", n.ID, "err", err)
		}
		l.trim(now)
		l.rebuild()
	}
	s.byHash[n.TokenHash] = n.ID
	s.live[n.ID] = l
	return nil
}

// Erase forgets a deleted node for good.
func (s *Service) Erase(id string) error {
	var k kept
	if !store.IsID(id) || s.db.Get(store.NodesKept, id, &k) != nil {
		return ErrNotFound
	}
	if err := s.db.Delete(store.NodesKept, id); err != nil {
		return err
	}
	s.forget(id)
	s.log.Info("deleted node erased", "node", id, "name", k.Name)
	return nil
}

// Expired are the deleted nodes whose time is over.
func (s *Service) Expired() []string {
	var out []string
	for _, k := range s.keptAll() {
		if !s.now().Before(k.until()) {
			out = append(out, k.ID)
		}
	}
	return out
}

// ---- the same server again ---------------------------------------------------

// publicIP is an address that tells servers apart.
func publicIP(v string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(v)
	if err != nil {
		return a, false
	}
	a = a.Unmap()
	return a, a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

func publicIPs(list []string) []netip.Addr {
	var out []netip.Addr
	for _, v := range list {
		if a, ok := publicIP(v); ok {
			out = append(out, a)
		}
	}
	return out
}

// sameServer says whether the server that joins is the one n was on: the
// same hardware at the same address. shared: other nodes come from ip too, so
// it tells nothing.
func sameServer(n Node, info nodeproto.Info, ip string, shared bool) bool {
	o := n.Info
	if o.Arch != info.Arch || o.CPUs != info.CPUs || o.CPUs == 0 {
		return false
	}
	// Another system leaves a little more or less of the same memory.
	if a, b := float64(o.MemTotal), float64(info.MemTotal); a <= 0 || b < a*0.85 || b > a*1.15 {
		return false
	}
	// What the server itself says beats what the panel sees: a tunnel or a
	// proxy may bring several servers to it from one address.
	if was, now := publicIPs(o.Addrs), publicIPs(info.Addrs); len(was) > 0 && len(now) > 0 {
		return slices.ContainsFunc(was, func(a netip.Addr) bool { return slices.Contains(now, a) })
	}
	_, ok := publicIP(ip)
	return ok && !shared && n.LastIP == ip
}

// place finds the node whose place a joining server takes: the one the code
// names, or the only one it matches. nil: it is a new server. gone: the node
// was deleted.
func (s *Service) place(c enrollCode, info nodeproto.Info, ip string) (n *Node, gone *kept, err error) {
	if c.Fresh {
		return nil, nil, nil
	}
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return nil, nil, err
	}
	deleted := s.keptAll()
	if c.Node != "" {
		for i := range list {
			if list[i].ID == c.Node {
				if s.view(list[i]).Online {
					return nil, nil, apperr.Conflict("нода «" + list[i].Name + "» на связи, занять её место нельзя: создайте в панели новый код")
				}
				return &list[i], nil, nil
			}
		}
		for i := range deleted {
			if deleted[i].ID == c.Node {
				return &deleted[i].Node, &deleted[i], nil
			}
		}
		return nil, nil, apperr.Conflict("ноды, место которой должен занять этот сервер, в панели больше нет: создайте новый код")
	}
	from := map[string]int{} // nodes that come from ip
	for _, n := range list {
		if s.view(n).IP == ip {
			from[n.ID]++
		}
	}
	found := 0
	for i := range list {
		v := s.view(list[i])
		o := list[i]
		o.LastIP = v.IP
		if others := len(from) - from[o.ID]; !v.Online && !v.Waiting && sameServer(o, info, ip, others > 0) {
			found++
			n, gone = &list[i], nil
		}
	}
	for i := range deleted {
		if sameServer(deleted[i].Node, info, ip, len(from) > 0) {
			found++
			n, gone = &deleted[i].Node, &deleted[i]
		}
	}
	if found != 1 {
		return nil, nil, nil
	}
	return n, gone, nil
}

// rejoin gives the node to the new agent. The one before it is refused.
func (s *Service) rejoin(n *Node, gone *kept, info nodeproto.Info, ip, token string) error {
	now, was := s.now(), n.TokenHash
	take := func(n *Node) error {
		n.TokenHash, n.LastSeen, n.LastIP, n.Info, n.JoinedAt = hashSecret(token), now.UTC(), ip, info, now.UTC()
		return nil
	}
	r := Return{Node: n.ID, Fresh: true}
	if gone != nil {
		r.Certs = gone.Certs
		_ = take(n)
		if err := s.putBack(*n, true); err != nil {
			return err
		}
	} else {
		if _, err := store.Modify(s.db, store.Nodes, n.ID, take); errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		s.mu.Lock()
		delete(s.byHash, was)
		s.byHash[hashSecret(token)] = n.ID
		l := s.live[n.ID]
		if l == nil {
			l = &live{}
			s.live[n.ID] = l
		}
		l.link.wake()
		l.lastSeen, l.saved, l.heard, l.ip, l.csDown = now, now, true, ip, time.Time{}
		delete(s.unban, n.ID)
		s.mu.Unlock()
	}
	s.dropJobs(n.ID, active)
	_ = s.db.Delete(store.Meta, packagesKey(n.ID))
	s.log.Info("node joined again", "node", n.ID, "name", n.Name, "ip", ip, "deleted", gone != nil)
	s.returned(r)
	return nil
}
