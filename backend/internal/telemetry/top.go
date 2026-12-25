package telemetry

import (
	"slices"
)

// top keeps the first n of all it is given: a page shows some tens of
// hundreds of thousands of rows.
type top[T any] struct {
	n    int
	cmp  func(a, b T) int
	list []T
	cut  bool // list[n-1] is the last that fits
}

func newTop[T any](n int, cmp func(a, b T) int) *top[T] {
	return &top[T]{n: min(max(n, 1), 1<<30), cmp: cmp}
}

func (t *top[T]) add(v T) {
	if t.cut && t.cmp(v, t.list[t.n-1]) >= 0 {
		return
	}
	if t.list = append(t.list, v); len(t.list) >= 2*t.n {
		t.sorted()
		t.cut = true
	}
}

// sorted returns them in order.
func (t *top[T]) sorted() []T {
	slices.SortFunc(t.list, t.cmp)
	clear(t.list[min(t.n, len(t.list)):])
	t.list = t.list[:min(t.n, len(t.list))]
	return t.list
}
