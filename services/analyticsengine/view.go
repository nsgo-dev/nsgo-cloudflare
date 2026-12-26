package analyticsengine

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's datasets, and runs SQL on what is in them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the dataset of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// page is what the view's pages share. A route is the name of a dataset, or "" for the first page.
type page struct {
	View
	client   *Client
	nav      *base.Nav[string]
	datasets *core.Resource[[]string]
	query    *core.Signal[string]
	// drafts are the SQL of each dataset's page, for it to have when it opens again, and history is what ran on any, the last first.
	drafts  map[string]draft
	history *core.Signal[[]string]
}

// draft is what of a dataset's page outlives it: its text, and what of it last ran.
type draft struct{ sql, ran string }

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, client: NewClient(v.Session), nav: base.NewNav(cx, ""), query: core.NewSignal(cx, ""), drafts: map[string]draft{}, history: core.NewSignalFunc(cx, []string(nil), slices.Equal)}
	p.datasets = kit.NewResource(cx, v.Session, v.AccountID+"/datasets", nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]string, error) {
		return p.client.Datasets(ctx, v.AccountID)
	})
	kit.Hold(cx, func() bool {
		for _, d := range p.drafts {
			if strings.TrimSpace(d.sql) != "" && d.sql != d.ran {
				return true
			}
		}
		return false
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.datasets, func(name string) string { return name }), func(name string) kit.Item { return kit.Item{ID: name, Name: name} })
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, dataset string, _ func() int) base.NavPage {
		if dataset != "" {
			return newConsole(cx, p, dataset).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
}

// list is the first page.
func (p *page) list(cx *core.Scope) base.NavPage {
	body := kit.Async[[]string]{Resource: p.datasets, IsEmpty: func(l []string) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ChartNoAxesCombined, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []string) core.Node {
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[string]{TestID: "dataset", Label: locales.Title(cx), Key: func(name string) string { return name }, Name: func(name string) string { return name },
					Rows: func() []string {
						q := p.query.Get()
						return slices.DeleteFunc(slices.Clone(get()), func(name string) bool { return !kit.Matches(q, name) })
					},
					OnOpen:  p.nav.Push,
					Acts:    func(name string) []kit.Act { return []kit.Act{kit.Copying(cx, locales.Name(cx), name)} },
					Empty:   kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[string]{{Title: locales.Name(cx), Compare: kit.ByText(func(name string) string { return name }), Text: func(name string) string { return name }}},
				})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "analyticsengine", Body: body, Actions: []core.Node{
		kit.Refresh(cx, p.datasets.Loading, p.datasets.Refetch), kit.DashboardMenu(cx, kit.DashDatasets.In(p.AccountID))}}.Screen(cx)
}
