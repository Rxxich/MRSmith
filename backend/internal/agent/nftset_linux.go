package agent

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
	"syscall"

	"mrsmith/internal/nodeproto"
)

// The nft program reads every blocklist of the node before it adds a single
// address: some 60 ms of CPU. The kernel itself needs a few microseconds.

const (
	nftSubsys   = 10 // NFNL_SUBSYS_NFTABLES
	nftNewElem  = nftSubsys<<8 | 12
	nftDelElem  = nftSubsys<<8 | 14
	nfBatchFrom = 0x10
	nfBatchTo   = 0x11
	nlaNested   = 0x8000
	// setChunk: places in one message, its length is 16 bits.
	setChunk = 1000
)

func nlAttr(kind uint16, body []byte) []byte {
	b := binary.NativeEndian.AppendUint16(nil, uint16(4+len(body)))
	b = append(binary.NativeEndian.AppendUint16(b, kind), body...)
	return append(b, make([]byte, -len(b)&3)...)
}

// nlMessage starts with the header of nfnetlink.
func nlMessage(kind, flags uint16, seq uint32, family byte, res uint16, body []byte) []byte {
	b := binary.NativeEndian.AppendUint32(nil, uint32(20+len(body)))
	b = binary.NativeEndian.AppendUint16(b, kind)
	b = binary.NativeEndian.AppendUint16(b, flags|syscall.NLM_F_REQUEST)
	b = binary.NativeEndian.AppendUint32(b, seq)
	b = append(b, 0, 0, 0, 0, family, 0)
	return append(binary.BigEndian.AppendUint16(b, res), body...)
}

// placeKey is an address and a port as a set of both has them.
func placeKey(k netip.AddrPort) []byte {
	b := binary.BigEndian.AppendUint16(k.Addr().AsSlice(), k.Port())
	return append(b, 0, 0)
}

// setMessages writes the orders as one transaction and says how many answers
// it gets.
func setMessages(orders []setOrder) (out []byte, answers int) {
	const inet = 1 // NFPROTO_INET
	table := nlAttr(1, append([]byte(strings.Fields(nodeproto.TorrentTable)[1]), 0))
	out = nlMessage(nfBatchFrom, 0, 0, 0, nftSubsys, nil)
	put := func(verb, set string, list []byte) {
		kind, flags := uint16(nftNewElem), uint16(syscall.NLM_F_ACK|syscall.NLM_F_CREATE)
		if verb != "add" {
			kind, flags = nftDelElem, syscall.NLM_F_ACK
		}
		body := append(append([]byte{}, table...), nlAttr(2, append([]byte(set), 0))...)
		if list != nil { // to delete without a list is to empty the set
			body = append(body, nlAttr(3|nlaNested, list)...)
		}
		answers++
		out = append(out, nlMessage(kind, flags, uint32(answers), inet, 0, body)...)
	}
	for _, o := range orders {
		for _, v := range []string{"4", "6"} {
			if o.verb == "flush" {
				put(o.verb, o.set+v, nil)
				continue
			}
			var list []byte
			n := 0
			for i, k := range o.places {
				if k.Addr().Is4() != (v == "4") {
					continue
				}
				key := placeKey(k)
				if o.ports != nil {
					key = append(binary.BigEndian.AppendUint16(key, o.ports[i]), 0, 0)
				}
				list = append(list, nlAttr(1|nlaNested, nlAttr(1|nlaNested, nlAttr(1, key)))...)
				if n++; n == setChunk {
					put(o.verb, o.set+v, list)
					list, n = nil, 0
				}
			}
			if n > 0 {
				put(o.verb, o.set+v, list)
			}
		}
	}
	return append(out, nlMessage(nfBatchTo, 0, uint32(answers+1), 0, nftSubsys, nil)...), answers
}

// tellSets changes sets of the torrent table, all of it or nothing.
func tellSets(orders []setOrder) error {
	msg, answers := setMessages(orders)
	if answers == 0 {
		return nil
	}
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_NETFILTER)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_SNDBUFFORCE, len(msg)*2+1<<16)
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 5}); err != nil {
		return err
	}
	kernel := &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}
	if err := syscall.Bind(fd, kernel); err != nil {
		return err
	}
	if err := syscall.Sendto(fd, msg, 0, kernel); err != nil {
		return err
	}
	buf := make([]byte, 1<<16)
	for answers > 0 {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return fmt.Errorf("ядро не ответило: %w", err)
		}
		replies, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, r := range replies {
			if r.Header.Type != syscall.NLMSG_ERROR || len(r.Data) < 4 {
				continue
			}
			if code := int32(binary.NativeEndian.Uint32(r.Data)); code != 0 {
				return syscall.Errno(-code)
			}
			answers--
		}
	}
	return nil
}
