package order_test

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/order"
)

// TestMoves moves items about lists with and without room, and checks that no two ever share a number and that the rest keep their order.
func TestMoves(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		var list, others []order.Item
		at := int64(0)
		for i := range 2 + r.IntN(6) {
			at += 1 + int64(r.IntN(3))
			one := order.Item{ID: strconv.Itoa(i), At: at}
			if r.IntN(4) == 0 {
				others = append(others, one)
			} else {
				list = append(list, one)
			}
		}
		if len(list) < 2 {
			continue
		}
		moved := list[r.IntN(len(list))]
		want := slices.DeleteFunc(slices.Clone(list), func(o order.Item) bool { return o.ID == moved.ID })
		place, before := r.IntN(len(want)+1), ""
		if place < len(want) {
			before = want[place].ID
		}
		want = slices.Insert(want, place, moved)
		steps, err := order.Moves(list, others, moved.ID, before, 10)
		if err != nil {
			t.Fatal(err)
		}
		now := slices.Clone(list)
		for _, s := range steps {
			if s.At < 1 {
				t.Fatalf("%v, %v: %d is given in %v", list, others, s.At, steps)
			}
			if slices.ContainsFunc(slices.Concat(now, others), func(o order.Item) bool { return o.At == s.At }) {
				t.Fatalf("%v, %v: %d is taken in %v", list, others, s.At, steps)
			}
			now[slices.IndexFunc(now, func(o order.Item) bool { return o.ID == s.ID })].At = s.At
		}
		slices.SortFunc(now, func(a, b order.Item) int { return int(a.At - b.At) })
		if !slices.EqualFunc(now, want, func(a, b order.Item) bool { return a.ID == b.ID }) {
			t.Fatalf("%v: %s before %q gives %v", list, moved.ID, before, now)
		}
	}
	for _, bad := range [][2]string{{"c", ""}, {"a", "c"}} {
		if _, err := order.Moves([]order.Item{{"a", 1}, {"b", 2}}, nil, bad[0], bad[1], 10); err == nil {
			t.Errorf("%v: moved", bad)
		}
	}
}
