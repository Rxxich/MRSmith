package agent

import (
	"bufio"
	"bytes"
	"net/netip"
	"os"
)

// Socket states in /proc/net/tcp.
const (
	tcpOpen    = 0x01
	tcpSynSent = 0x02
	tcpSynRecv = 0x03
	tcpClose   = 0x07
	tcpListen  = 0x0A
)

// eachSocket calls fn for every TCP socket of the server. The table of a busy
// node is many megabytes long, so it is read piece by piece and nothing of it
// is kept.
func eachSocket(fn func(local, peer netip.AddrPort, state byte)) {
	r := bufio.NewReaderSize(nil, 64<<10)
	for _, p := range []string{"proc/net/tcp", "proc/net/tcp6"} {
		f, err := os.Open(procRoot + p)
		if err != nil {
			continue
		}
		r.Reset(f)
		for {
			line, err := r.ReadSlice('\n')
			if local, peer, state, ok := parseSocket(line); ok {
				fn(local, peer, state)
			}
			if err != nil && err != bufio.ErrBufferFull {
				break
			}
		}
		f.Close()
	}
}

// parseSocket reads "0: 0100000A:9C40 08080808:01BB 01 …"; the heading of the
// table is not a socket.
func parseSocket(line []byte) (local, peer netip.AddrPort, state byte, ok bool) {
	line = bytes.TrimRight(line, "\n")
	next := func() []byte {
		line = bytes.TrimLeft(line, " ")
		i := bytes.IndexByte(line, ' ')
		if i < 0 {
			i = len(line)
		}
		f := line[:i]
		line = line[i:]
		return f
	}
	next() // the row number
	local, ok1 := hexAddrPort(next())
	peer, ok2 := hexAddrPort(next())
	st, ok3 := hexNumber(next())
	return local, peer, byte(st), ok1 && ok2 && ok3
}

func hexNumber(b []byte) (n uint32, ok bool) {
	if len(b) == 0 || len(b) > 8 {
		return 0, false
	}
	for _, c := range b {
		switch {
		case c >= '0' && c <= '9':
			c -= '0'
		case c >= 'A' && c <= 'F':
			c -= 'A' - 10
		case c >= 'a' && c <= 'f':
			c -= 'a' - 10
		default:
			return 0, false
		}
		n = n<<4 | uint32(c)
	}
	return n, true
}

// hexAddrPort reads "0100007F:0016" of /proc/net/tcp: the address in 32-bit
// words, each with its bytes reversed (all servers here are little-endian).
func hexAddrPort(b []byte) (netip.AddrPort, bool) {
	h, p, ok := bytes.Cut(b, []byte(":"))
	port, ok2 := hexNumber(p)
	if !ok || !ok2 || port > 0xFFFF || len(h) != 8 && len(h) != 32 {
		return netip.AddrPort{}, false
	}
	var raw [16]byte
	for i := 0; i < len(h)/8; i++ {
		w, ok := hexNumber(h[i*8 : i*8+8])
		if !ok {
			return netip.AddrPort{}, false
		}
		raw[i*4], raw[i*4+1], raw[i*4+2], raw[i*4+3] = byte(w), byte(w>>8), byte(w>>16), byte(w>>24)
	}
	a := netip.AddrFrom16(raw).Unmap()
	if len(h) == 8 {
		a = netip.AddrFrom4([4]byte(raw[:4]))
	}
	return netip.AddrPortFrom(a, uint16(port)), true
}

// listeningPorts are the TCP ports in LISTEN; loopback says whether those
// open only to the server itself count.
func listeningPorts(loopback bool) map[int]bool {
	set := map[int]bool{}
	eachSocket(func(local, _ netip.AddrPort, state byte) {
		if state == tcpListen && local.Port() > 0 && (loopback || !local.Addr().IsLoopback()) {
			set[int(local.Port())] = true
		}
	})
	return set
}
