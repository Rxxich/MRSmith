package nodes

import (
	"strings"
	"testing"

	"mrsmith/internal/nodeproto"
)

func TestArrange(t *testing.T) {
	s, _ := newService(t)
	id := map[string]string{}
	add := func(name, ip string) {
		t.Helper()
		info := server(name, ip)
		info.CPUs = len(id) + 1
		id[name] = join(t, s, "", true, info, ip).NodeID
	}
	want := func(names string) {
		t.Helper()
		list, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, n := range list {
			got = append(got, n.Name)
		}
		if strings.Join(got, " ") != names {
			t.Fatalf("got %v, want %s", got, names)
		}
	}
	put := func(names ...string) {
		t.Helper()
		var ids []string
		for _, n := range names {
			if ids = append(ids, id[n]); id[n] == "" {
				ids[len(ids)-1] = n
			}
		}
		if err := s.Arrange(ids); err != nil {
			t.Fatal(err)
		}
	}
	add("b", "203.0.113.2")
	add("a", "203.0.113.1")
	add("c", "203.0.113.3")
	want("a b c") // nobody has moved anything yet

	put("c", "a", "b")
	want("c a b")
	add("A0", "203.0.113.4") // a new one never pushes into the order
	want("c a b A0")
	put("b", "c", "b", "someone-else") // twice, one that is gone, two left out
	want("b c a A0")

	// The place stays with the node through a report, another name and a deletion.
	if _, err := s.Sync(id["c"], nodeproto.SyncRequest{Info: server("c", "203.0.113.3")}, "203.0.113.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rename(id["c"], "z"); err != nil {
		t.Fatal(err)
	}
	want("b z a A0")
	if err := s.Shelve(id["c"], nil); err != nil {
		t.Fatal(err)
	}
	want("b a A0")
	if err := s.Restore(id["c"]); err != nil {
		t.Fatal(err)
	}
	want("b z a A0")
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	want("b z a A0")
}
