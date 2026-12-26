package access

import (
	"cmp"
	"context"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// testScreen is the page that tries o on everyone who ever signed in.
func (p *page) testScreen(cx *core.Scope, o Policy) base.NavPage {
	percent := core.NewSignal(cx, 0)
	test := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (PolicyTest, error) {
		cx.Post(func() { percent.Set(0) })
		return p.client.TestPolicy(ctx, p.AccountID, o, func(t PolicyTest) { cx.Post(func() { percent.Set(t.Percent) }) })
	})
	count := func(n int) string { return kit.Count(cx, float64(n)) }
	note := func(text func() string, testID string) core.Node {
		return core.Text{ContentFunc: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, Margin: core.Symmetric(8, kit.Gutter)}), TestID: testID}
	}
	result := func(t Tested) (string, ui.BadgeVariant) {
		switch t.Result {
		case "approved":
			return locales.Allowed(cx), ui.BadgeSuccess
		case "blocked":
			return locales.Blocked(cx), ui.BadgeDanger
		}
		return locales.NotTested(cx), ui.BadgeNeutral
	}
	resultText := func(t Tested) string { text, _ := result(t); return text }
	who := func(t Tested) string { return cmp.Or(t.Email, t.Name, t.ID) }
	// A test starts when the user asks for it.
	kit.Steady(cx, func() bool { return true })
	query := core.NewSignal(cx, "")
	body := core.VStack(ui.FillRest,
		core.Show{When: test.Loading, Then: func(cx *core.Scope) core.Node {
			return note(func() string { return locales.Testing(cx, count(percent.Get())) }, "testing")
		}},
		kit.Async[PolicyTest]{Resource: test, IsEmpty: func(t PolicyTest) bool { return t.Status == "complete" && len(t.People) == 0 }, Empty: kit.Blank{Icon: lucide.Users, Title: locales.NoUsers(cx), TestID: "no-users"},
			Then: func(cx *core.Scope, get func() PolicyTest) core.Node {
				rows := func() []Tested {
					var list []Tested
					for _, t := range get().People {
						if kit.Matches(query.Get(), t.Email, t.Name, resultText(t)) {
							list = append(list, t)
						}
					}
					return list
				}
				table := kit.Table[Tested]{TestID: "tested", Label: locales.TestTitle(cx), Rows: rows, Key: func(t Tested) string { return cmp.Or(t.ID, t.Email) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[Tested]{
						{Title: locales.Email(cx), Flex: 3, Text: who},
						{Title: locales.Name(cx), Flex: 2, Text: func(t Tested) string { return t.Name }},
						{Title: locales.Result(cx), Width: 110, Trailing: true, Text: resultText, Cell: func(cx *core.Scope, row func() Tested) core.Node {
							return ui.Badge{TextFunc: func() string { return resultText(row()) }, VariantFunc: func() ui.BadgeVariant { _, v := result(row()); return v }}
						}},
					}}
				// A test that was stopped may have got to nobody.
				some := func() bool { return len(get().People) > 0 }
				return core.VStack(ui.FillRest, core.Show{When: some, Then: func(cx *core.Scope) core.Node { return kit.Bar(kit.Search(cx, query, locales.FilterUsers(cx))) }},
					core.Show{When: func() bool { return get().Status != "complete" }, Then: func(cx *core.Scope) core.Node {
						return note(func() string { return locales.TestStopped(cx) }, "test-stopped")
					}},
					note(func() string {
						t := get()
						if t.Errored > 0 {
							return locales.TestCountsFailed(cx, count(t.Approved), count(t.Blocked), count(t.Errored))
						}
						return locales.TestCounts(cx, count(t.Approved), count(t.Blocked))
					}, "test-counts"),
					core.Show{When: some, Then: func(*core.Scope) core.Node { return table }})
			}})
	return kit.Page{Title: locales.TestTitle(cx), Body: body, Back: func() { p.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, test.Loading, test.Refetch)}, TestID: "test-page"}.Screen(cx)
}
