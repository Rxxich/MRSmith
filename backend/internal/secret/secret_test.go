package secret

import "testing"

func TestSealOpen(t *testing.T) {
	dir := t.TempDir()
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := b.Seal([]byte("hello"), "rec-1")
	b2, err := Open(dir) // the same key file
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b2.Open(s, "rec-1"); err != nil || string(got) != "hello" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if _, err := b2.Open(s, "rec-2"); err == nil {
		t.Fatal("a value moved to another record must not open")
	}
	if _, err := b2.Open("garbage", "rec-1"); err == nil {
		t.Fatal("garbage must not open")
	}
}
