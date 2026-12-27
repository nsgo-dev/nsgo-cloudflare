package kit_test

import (
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestMetricsOnAPhone stands the numbers of a phone in pairs, the first of an odd number across both, so that a long one has room.
func TestMetricsOnAPhone(t *testing.T) {
	for _, n := range []int{1, 2, 3, 5, 6} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return kit.Root(cx, func(cx *core.Scope) core.Node {
					m := kit.NewMetrics(cx)
					for i := range n {
						m.All = append(m.All, kit.Metric{ID: fmt.Sprint(i), Title: func(*core.Scope) string { return "No such name" }, Total: func() (float64, bool) { return 150_153_428, true }, Text: kit.Count,
							Body: func(*core.Scope, func(cx *core.Scope, get func() kit.Series) core.Node) core.Node {
								return core.Spacer()
							}})
					}
					return m
				})
			}, nsgotest.Size(360, 700), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
			app.WaitFor("id:metric-0", wait)
			app.Settle()
			all := app.Find("id:metrics").Bounds().Size.Width
			for i := range n {
				got := app.Find(fmt.Sprint("id:metric-", i)).Bounds().Size.Width
				if whole := i == 0 && n%2 == 1; whole != (got == all) || got < all/2-8 {
					t.Errorf("number %d of %d is %v wide of %v", i+1, n, got, all)
				}
			}
		})
	}
}
