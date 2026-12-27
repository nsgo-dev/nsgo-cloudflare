package kit_test

import (
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

func TestFilterAndFilterFunc(t *testing.T) {
	items := []string{"alpha", "beta", "gamma", "delta"}

	// Empty query returns the original slice unchanged.
	if got := kit.Filter(items, "", func(m kit.Matcher, s string) bool { return m.MatchOne(s) }); &got[0] != &items[0] || len(got) != len(items) {
		t.Fatalf("empty query = %v", got)
	}
	// Query matching every element reuses the original backing slice without copying.
	if got := kit.Filter(items, "a", func(m kit.Matcher, s string) bool { return m.MatchOne(s) }); &got[0] != &items[0] || len(got) != len(items) {
		t.Fatalf("all-match = %v", got)
	}
	// Query matching none returns nil.
	if got := kit.Filter(items, "zzz", func(m kit.Matcher, s string) bool { return m.MatchOne(s) }); got != nil {
		t.Fatalf("no-match = %v", got)
	}
	// Partial match preserves order and exact elements.
	got := kit.Filter(items, "ta", func(m kit.Matcher, s string) bool { return m.MatchOne(s) })
	if !slices.Equal(got, []string{"beta", "delta"}) {
		t.Fatalf("partial = %v", got)
	}

	// Dynamic bitset path (> 4096 items).
	large := make([]int, 5000)
	for i := range large {
		large[i] = i
	}
	evens := kit.FilterFunc(large, func(n int) bool { return n%2 == 0 })
	if len(evens) != 2500 || evens[0] != 0 || evens[2499] != 4998 {
		t.Fatalf("large filter len=%d first=%d last=%d", len(evens), evens[0], evens[len(evens)-1])
	}
	allLarge := kit.FilterFunc(large, func(int) bool { return true })
	if len(allLarge) != len(large) || &allLarge[0] != &large[0] {
		t.Fatalf("large all-match did not reuse slice")
	}
}

func TestMatcherASCIIAndUnicode(t *testing.T) {
	m := kit.NewMatcher("api")
	for _, tc := range []struct {
		field string
		want  bool
	}{
		{"API-service.example.com", true},
		{"bücher-API.example.com", true},
		{"ＡＰＩ.example.com", true},
		{"bücher.example.com", false},
		{"short", false},
		{"long-pure-ascii-hostname-that-does-not-match-" + strconv.Itoa(12345), false},
	} {
		if got := m.MatchOne(tc.field); got != tc.want {
			t.Errorf("MatchOne(%q) = %v, want %v", tc.field, got, tc.want)
		}
	}
}
