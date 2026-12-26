package workflows

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's workflows, with the instances of each, which it starts, follows, stops and starts again, one or several, and their steps. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the workflow of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the workflows, the one called workflow, the instance with this ID of the workflow's page of, what its version does, or the step of the instance's page in.
type route struct {
	workflow string
	of       *workflowPage
	instance string
	version  Version
	in       *instancePage
	step     stepKey
}

// page is the view's state, which its pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	list   *core.Resource[[]Workflow]
	poll   *poll
	query  *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, "")}
	p.list = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Workflow, error) {
		return p.client.List(ctx, v.AccountID)
	})
	p.poll = newPoll(cx, func() time.Duration {
		if p.nav.Depth() > 0 {
			return 0
		}
		list, _ := p.list.Get()
		for _, w := range list {
			for s, n := range w.Instances {
				if n > 0 && s.moving() {
					return 15 * time.Second
				}
			}
		}
		return 0
	}, p.list.Loading, p.list.Refetch, func() { p.list.Get() }, func() (func(context.Context) error, func()) {
		var fresh []Workflow
		return func(ctx context.Context) (err error) {
			fresh, err = p.client.List(ctx, v.AccountID)
			return err
		}, func() { p.list.Mutate(fresh) }
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.list, func(w Workflow) route { return route{workflow: w.Name} }), func(r route) kit.Item { return kit.Item{ID: r.workflow, Name: r.workflow} })
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, depth func() int) base.NavPage {
		// A page covered by another rests.
		top := func() bool { return depth() == p.nav.Depth() }
		switch {
		case r.in != nil:
			return r.in.stepPage(cx, r.step)
		case r.of != nil && r.version.ID != "":
			return r.of.plan(cx, r.version)
		case r.of != nil:
			return r.of.instance(cx, r.instance, top)
		case r.workflow != "":
			return p.workflow(cx, r.workflow, top)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.first(cx)
	})
}

func (p *page) back() { p.nav.Pop(1) }

// first is the page of the account's workflows.
func (p *page) first(cx *core.Scope) base.NavPage {
	return kit.Page{Title: locales.Title(cx), TestID: "workflows",
		Actions: []core.Node{kit.Refresh(cx, p.list.Loading, p.list.Refetch), kit.DashboardMenu(cx, kit.DashWorkflows.In(p.AccountID))},
		Body: kit.Async[[]Workflow]{Resource: p.list, IsEmpty: func(l []Workflow) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Workflow, Title: locales.None(cx), TestID: "no-workflows"},
			Then: func(cx *core.Scope, get func() []Workflow) core.Node {
				shown := func() []Workflow {
					return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, w Workflow) bool { return m.Match(w.Name, w.Script, w.Class, w.ID) })
				}
				return core.VStack(ui.FillRest,
					kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
					kit.Trouble(cx, p.poll.failed.Get, p.list.Refetch),
					p.table(cx, shown))
			}}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, rows func() []Workflow) core.Node {
	return kit.Table[Workflow]{TestID: "workflow", Label: locales.Title(cx), Rows: rows, Key: func(w Workflow) string { return w.Name },
		OnOpen: func(w Workflow) { p.nav.Push(route{workflow: w.Name}) },
		Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
		Columns: []kit.Column[Workflow]{
			{Title: locales.Name(cx), Flex: 1.4, Compare: kit.ByText(func(w Workflow) string { return w.Name }), Text: func(w Workflow) string { return w.Name }},
			{Title: locales.Worker(cx), Wide: true, Compare: kit.ByText(func(w Workflow) string { return w.Script }), Text: func(w Workflow) string { return w.Script }},
			{Title: locales.Class(cx), Wide: true, Text: func(w Workflow) string { return w.Class }},
			{Title: locales.Instances(cx), Flex: 2.6, Text: func(w Workflow) string { return runs(cx, w) }, Cell: func(cx *core.Scope, row func() Workflow) core.Node {
				// It wraps, as a count cut off would be missed.
				return core.Text{ContentFunc: func() string { return runs(cx, row()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}
			}},
		}}
}

// runs is what became of the workflow's instances, or why it has none.
func runs(cx *core.Scope, w Workflow) string {
	text := countsText(cx, w.Instances)
	switch {
	case text != "":
	case w.Triggered.IsZero():
		text = locales.NeverRun(cx)
	default:
		text = locales.NoInstances(cx)
	}
	if w.ScriptDeleted {
		text = locales.WorkerDeleted(cx) + " · " + text
	}
	return text
}
