package notify

import (
	"fmt"
	"strings"
	"time"
)

// Attack is what a notice says about an attack on a node.
type Attack struct {
	Node    string
	Kinds   []string
	Start   time.Time
	End     time.Time // empty: it goes on
	RxPps   float64
	RxBps   float64 // bytes
	Dropped float64
	Full    bool
}

var attackNames = map[string]string{
	"syn": "SYN-флуд", "udp": "UDP-флуд", "junk": "поток мусорных пакетов", "icmp": "ICMP-флуд",
	"conns": "флуд соединениями", "http": "HTTP-флуд", "blocked": "поток с заблокированных адресов",
	"traffic": "необычно много входящего трафика",
}

func amount(v float64) string {
	switch {
	case v >= 1e6:
		return strings.Replace(fmt.Sprintf("%.1f млн", v/1e6), ".", ",", 1)
	case v >= 1e4:
		return fmt.Sprintf("%.0f тыс.", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

// AttackMessage tells that an attack began, or how it ended.
func AttackMessage(a Attack) string {
	kinds := make([]string, len(a.Kinds))
	for i, k := range a.Kinds {
		if kinds[i] = attackNames[k]; kinds[i] == "" {
			kinds[i] = k
		}
	}
	var b strings.Builder
	peak := ""
	if a.End.IsZero() {
		fmt.Fprintf(&b, "<b>%s</b>: похоже на атаку — %s\n", esc(a.Node), esc(joinAnd(kinds)))
	} else {
		fmt.Fprintf(&b, "<b>%s</b>: атака закончилась, длилась %s — %s\n", esc(a.Node), span(max(time.Minute, a.End.Sub(a.Start).Round(time.Minute))), esc(joinAnd(kinds)))
		peak = "в пике "
	}
	fmt.Fprintf(&b, "Входящий: %s%s пакетов/с, %.0f Мбит/с", peak, amount(a.RxPps), a.RxBps*8/1e6)
	if a.Dropped >= 1 {
		fmt.Fprintf(&b, "; защита отбивает %s пакетов/с", amount(a.Dropped))
	}
	b.WriteString(".")
	if a.Full {
		b.WriteString("\nКанал забит целиком: с самого сервера это не остановить, пишите хостеру.")
	}
	return clip(b.String())
}
