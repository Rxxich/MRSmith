package nodeproto

import (
	"fmt"
	"math/bits"
	"time"
)

// ProbeSpec asks for a check of the server.
type ProbeSpec struct {
	// Network measures the channel through Cloudflare (up to ProbeTraffic
	// bytes of traffic); without it only the server itself is looked at.
	Network bool `json:"network,omitempty"`
	// ConntrackPeak is the most connections the panel has seen on the node.
	ConntrackPeak int `json:"conntrackPeak,omitempty"`
	// Sites opens well-known sites and measures downloads (up to
	// SitesTraffic); Region asks which country the address belongs to.
	Sites  bool `json:"sites,omitempty"`
	Region bool `json:"region,omitempty"`
	// Only leaves the server itself out.
	Only bool `json:"only,omitempty"`
}

// ProbeTraffic bounds the traffic of one check, both directions together.
const ProbeTraffic = 300 << 20

// Probe is what a check of the server measured. Zero values mean "not
// measured".
type Probe struct {
	At time.Time `json:"at"`
	// Optimized: the agent's tuning was on at that moment.
	Optimized  bool   `json:"optimized,omitempty"`
	Congestion string `json:"congestion,omitempty"`

	CPU     *ProbeCPU     `json:"cpu,omitempty"`
	Disk    *ProbeDisk    `json:"disk,omitempty"`
	Net     *ProbeNet     `json:"net,omitempty"`
	Clients *ProbeClients `json:"clients,omitempty"`
	Kernel  *ProbeKernel  `json:"kernel,omitempty"`
}

// ProbeCPU: how fast the processor encrypts, in bits a second.
type ProbeCPU struct {
	AESCore float64 `json:"aesCore"`
	AESAll  float64 `json:"aesAll"`
	ChaCha  float64 `json:"chacha"`
	// Steal is the share of time the hypervisor took during the test.
	Steal float64 `json:"steal"`
}

type ProbeDisk struct {
	WriteBps float64 `json:"writeBps"` // bytes a second
	SyncMs   float64 `json:"syncMs"`   // one small write that must reach the disk
}

// ProbeNet is the channel to the nearest Cloudflare site, bits a second.
type ProbeNet struct {
	Down  float64 `json:"down"`
	Up    float64 `json:"up"`
	RTTMs float64 `json:"rttMs"`
	// Capped: the traffic limit ended the test early, the channel may be
	// faster.
	Capped bool   `json:"capped,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ProbeClients sums up the open connections of clients (ss -ti).
type ProbeClients struct {
	Conns   int     `json:"conns"`
	RTTMs   float64 `json:"rttMs"`   // median
	RTT90Ms float64 `json:"rtt90Ms"` // 9 of 10 are nearer
	// Retrans is the share of bytes sent again, percent.
	Retrans float64 `json:"retrans"`
	// SndLimited is the share of busy time a full send buffer held the
	// connections back, percent.
	SndLimited float64 `json:"sndLimited"`
}

// ProbeKernel are counters since the server started.
type ProbeKernel struct {
	Uptime int64 `json:"uptime"` // seconds
	// Retrans is the share of segments sent again, percent.
	Retrans float64 `json:"retrans"`
	// ListenDrops are connections refused because a queue was full.
	ListenDrops int64 `json:"listenDrops"`
	// SoftnetDrops are packets the kernel had no room for; Squeezed counts
	// the times it ran out of its budget for taking them.
	SoftnetDrops int64 `json:"softnetDrops"`
	Squeezed     int64 `json:"squeezed"`
	// ConntrackDrops are connections lost because the table was full.
	ConntrackDrops int64 `json:"conntrackDrops"`
	ConntrackPeak  int   `json:"conntrackPeak"`
	// MemPressure: TCP ran short of memory that many times.
	MemPressure int64 `json:"memPressure"`
}

func mbit(bps float64) string {
	if bps >= 1e9 {
		return fmt.Sprintf("%.1f Гбит/с", bps/1e9)
	}
	return fmt.Sprintf("%.0f Мбит/с", bps/1e6)
}

// Tailor fits the plan to what the check measured.
func (p *OptimizePlan) Tailor(pr *Probe) {
	if pr == nil {
		return
	}
	note := func(changed bool, what, why string, args ...any) {
		p.Notes = append(p.Notes, PlanNote{What: what, Why: fmt.Sprintf(why, args...), Changed: changed})
	}

	// Send and receive buffers. A connection fills a path only when the
	// buffer holds several times what fits into it: on a path with losses
	// twice the product is worth two thirds of the channel, eight times all.
	rate, rtt := 0.0, 80.0
	from := "обычная задержка мобильного клиента"
	if pr.Net != nil {
		rate = max(pr.Net.Up, pr.Net.Down)
	}
	if c := pr.Clients; c != nil && c.Conns >= 5 && c.RTT90Ms > 0 {
		rtt, from = min(max(c.RTT90Ms, 20), 300), "9 из 10 клиентов ближе"
	}
	if rate > 0 {
		// One client takes no more than a gigabit.
		need := int(8 * min(rate, 1e9) / 8 * rtt / 1000)
		size := 1 << bits.Len(uint(max(need, 8<<20)-1))
		limit := 2 * p.SockMax // what the RAM allows
		size = min(size, limit, 128<<20)
		if c := pr.Clients; c != nil && c.SndLimited > 5 {
			size = min(max(size, 2*p.SockMax), 128<<20)
		}
		note(size != p.SockMax, fmt.Sprintf("Буферы TCP до %d МБ", size>>20),
			"канал %s, задержка %.0f мс (%s): столько нужно, чтобы одно соединение заняло весь канал и при потерях", mbit(rate), rtt, from)
		p.SockMax = size
	}

	k := pr.Kernel
	if k == nil {
		return
	}
	if k.MemPressure > 0 {
		// Pages of 4 KB: pressure at 15% of RAM, the ceiling at 25%.
		pages := p.MemMB * 256
		p.TCPMem = fmt.Sprintf("%d %d %d", pages/10, pages*15/100, pages/4)
		note(true, fmt.Sprintf("Память TCP до %d МБ", p.MemMB/4), "ядру %d раз не хватило памяти под соединения", k.MemPressure)
	}
	if k.ConntrackPeak*2 > p.Conntrack || k.ConntrackDrops > 0 {
		room := p.MemMB * 1024 * 1024 / 4 / 320
		if want := min(max(k.ConntrackPeak*4, p.Conntrack*2), room); want > p.Conntrack {
			p.Conntrack = want
			note(true, fmt.Sprintf("conntrack до %d", want), "в пике было %d соединений, потеряно из-за полной таблицы: %d", k.ConntrackPeak, k.ConntrackDrops)
		}
	} else if k.ConntrackPeak > 0 {
		note(false, fmt.Sprintf("conntrack до %d", p.Conntrack), "в пике было %d соединений: запас есть", k.ConntrackPeak)
	}
	days := max(float64(k.Uptime)/86400, 0.1)
	if k.SoftnetDrops > 0 {
		p.Backlog *= 2
		note(true, fmt.Sprintf("Входная очередь %d пакетов", p.Backlog), "ядро потеряло %d пакетов: очередь была полна", k.SoftnetDrops)
	}
	if float64(k.Squeezed)/days > 1000 {
		p.Budget = 1200
		note(true, "За один проход 1200 пакетов вместо 600", "ядро %d раз не успело разобрать входящие пакеты за проход", k.Squeezed)
	}
	if k.ListenDrops > 0 {
		note(false, "Очереди новых подключений 65 535", "потеряно подключений из-за полной очереди: %d", k.ListenDrops)
	}
}
