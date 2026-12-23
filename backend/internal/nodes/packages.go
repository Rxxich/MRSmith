package nodes

import (
	"errors"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

func packagesKey(id string) string { return "packages:" + id }

// Packages are the pending package updates of a node.
func (s *Service) Packages(id string) ([]nodeproto.PackageUpdate, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	list := []nodeproto.PackageUpdate{}
	if err := s.db.Get(store.Meta, packagesKey(id), &list); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return list, nil
}

func (s *Service) savePackages(id string, in []nodeproto.PackageUpdate) {
	list := []nodeproto.PackageUpdate{}
	for _, p := range in[:min(len(in), nodeproto.MaxPackages)] {
		if !nodeproto.PackageNameOK(p.Name) {
			continue
		}
		if p.Effect != nodeproto.EffectNode && p.Effect != nodeproto.EffectReboot {
			p.Effect = ""
		}
		p.From, p.To, p.Source = clip(p.From, 100), clip(p.To, 100), clip(p.Source, 60)
		list = append(list, p)
	}
	if err := s.db.Put(store.Meta, packagesKey(id), list); err != nil {
		s.log.Warn("package updates not saved", "node", id, "err", err)
	}
}
