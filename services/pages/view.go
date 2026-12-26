package pages

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Pages projects and opens them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the project of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the view's stack: the list, a project, or one of its deployments.
type route struct {
	Project string
	// Deployment and Short are the deployment's IDs.
	Deployment, Short string
	// Live is the live log of the deployment's Functions.
	Live bool
}

// service is what the pages share.
type service struct {
	View
	cx       *core.Scope
	client   *Client
	nav      *base.Nav[route]
	projects *core.Resource[[]Project]
	// open are the projects' pages in the stack, by name, for the pages of their deployments above them.
	open map[string]*projectPage
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	at, routes := kit.Arrive(cx, v.Item), []route{{}}
	if at.Item != "" {
		// Its page needs only the name, and the list comes ten projects at a time.
		routes = append(routes, route{Project: at.Item})
	}
	s := &service{View: v, cx: cx, client: client, nav: base.NewNav(cx, routes...), open: map[string]*projectPage{}}
	s.projects = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Project, error) {
		return client.Projects(ctx, v.AccountID)
	})
	kit.Follow(cx, at, s.nav, kit.Listed(s.projects, func(p Project) route { return route{Project: p.Name} }), func(r route) kit.Item { return kit.Item{ID: r.Project, Name: r.Project} })
	return s.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.Live:
			return s.liveLog(cx, r)
		case r.Deployment != "":
			return s.deployment(cx, r)
		case r.Project != "":
			return s.project(cx, r.Project)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return s.list(cx)
	})
}

func (s *service) back() { s.nav.Pop(1) }

// list is the account's projects.
func (s *service) list(cx *core.Scope) base.NavPage {
	query := core.NewSignal(cx, "")
	create, creating := s.creation(cx)
	table := kit.Async[[]Project]{Resource: s.projects, IsEmpty: func(l []Project) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.PanelsTopLeft, Title: locales.NoProjects(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Project) core.Node {
			shown := func() []Project {
				return kit.Filter(get(), query.Get(), func(m kit.Matcher, p Project) bool {
					return m.Match(p.Name, sourceText(cx, p)) || m.MatchSlice(p.Domains)
				})
			}
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, query, locales.SearchProjects(cx))),
				kit.Table[Project]{TestID: "project", Label: locales.Title(cx), Rows: shown, Key: func(p Project) string { return p.Name },
					OnOpen: func(p Project) { s.nav.Push(route{Project: p.Name}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoProjectMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Project]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(p Project) string { return p.Name }), Text: func(p Project) string { return p.Name }},
						{Title: locales.Domain(cx), Flex: 3, Text: Project.host},
						{Title: locales.From(cx), Flex: 3, Wide: true, Text: func(p Project) string { return sourceText(cx, p) }},
						{Title: locales.Deployed(cx), Width: 96, Wide: true, Text: func(p Project) string {
							if p.Latest == nil {
								return ""
							}
							return kit.Ago(cx, p.Latest.Created)
						}},
						{Title: locales.Status(cx), Width: 104, Trailing: true, Text: func(p Project) string {
							if p.Latest == nil {
								return locales.NeverDeployed(cx)
							}
							return stateText(cx, p.Latest.State, p.Live != nil && p.Live.ID == p.Latest.ID)
						}, Cell: func(cx *core.Scope, row func() Project) core.Node {
							return core.Show{When: func() bool { return row().Latest != nil }, Then: func(cx *core.Scope) core.Node {
								return stateBadge(cx, func() (State, bool) {
									p := row()
									if p.Latest == nil {
										return Queued, false
									}
									return p.Latest.State, p.Live != nil && p.Live.ID == p.Latest.ID
								})
							}, Else: func(cx *core.Scope) core.Node {
								return core.Text{Content: locales.NeverDeployed(cx), MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
							}}
						}},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "projects", Body: core.Group{table, creating}, Actions: []core.Node{kit.Refresh(cx, s.projects.Loading, s.projects.Refetch), kit.DashboardMenu(cx, kit.DashWorkers.In(s.AccountID)), create}}.Screen(cx)
}

// host is where people reach the project: its own domain before Cloudflare's.
func (p Project) host() string {
	if d := p.CustomDomain(); d != "" {
		return d
	}
	return p.Subdomain
}

func sourceText(cx *core.Scope, p Project) string {
	if p.Source == nil {
		return locales.DirectUpload(cx)
	}
	return p.Source.Owner + "/" + p.Source.Repo
}

// stateText is the word for a deployment's state, or for its being the one production serves.
func stateText(cx *core.Scope, state State, live bool) string {
	if live {
		return locales.StateLive(cx)
	}
	switch state {
	case Building:
		return locales.StateBuilding(cx)
	case Deployed:
		return locales.StateDeployed(cx)
	case Failed:
		return locales.StateFailed(cx)
	case Canceled:
		return locales.StateCanceled(cx)
	case Skipped:
		return locales.StateSkipped(cx)
	}
	return locales.StateQueued(cx)
}

// stateBadge shows a deployment's state, and whether it is the one production serves.
func stateBadge(cx *core.Scope, get func() (state State, live bool)) core.Node {
	return ui.Badge{TextFunc: func() string { state, live := get(); return stateText(cx, state, live) }, VariantFunc: func() ui.BadgeVariant {
		state, live := get()
		switch {
		case live:
			return ui.BadgeSuccess
		case state == Failed:
			return ui.BadgeDanger
		case !state.Finished():
			return ui.BadgeAccent
		}
		return ui.BadgeNeutral
	}}
}

func environmentText(cx *core.Scope, e Environment) string {
	if e == Preview {
		return locales.Preview(cx)
	}
	return locales.Production(cx)
}

// detail is a row of a FormSection that shows value whole, however long, with what acts on it at the end.
func detail(label string, value core.Node, trailing ...core.Node) core.Node {
	children := []core.Node{
		core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{Width: core.Pt(128), FlexShrink: core.NoShrink})},
		core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{value}},
	}
	return core.HStack(core.Style{Gap: 10, MinHeight: core.Pt(40), Padding: core.Symmetric(6, 12)}, append(children, trailing...)...)
}

var mutedText = ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})

func detailText(text func() string) core.Node {
	return core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: mutedText}
}

// detailHash is a value read by its ends, such as a commit's hash or a record's name, on one line; the copy button beside it gives the whole.
func detailHash(text func() string) core.Node {
	return core.Text{ContentFunc: text, Selectable: core.SelectableOn, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}
}

func detailCode(text func() string) core.Node {
	return core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}
}

// every runs work each d for as long as on holds and cx lasts.
func every(cx *core.Scope, d time.Duration, on func() bool, work func()) {
	running, ticks := core.NewMemo(cx, on), core.NewSignal(cx, 0)
	cx.Effect(func() {
		if !running.Get() {
			return
		}
		ticks.Get()
		cx.AfterFunc(d, func() {
			work()
			ticks.Update(func(n int) int { return n + 1 })
		})
	})
}

// keep puts each failure of t in failed, for what shows it not to come and go with every try, and forgets it when what value reads was loaded anew.
func keep(cx *core.Scope, t *kit.Task, failed *core.Signal[error], value func()) {
	cx.Effect(func() {
		value()
		failed.Set(nil)
	})
	cx.Effect(func() {
		if err := t.Err(); err != nil {
			failed.Set(err)
		}
	})
}

// now is r's value as an event reads it, without following it.
func now[T any](cx *core.Scope, r *core.Resource[T]) (value T, ok bool) {
	value = core.Untracked(cx, func() (v T) {
		v, ok = r.Get()
		return v
	})
	return value, ok
}
