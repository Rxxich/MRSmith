package agent

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"strings"
	"syscall"
	"testing"
)

// The messages as the kernel reads them, one transaction around them all.
func TestSetMessages(t *testing.T) {
	var many []netip.AddrPort
	for i := range setChunk + 1 {
		many = append(many, netip.AddrPortFrom(netip.AddrFrom4([4]byte{5, 1, byte(i >> 8), byte(i)}), 6881))
	}
	msg, answers := setMessages([]setOrder{
		{verb: "flush", set: "clean"},
		{"add", "wary", []netip.AddrPort{netip.MustParseAddrPort("5.6.7.8:6881"), netip.MustParseAddrPort("[2a00::7]:9000")}, nil},
		{"delete", "clean", []netip.AddrPort{netip.MustParseAddrPort("5.6.7.8:6881")}, nil},
		{"add", "bad", many, nil},
		{"add", "stale", []netip.AddrPort{netip.MustParseAddrPort("5.6.7.8:6881")}, []uint16{40001}},
	})
	list, err := syscall.ParseNetlinkMessage(msg)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []uint16
	for i, m := range list {
		kinds = append(kinds, m.Header.Type)
		if m.Header.Seq != uint32(i) {
			t.Errorf("message %d has the number %d", i, m.Header.Seq)
		}
		if ack := m.Header.Flags&syscall.NLM_F_ACK != 0; ack != (i > 0 && i < len(list)-1) {
			t.Errorf("message %d asks for an answer: %v", i, ack)
		}
	}
	want := []uint16{nfBatchFrom, nftDelElem, nftDelElem, nftNewElem, nftNewElem, nftDelElem, nftNewElem, nftNewElem, nftNewElem, nfBatchTo}
	if len(kinds) != len(want) || answers != len(want)-2 {
		t.Fatalf("%d answers, messages %x", answers, kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("messages %x, want %x", kinds, want)
		}
	}
	// 5.6.7.8 . 6881: the port is padded to four bytes.
	if got := hex.EncodeToString(list[3].Data); !strings.HasSuffix(got, "050607081ae10000") {
		t.Errorf("a place: %s", got)
	}
	if got := hex.EncodeToString(list[4].Data); !strings.HasSuffix(got, "2a000000000000000000000000000007"+"23280000") {
		t.Errorf("a place over IPv6: %s", got)
	}
	if got := hex.EncodeToString(list[8].Data); !strings.HasSuffix(got, "050607081ae10000"+"9c410000") {
		t.Errorf("a connection: %s", got)
	}
	if n := binary.NativeEndian.Uint32(msg[len(msg)-20:]); n != 20 {
		t.Errorf("the last message has %d bytes", n)
	}
}
