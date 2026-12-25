package notify

import (
	"fmt"
	"strings"
	"time"
)

// State is one thing that went wrong, or is right again.
type State struct {
	Kind  string // as in «Внимание»: offline, disk, remnanode...
	Name  string // of the node or the mirror
	Fixed bool
	For   time.Duration // how long it has lasted
	N     int           // percent, packages, connections
	Bad   bool          // about to break, not just worth a look
	Text  string        // what the program said
	List  []string
	Bans  []Ban
}

// Ban is a client whose address a node keeps out. Where tells the block
// lists and the nodes.
type Ban struct{ User, IP, Where string }

const maxNames = 15

// StateMessage tells about everything noticed at once in one message: a
// lost network takes many nodes with it.
func StateMessage(list []State) string {
	type key struct {
		kind  string
		fixed bool
	}
	var order []key
	groups := map[key][]State{}
	for _, s := range list {
		k := key{s.Kind, s.Fixed}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], s)
	}
	var parts []string
	for _, k := range order {
		g := groups[k]
		if len(g) > 1 {
			if title := together(k.kind, k.fixed, len(g)); title != "" {
				names := make([]string, 0, maxNames)
				for _, s := range g[:min(len(g), maxNames)] {
					names = append(names, esc(s.Name))
				}
				line := title + ": " + strings.Join(names, ", ")
				if rest := len(g) - maxNames; rest > 0 {
					line += fmt.Sprintf(" и ещё %d", rest)
				}
				parts = append(parts, line+".")
				continue
			}
		}
		for _, s := range g {
			parts = append(parts, one(s))
		}
	}
	return clip(strings.Join(parts, "\n\n"))
}

// together is the headline for several nodes with the same news, or empty
// when each has something of its own to say.
func together(kind string, fixed bool, n int) string {
	switch {
	case kind == "offline" && fixed:
		return "<b>Снова на связи</b>"
	case kind == "offline":
		return fmt.Sprintf("<b>Не %s %d %s</b>", plural(n, "отвечает", "отвечают", "отвечают"), n, plural(n, "нода", "ноды", "нод"))
	case kind == "remnanode" && fixed:
		return "<b>Remnanode снова работает</b>"
	case kind == "packages":
		return "<b>Вышли обновления безопасности</b>"
	}
	return ""
}

func one(s State) string {
	name := "<b>" + esc(s.Name) + "</b>"
	why := ""
	if s.Text != "" {
		why = "\n" + esc(clipRunes(s.Text, 400))
	}
	switch s.Kind {
	case "offline":
		if s.Fixed {
			return fmt.Sprintf("%s снова на связи, не было %s.", name, span(s.For))
		}
		return fmt.Sprintf("%s не отвечает уже %s.", name, span(s.For))
	case "remnanode":
		if s.Fixed {
			return fmt.Sprintf("%s: Remnanode снова работает, стоял %s.", name, span(s.For))
		}
		return fmt.Sprintf("%s: Remnanode не работает.%s", name, why)
	case "disk":
		if s.Bad {
			return fmt.Sprintf("%s: диск занят на %d%%, место вот-вот закончится.", name, s.N)
		}
		return fmt.Sprintf("%s: диск занят на %d%%.", name, s.N)
	case "memory":
		return fmt.Sprintf("%s: память занята на %d%%.", name, s.N)
	case "guard":
		if s.Fixed {
			return name + ": с защитой снова всё в порядке."
		}
		if s.N > 0 {
			return fmt.Sprintf("%s: защита действует не полностью.%s", name, why)
		}
		return fmt.Sprintf("%s: защита не применилась.%s", name, why)
	case "crowdsec":
		if s.Fixed {
			return name + ": CrowdSec снова отвечает."
		}
		return fmt.Sprintf("%s: CrowdSec не отвечает.%s", name, why)
	case "clientban":
		var b strings.Builder
		if len(s.Bans) == 1 {
			fmt.Fprintf(&b, "%s: забанен адрес клиента", name)
		} else {
			fmt.Fprintf(&b, "%s: забанены адреса клиентов, %d", name, len(s.Bans))
		}
		return b.String() + clients(s.Bans)
	case "clientlist":
		title := "<b>Адрес клиента в блок-листе</b>, ноды его не пускают"
		if len(s.Bans) > 1 {
			title = fmt.Sprintf("<b>Адреса клиентов в блок-листах</b>, %d. Ноды их не пускают", len(s.Bans))
		}
		return title + clients(s.Bans)
	case "packages":
		return fmt.Sprintf("%s: вышли обновления безопасности, %d %s.", name, s.N, plural(s.N, "пакет", "пакета", "пакетов"))
	case "russian":
		msg := fmt.Sprintf("<b>Клиенты ходили на российские адреса</b>, %s %s за сутки.", num(s.N), plural(s.N, "соединение", "соединения", "соединений"))
		if len(s.List) > 0 {
			msg += "\n" + esc(strings.Join(s.List, ", "))
		}
		return msg
	case "mirror":
		if s.Fixed {
			return fmt.Sprintf("Зеркало %s снова обновляется.", name)
		}
		return fmt.Sprintf("Зеркало %s не обновляется, по ссылкам отдаётся прежнее.%s", name, why)
	case "paneldisk":
		if s.Fixed {
			return "<b>На диске панели</b> снова есть место."
		}
		return fmt.Sprintf("<b>На диске панели мало места</b>, свободно %s МБ. Логи Xray, баны и срабатывания с нод не записываются.", num(s.N))
	case "backupsend":
		return "<b>Бэкап</b> есть на сервере, но не уходит в Telegram. Панель продолжает пробовать." + why
	case "backup":
		if s.Fixed {
			return "<b>Бэкапы</b> снова создаются."
		}
		return "<b>Бэкапы</b>" + why
	}
	return name + ": " + esc(s.Kind) + why
}

func clients(list []Ban) string {
	var b strings.Builder
	for i, x := range list {
		if i == sampleLines {
			fmt.Fprintf(&b, "\nи ещё %d", len(list)-i)
			break
		}
		who := "Клиент без ID"
		if x.User != "" {
			who = "Клиент <code>" + esc(x.User) + "</code>"
		}
		fmt.Fprintf(&b, "\n%s, <code>%s</code>", who, esc(x.IP))
		if x.Where != "" {
			b.WriteString(": " + esc(x.Where))
		}
	}
	return b.String()
}

// Login is a sign-in to the panel from an address not seen before.
type Login struct {
	User    string
	IP      string
	Place   string // country, city, owner
	Browser string
}

// LoginMessage tells about a sign-in from a new address.
func LoginMessage(l Login) string {
	msg := fmt.Sprintf("<b>Вход в панель с нового адреса</b>\n<code>%s</code>", esc(l.IP))
	if l.Place != "" {
		msg += "\n" + esc(l.Place)
	}
	msg += "\n" + esc(l.Browser) + ", логин <code>" + esc(l.User) + "</code>"
	return clip(msg + "\n\nЕсли это не вы, смените пароль: «Настройки», вкладка «Вход». Все остальные сеансы при этом завершатся.")
}
