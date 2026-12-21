// Package agent is the MRSmith node agent: it reports the server's state to
// the panel. It always connects out; the node needs no open ports.
package agent

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"mrsmith/internal/nodeproto"
)

// DefaultConfig is where the agent keeps its settings and token.
const DefaultConfig = "/etc/mrsmith-agent/agent.yaml"

type Config struct {
	// Panel is the panel address, e.g. https://rules.example.com.
	Panel  string `yaml:"panel"`
	NodeID string `yaml:"node_id"`
	Token  string `yaml:"token"`
	// Mode is chosen here, on the node; the panel cannot raise it.
	Mode string `yaml:"mode"`
	// CertTargets add places for certificates besides the built-in ones.
	CertTargets []CertTarget `yaml:"cert_targets,omitempty"`
	// XrayLogDir holds access.log and error.log; default /var/log/remnanode.
	XrayLogDir string `yaml:"xray_log_dir,omitempty"`
	// CrowdSec local API and the bouncer key file (made by the agent in
	// manage mode).
	CrowdSecLAPI    string `yaml:"crowdsec_lapi,omitempty"`
	CrowdSecKeyFile string `yaml:"crowdsec_key_file,omitempty"`
	// CrowdSecMachineFile holds the machine login for reading alerts
	// (cscli machines add … -f FILE); made by the agent in manage mode.
	CrowdSecMachineFile string `yaml:"crowdsec_machine_file,omitempty"`
	// GuardTable is the nftables table of the remnanode-tools guard;
	// default "inet remnanode_tools". "off" turns reading it off.
	GuardTable string `yaml:"guard_table,omitempty"`
}

// CheckPanel accepts https, or http to this machine (for a panel on the
// same server or an SSH tunnel).
func CheckPanel(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("адрес панели %q: ожидается вида https://rules.example.com", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		host := u.Hostname()
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", fmt.Errorf("адрес панели %q: нужен https (http только для 127.0.0.1)", raw)
		}
	default:
		return "", fmt.Errorf("адрес панели %q: нужен https", raw)
	}
	return u.String(), nil
}

func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("агент не подключён к панели: нет %s (запустите установку с кодом из панели)", path)
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Panel, err = CheckPanel(c.Panel); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Token == "" {
		return nil, fmt.Errorf("%s: нет токена, подключите агента заново", path)
	}
	if c.Mode != nodeproto.ModeManage {
		c.Mode = nodeproto.ModeObserve
	}
	if err := checkTargets(c.CertTargets); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := checkGuardTable(c.GuardTable); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// Save writes the config readable by root only.
func (c *Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	head := "# MRSmith agent. The token is a password: keep this file readable by root only.\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte(head), raw...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
