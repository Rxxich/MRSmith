package notify

import (
	"strings"
	"testing"
	"time"
)

func TestAttackMessage(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)
	a := Attack{Node: "<de-1>", Kinds: []string{"syn", "udp"}, Start: at, RxPps: 90400, RxBps: 15e6, Dropped: 1.24e6, Full: true}
	for _, want := range []string{"&lt;de-1&gt;", "похоже на атаку", "SYN-флуд и UDP-флуд", "90 тыс. пакетов/с, 120 Мбит/с", "отбивает 1,2 млн", "пишите хостеру"} {
		if m := AttackMessage(a); !strings.Contains(m, want) {
			t.Errorf("no %q in %q", want, m)
		}
	}
	a.End, a.Full = at.Add(12*time.Minute), false
	if m := AttackMessage(a); !strings.Contains(m, "длилась 12 минут") || !strings.Contains(m, "в пике") || strings.Contains(m, "хостеру") {
		t.Errorf("end: %q", m)
	}
}
