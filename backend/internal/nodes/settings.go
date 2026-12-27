package nodes

import (
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

const (
	settingsKey     = "remnawave"
	defaultNodePort = 2222
)

// Settings hold what every node install needs and what is the same for all
// nodes. The SECRET_KEY itself never leaves the panel through this view.
type Settings struct {
	SecretKeySet  bool      `json:"secretKeySet"`
	SecretKeyHint string    `json:"secretKeyHint,omitempty"`
	PanelIPs      []string  `json:"panelIps"`
	NodePort      int       `json:"nodePort"`
	UpdatedAt     time.Time `json:"updatedAt,omitzero"`
}

type settingsRecord struct {
	SecretKey string    `json:"secretKey,omitempty"` // sealed
	Hint      string    `json:"hint,omitempty"`
	PanelIPs  []string  `json:"panelIps,omitempty"`
	NodePort  int       `json:"nodePort,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	// TorrentPorts are the ports of peers no node cuts off.
	TorrentPorts []int `json:"torrentPorts,omitempty"`
}

// SettingsInput changes the settings. A nil SecretKey keeps the saved one,
// an empty one removes it.
type SettingsInput struct {
	SecretKey *string `json:"secretKey"`
	PanelIPs  string  `json:"panelIps"`
	NodePort  int     `json:"nodePort"`
}

var secretKeyRe = regexp.MustCompile(`^[A-Za-z0-9+/=._-]+$`)

func (s *Service) loadSettings() (settingsRecord, error) {
	var r settingsRecord
	if err := s.db.Get(store.Secrets, settingsKey, &r); err != nil && !errors.Is(err, store.ErrNotFound) {
		return r, err
	}
	if r.NodePort == 0 {
		r.NodePort = defaultNodePort
	}
	return r, nil
}

func (r settingsRecord) view() Settings {
	ips := r.PanelIPs
	if ips == nil {
		ips = []string{}
	}
	return Settings{SecretKeySet: r.SecretKey != "", SecretKeyHint: r.Hint, PanelIPs: ips, NodePort: r.NodePort, UpdatedAt: r.UpdatedAt}
}

func (s *Service) Settings() (Settings, error) {
	r, err := s.loadSettings()
	return r.view(), err
}

// CleanSecretKey accepts the key as copied from Remnawave, also as a whole
// "SECRET_KEY=..." line with quotes.
func CleanSecretKey(v string) (string, error) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "- ")
	v = strings.TrimPrefix(v, "SECRET_KEY=")
	v = strings.Trim(v, `"' `)
	if len(v) < 16 || len(v) > 16<<10 || !secretKeyRe.MatchString(v) {
		return "", apperr.Bad("это не похоже на SECRET_KEY: скопируйте значение из Remnawave (Ноды → Добавить ноду)")
	}
	return v, nil
}

func parseIPs(v string) ([]string, error) {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' }) {
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p.Masked().String())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil || a.Zone() != "" {
			return nil, apperr.Bad("не IP-адрес: %s", f)
		}
		out = append(out, a.Unmap().String())
	}
	if len(out) > 20 {
		return nil, apperr.Bad("не больше 20 адресов панели")
	}
	return out, nil
}

func (s *Service) SetSettings(in SettingsInput) (Settings, error) {
	r, err := s.loadSettings()
	if err != nil {
		return Settings{}, err
	}
	if in.SecretKey != nil {
		if strings.TrimSpace(*in.SecretKey) == "" {
			r.SecretKey, r.Hint = "", ""
		} else {
			key, err := CleanSecretKey(*in.SecretKey)
			if err != nil {
				return Settings{}, err
			}
			r.SecretKey = s.box.Seal([]byte(key), "secrets/"+settingsKey)
			r.Hint = key[:6] + "…" + key[len(key)-4:]
		}
	}
	if r.PanelIPs, err = parseIPs(in.PanelIPs); err != nil {
		return Settings{}, err
	}
	if in.NodePort != 0 {
		if in.NodePort < 1 || in.NodePort > 65535 {
			return Settings{}, apperr.Bad("порт ноды: от 1 до 65535")
		}
		r.NodePort = in.NodePort
	}
	r.UpdatedAt = s.now().UTC()
	if err := s.db.Put(store.Secrets, settingsKey, r); err != nil {
		return Settings{}, err
	}
	return r.view(), nil
}

// TorrentPorts are the ports of peers that blocking leaves alone.
func (s *Service) TorrentPorts() ([]int, error) {
	r, err := s.loadSettings()
	return r.TorrentPorts, err
}

// SetTorrentPorts takes them as typed: "6112, 27032".
func (s *Service) SetTorrentPorts(raw string) ([]int, error) {
	ports := []int{}
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';' }) {
		p, err := strconv.Atoi(f)
		if err != nil || p < 1024 || p > 65535 {
			return nil, apperr.Bad("не порт: %s. Нужны числа от 1024 до 65535 через запятую", f)
		}
		ports = append(ports, p)
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	if len(ports) > nodeproto.MaxTorrentFree {
		return nil, apperr.Bad("не больше %d портов", nodeproto.MaxTorrentFree)
	}
	r, err := s.loadSettings()
	if err != nil {
		return nil, err
	}
	r.TorrentPorts = ports
	if err := s.db.Put(store.Secrets, settingsKey, r); err != nil {
		return nil, err
	}
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	for _, n := range list {
		if n.Torrent == nodeproto.TorrentBlock {
			s.Kick(n.ID)
		}
	}
	return ports, nil
}

// SecretKey returns the saved SECRET_KEY for an install, or "".
func (s *Service) SecretKey() (string, error) {
	r, err := s.loadSettings()
	if err != nil || r.SecretKey == "" {
		return "", err
	}
	plain, err := s.box.Open(r.SecretKey, "secrets/"+settingsKey)
	return string(plain), err
}
