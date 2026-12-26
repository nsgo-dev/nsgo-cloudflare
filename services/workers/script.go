package workers

import (
	"context"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// tab is a part of a script's page.
type tab uint8

const (
	tabOverview tab = iota
	tabLogs
	tabDeployments
	tabBuilds
	tabTriggers
	tabSecrets
	tabCode
	tabs
)

// scriptPage is the state of a script's page. Its data outlives a change of tab, and each part first loads when its tab is opened.
type scriptPage struct {
	*page
	cx   *core.Scope
	name string
	tab  *core.Signal[tab]
	seen [tabs]*core.Signal[bool]
	// task runs what a switch or a button changes at once.
	task    *kit.Task
	confirm *kit.Confirm

	settings    *core.Resource[Settings]
	observed    *core.Resource[Observability]
	forwarded   *core.Resource[Forwarding]
	figures     *figures
	deployments *feed[Deployment]
	versions    *feed[Version]
	build       *buildPart
	dev         *core.Resource[WorkersDev]
	guards      *core.Resource[[]Guard]
	domains     *core.Resource[[]Domain]
	routes      *core.Resource[[]Route]
	crons       *core.Resource[[]string]
	runs        *core.Resource[[]CronRun]
	secrets     *core.Resource[[]Secret]
	modules     *core.Resource[[]Module]
	editing     *codeEdit
	log         *kit.Live[Event]
	archive     *archive
	// previews load once seePreviews is set.
	previews    *core.Resource[[]Preview]
	seePreviews *core.Signal[bool]
}

// loader is a part of a page that Refresh loads again.
type loader interface {
	Loading() bool
	Refetch()
}

func (p *page) script(cx *core.Scope, r route) base.NavPage {
	s := &scriptPage{page: p, cx: cx, name: r.script, tab: core.NewSignal(cx, r.tab), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	for t := range s.seen {
		s.seen[t] = core.NewSignal(cx, tab(t) == r.tab)
	}
	s.settings = load(s, p.client.Settings, tabOverview, tabSecrets)
	s.observed = load(s, p.client.Observability, tabOverview, tabLogs)
	s.forwarded = load(s, p.client.Forwarding, tabOverview)
	s.figures = newFigures(s)
	s.deployments = newFeed(s, p.client.Deployments, func(d Deployment) string { return d.ID }, tabOverview, tabDeployments)
	s.versions = newFeed(s, p.client.Versions, func(v Version) string { return v.ID }, tabOverview, tabDeployments)
	s.build = newBuildPart(s)
	s.dev = load(s, p.client.WorkersDev, tabDeployments, tabTriggers)
	s.guards = load(s, p.client.Guards, tabTriggers)
	s.domains = load(s, p.client.Domains, tabTriggers)
	s.routes = load(s, p.client.Routes, tabTriggers)
	s.crons = load(s, p.client.Crons, tabTriggers)
	s.runs = load(s, p.client.CronRuns, tabTriggers)
	s.secrets = load(s, p.client.Secrets, tabSecrets)
	// Code to edit is only shown as it is now.
	s.modules = core.NewResource(cx, s.opened([]tab{tabCode}), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Module, error) {
		return p.client.Source(ctx, p.AccountID, s.name)
	})
	s.editing = newCodeEdit(s)
	s.log = kit.NewLive[Event](cx)
	s.archive = newArchive(s)
	s.seePreviews = core.NewSignal(cx, false)
	s.previews = kit.NewResource(cx, p.Session, p.AccountID+"/"+r.script, func() (struct{}, bool) { return struct{}{}, s.seePreviews.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Preview, error) {
		return p.client.Previews(ctx, p.AccountID, r.script)
	})
	p.open[r.script] = s

	parts := map[tab][]loader{
		tabOverview:    {s.settings, s.observed, s.forwarded, s.figures, s.deployments.first, s.versions.first},
		tabLogs:        {s.archive.first, s.observed},
		tabDeployments: {s.deployments.first, s.versions.first, s.dev},
		tabBuilds:      {s.build.config, s.build.builds.first},
		tabTriggers:    {s.dev, s.guards, s.domains, s.routes, s.crons, s.runs},
		tabSecrets:     {s.secrets, s.settings},
		tabCode:        {s.modules},
	}
	loading := func() bool {
		for _, l := range parts[s.tab.Get()] {
			if l.Loading() {
				return true
			}
		}
		return false
	}
	refetch := func() {
		for _, l := range parts[s.tab.GetUntracked()] {
			l.Refetch()
		}
	}
	return kit.Page{Title: r.script, Back: func() { s.discard(func() { p.nav.Pop(1) }) }, Unsaved: s.editing.changed, TestID: "worker",
		Actions: []core.Node{
			// The live log has nothing to load again.
			core.Show{When: func() bool { return s.tab.Get() != tabLogs || s.archive.shown.Get() }, Then: func(cx *core.Scope) core.Node { return kit.Refresh(cx, loading, refetch) }},
			kit.More(core.NewSignal(cx, false), locales.More(cx), ui.MenuItem{Text: locales.Previews(cx), Icon: lucide.GitBranch, TestID: "previews", OnSelect: func() {
				s.seePreviews.Set(true)
				p.nav.Push(route{script: r.script, previews: true})
			}}, kit.InDashboard(cx, kit.DashWorker.In(p.AccountID, r.script)), ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: s.delete}),
		},
		Body: core.Group{s.tabs(cx), core.Dynamic(func(cx *core.Scope) core.Node {
			tab := s.tab.Get()
			// Only another tab replaces this one: what it reads as it is built, such as its words, would take what its dialogs hold.
			return core.Untracked(cx, func() core.Node {
				switch tab {
				case tabLogs:
					return s.logTab(cx)
				case tabDeployments:
					return s.history(cx)
				case tabBuilds:
					return s.buildTab(cx)
				case tabTriggers:
					return s.triggers(cx)
				case tabSecrets:
					return s.secretList(cx)
				case tabCode:
					return s.code(cx)
				}
				return s.overview(cx)
			})
		}), s.confirm}}.Screen(cx)
}

func (s *scriptPage) tabs(cx *core.Scope) core.Node {
	var labels [tabs]*core.Ref
	option := func(t tab, label, id string) ui.Option[tab] {
		labels[t] = &core.Ref{}
		return ui.Option[tab]{Value: t, Label: label, TestID: id, Content: core.Text{Content: label, MaxLines: 1, Ref: labels[t]}}
	}
	cx.Effect(func() {
		labels[s.tab.Get()].Reveal(core.RevealOptions{Horizontal: core.ScrollAlignCenter, Animated: true})
	})
	list := ui.Tabs[tab]{Variant: ui.TabsUnderline, Label: s.name, TestID: "tabs", Value: s.tab.Get,
		OnChange: func(t tab) {
			s.seen[t].Set(true)
			s.tab.Set(t)
		},
		Options: []ui.Option[tab]{
			option(tabOverview, locales.Overview(cx), "tab-overview"),
			option(tabLogs, locales.Logs(cx), "tab-logs"),
			option(tabDeployments, locales.Deployments(cx), "tab-deployments"),
			option(tabBuilds, locales.Builds(cx), "tab-builds"),
			option(tabTriggers, locales.Triggers(cx), "tab-triggers"),
			option(tabSecrets, locales.Secrets(cx), "tab-secrets"),
			option(tabCode, locales.Code(cx), "tab-code"),
		}}
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
		// They scroll sideways where they do not fit, as on a phone.
		core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(0, 2)}, Children: []core.Node{list}}}},
	}}
}

// load is a resource of the script that first loads when one of on is opened.
func load[T any](s *scriptPage, fetch func(ctx context.Context, account, script string) (T, error), on ...tab) *core.Resource[T] {
	return kit.NewResource(s.cx, s.Session, s.AccountID+"/"+s.name, s.opened(on), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) {
		return fetch(ctx, s.AccountID, s.name)
	})
}

func (s *scriptPage) opened(on []tab) func() (struct{}, bool) {
	return func() (struct{}, bool) {
		for _, t := range on {
			if s.seen[t].Get() {
				return struct{}{}, true
			}
		}
		return struct{}{}, false
	}
}

// changed loads what a new version or deployment makes out of date.
func (s *scriptPage) changed() {
	s.settings.Refetch()
	s.secrets.Refetch()
	s.deployments.first.Refetch()
	s.versions.first.Refetch()
	s.scripts.Refetch()
}

// delete asks for the script's name before it deletes it, and once more when Cloudflare objects, as for a script others are bound to.
func (s *scriptPage) delete() {
	var objection error
	done := func() {
		kit.Notify(s.page.cx, locales.Deleted(s.cx))
		s.scripts.Refetch()
		s.nav.Remove(func(r route) bool { return r.script == s.name })
	}
	s.confirm.AskTyped(s.name, locales.DeleteTitle(s.cx, s.name), locales.DeleteText(s.cx), kit.DeleteLabel(s.cx), func(ctx context.Context) error {
		err := s.client.Delete(ctx, s.AccountID, s.name, false)
		if objection = nil; session.KindOf(err) == session.KindOther && tail.Refused(err) {
			objection, err = err, nil
		}
		return err
	}, func() {
		if objection == nil {
			done()
			return
		}
		s.confirm.Ask(locales.ForceTitle(s.cx), locales.ForceText(s.cx, session.Message(objection)), locales.DeleteAnyway(s.cx),
			func(ctx context.Context) error { return s.client.Delete(ctx, s.AccountID, s.name, true) }, done)
	})
}
