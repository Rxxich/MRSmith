package agent

import (
	"testing"

	"mrsmith/internal/nodeproto"
)

func TestFullBan(t *testing.T) {
	for _, c := range []struct {
		d    nodeproto.Decision
		want bool
	}{
		{nodeproto.Decision{Type: "ban", Scope: "Ip", Origin: "crowdsec", Scenario: csFloodName}, true},
		{nodeproto.Decision{Type: "ban", Scope: "Ip", Origin: "cscli", Scenario: "manual"}, true},
		{nodeproto.Decision{Type: "ban", Scope: "Ip", Origin: "crowdsec", Scenario: "crowdsecurity/ssh-bf"}, false},
		{nodeproto.Decision{Type: "captcha", Scope: "Ip", Origin: "cscli"}, false},
		{nodeproto.Decision{Type: "ban", Scope: "Range", Origin: "cscli"}, false},
	} {
		if got := fullBan(c.d); got != c.want {
			t.Errorf("fullBan(%+v) = %v, want %v", c.d, got, c.want)
		}
	}
}
