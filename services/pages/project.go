package pages

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// The tabs of a project's page.
const (
	tabDeployments = "deployments"
	tabDomains     = "domains"
	tabVariables   = "variables"
	tabFunctions   = "functions"
	tabSettings    = "settings"
)

// projectPage is a project's page and what its tabs keep while another shows.
type projectPage struct {
	*service
	cx      *core.Scope
	name    string
	project *core.Resource[Project]
	task    *kit.Task
	confirm *kit.Confirm

	tab *core.Signal[string]
	// seen turns true as the domains' tab first shows, which is when they load.
	seen    *core.Signal[bool]
	domains *core.Resource[[]Domain]
	// shown is the name of the domain in the dialog.
	shown   *core.Signal[string]
	showing *core.Signal[bool]
	filter  *core.Signal[Environment]
	history *core.Resource[history]
	more    *kit.Task
	poll    *kit.Task
	// stale is why the last poll failed, until one works again: the poll itself forgets it at each try.
	stale    *core.Signal[error]
	variable variableForm

	// changes counts what the user changed, so that a poll from before a change is told.
	changes int
}

// history is as much of the deployments as was loaded.
type history struct {
	env  Environment
	list []Deployment
	// next is the page to load after list, and more whether there is one.
	next int
	more bool
}

func (s *service) project(cx *core.Scope, name string) base.NavPage {
	p := &projectPage{service: s, cx: cx, name: name, task: kit.NewTask(cx), confirm: kit.NewConfirm(cx), more: kit.NewTask(cx), poll: kit.NewTask(cx), stale: core.NewSignal[error](cx, nil),
		tab: core.NewSignal(cx, tabDeployments), seen: core.NewSignal(cx, false), shown: core.NewSignal(cx, ""), showing: core.NewSignal(cx, false),
		filter: core.NewSignal(cx, Environment(""))}
	s.open[name] = p
	cx.Cleanup(func() {
		if s.open[name] == p {
			delete(s.open, name)
		}
	})
	p.project = kit.NewResource(cx, s.Session, s.AccountID+"/"+name, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Project, error) {
		return s.client.Project(ctx, s.AccountID, name)
	})
	p.history = kit.NewResource(cx, s.Session, s.AccountID+"/"+name, func() (Environment, bool) { return p.filter.Get(), true }, func(ctx context.Context, env Environment, _ core.ResourceInfo) (history, error) {
		got, err := s.client.Deployments(ctx, s.AccountID, name, env, 1)
		return history{env: env, list: got.Deployments, next: 2, more: got.More}, err
	})
	p.domains = kit.NewResource(cx, s.Session, s.AccountID+"/"+name, func() (struct{}, bool) { return struct{}{}, p.seen.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Domain, error) {
		return s.client.Domains(ctx, s.AccountID, name)
	})
	p.variable = newVariableForm(cx)
	keep(cx, p.poll, p.stale, func() { p.history.Get() })
	every(cx, 10*time.Second, func() bool {
		h, _ := p.history.Get()
		return slices.ContainsFunc(h.list, func(d Deployment) bool { return !d.State.Finished() })
	}, p.follow)

	body := kit.Async[Project]{Resource: p.project, Then: func(cx *core.Scope, get func() Project) core.Node {
		// Only another tab replaces what shows: what this reads as it is built, such as its words, would take what the tabs' dialogs hold.
		return core.Untracked(cx, func() core.Node {
			return core.VStack(ui.FillRest, p.tabs(cx), core.Dynamic(func(cx *core.Scope) core.Node {
				tab := p.tab.Get()
				return core.Untracked(cx, func() core.Node { return p.content(cx, tab, get) })
			}))
		})
	}}
	branch, deploying := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	var started Deployment
	form := kit.Form{Open: deploying, Title: locales.Deploy(cx), Action: locales.Deploy(cx), TestID: "deploy-form",
		Reload: p.changed,
		Fields: []core.Node{kit.TextField(locales.Branch(cx), branch, ui.Input{TestID: "deploy-branch"})},
		Valid:  func() bool { return strings.TrimSpace(branch.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			name := strings.TrimSpace(branch.GetUntracked())
			return func(ctx context.Context) (err error) {
				started, err = s.client.Deploy(ctx, s.AccountID, p.name, name)
				return err
			}
		},
		Done: func() { p.started(started) }}
	upload := newUploadForm(p)
	return kit.Page{Title: name, Back: s.back, TestID: "project", Body: core.Group{body, form, upload.dialog(cx), p.confirm}, Actions: []core.Node{
		core.Show{When: func() bool { v, _ := p.project.Get(); return v.Live != nil }, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.ExternalLink, Label: locales.Visit(cx), TestID: "visit", OnPress: func() {
				v, _ := now(p.cx, p.project)
				cx.OpenURL("https://"+v.host(), nil)
			}}
		}},
		kit.Refresh(cx, func() bool { return p.project.Loading() || p.history.Loading() || p.domains.Loading() }, p.refresh),
		kit.DashboardMenu(cx, kit.DashPages.In(s.AccountID, name)),
		core.Show{When: func() bool { v, _ := p.project.Get(); return v.Source != nil }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Deploy(cx), Icon: lucide.Rocket, TestID: "deploy", OnPress: func() {
				v, _ := now(p.cx, p.project)
				branch.Set(v.ProductionBranch)
				deploying.Set(true)
			}}
		}},
		core.Show{When: func() bool { v, ok := p.project.Get(); return ok && v.Source == nil }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Deploy(cx), Icon: lucide.Rocket, TestID: "upload", OnPress: upload.show}
		}},
	}}.Screen(cx)
}

// content is what the tab shows.
func (p *projectPage) content(cx *core.Scope, tab string, get func() Project) core.Node {
	switch tab {
	case tabDomains:
		return p.domainsTab(cx, get)
	case tabVariables:
		return p.variablesTab(cx, get)
	case tabFunctions:
		return p.functionsTab(cx, get)
	case tabSettings:
		return p.settingsTab(cx, get)
	}
	return p.deploymentsTab(cx, get)
}

func (p *projectPage) tabs(cx *core.Scope) core.Node {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Label: p.name, Value: p.tab.Get, TestID: "tabs", Options: []ui.Option[string]{
		option(tabDeployments, locales.Deployments(cx)), option(tabDomains, locales.Domains(cx)), option(tabVariables, locales.Variables(cx)), option(tabFunctions, locales.Functions(cx)), option(tabSettings, locales.Settings(cx)),
	}, OnChange: func(tab string) {
		if tab == tabDomains {
			p.seen.Set(true)
		}
		p.tab.Set(tab)
	}}
	return kit.Strip(cx, list)
}

func (p *projectPage) refresh() {
	p.project.Refetch()
	p.history.Refetch()
	p.domains.Refetch()
}

// changed loads again what a new, deleted or live deployment changes.
func (p *projectPage) changed() {
	p.changes++
	p.project.Refetch()
	p.history.Refetch()
	p.projects.Refetch()
}

// started shows a deployment the user began.
func (p *projectPage) started(d Deployment) {
	kit.Notify(p.cx, locales.DeployStarted(p.cx))
	p.changed()
	p.nav.Push(route{Project: p.name, Deployment: d.ID, Short: d.ShortID})
}

// follow loads the newest deployments again, over the ones a longer list has already.
func (p *projectPage) follow() {
	env, changes := p.filter.GetUntracked(), p.changes
	var got DeploymentPage
	p.poll.RunQuiet(func(ctx context.Context) (err error) {
		got, err = p.client.Deployments(ctx, p.AccountID, p.name, env, 1)
		return err
	}, func() {
		p.stale.Set(nil)
		h, ok := now(p.cx, p.history)
		// An answer from before a change would take it back.
		if !ok || h.env != env || p.filter.GetUntracked() != env || p.changes != changes {
			return
		}
		for _, d := range got.Deployments {
			if slices.ContainsFunc(h.list, func(was Deployment) bool { return was.ID == d.ID && !was.State.Finished() }) {
				p.tell(d)
			}
		}
		live := !slices.ContainsFunc(got.Deployments, func(d Deployment) bool { return !d.State.Finished() })
		p.history.Mutate(h.over(got))
		if live {
			// The last build ended, so production may serve another deployment.
			p.project.Refetch()
			p.projects.Refetch()
		}
	})
}

// tell tells of a deployment that was followed to its end, which giving it up is not.
func (p *projectPage) tell(d Deployment) {
	if d.State == Deployed || d.State == Failed {
		kit.TellWork(p.cx, kit.Deploying, d.ID, p.name, core.Untracked(p.cx, func() string { return d.title(p.cx) }), d.State == Failed)
	}
}

// over is h with its start replaced by first, the first page as it is now. What h has within first's span and first lacks was deleted.
func (h history) over(first DeploymentPage) history {
	out := history{env: h.env, list: slices.Clone(first.Deployments), next: h.next, more: h.more}
	if !first.More || len(first.Deployments) == 0 {
		out.next, out.more = 2, first.More
		return out
	}
	oldest := first.Deployments[len(first.Deployments)-1].Created
	for _, d := range h.list {
		if d.Created.Before(oldest) {
			out.list = append(out.list, d)
		}
	}
	return out
}

// loadMore adds the next page of deployments.
func (p *projectPage) loadMore() {
	h, ok := now(p.cx, p.history)
	if !ok || !h.more {
		return
	}
	var got DeploymentPage
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		got, err = p.client.Deployments(ctx, p.AccountID, p.name, h.env, h.next)
		return err
	}, func() {
		current, ok := now(p.cx, p.history)
		if !ok || current.env != h.env || current.next != h.next {
			return
		}
		out := history{env: current.env, list: slices.Clone(current.list), next: current.next + 1, more: got.More}
		for _, d := range got.Deployments {
			// Deployments begun since the last page push others onto this one again.
			if !slices.ContainsFunc(out.list, func(o Deployment) bool { return o.ID == d.ID }) {
				out.list = append(out.list, d)
			}
		}
		p.history.Mutate(out)
	})
}

// title is what a deployment's row and page call it: the first line of its commit's message.
func (d Deployment) title(cx *core.Scope) string {
	line, _, _ := strings.Cut(strings.TrimSpace(d.Message), "\n")
	if line == "" && d.Trigger == "ad_hoc" {
		return locales.DirectUpload(cx)
	}
	return cmp.Or(line, d.ShortID)
}

// details is what the commit message says after its first line.
func (d Deployment) details() string {
	_, rest, _ := strings.Cut(strings.TrimSpace(d.Message), "\n")
	return strings.TrimSpace(rest)
}

func (d Deployment) shortCommit() string { return d.Commit[:min(7, len(d.Commit))] }

func (p *projectPage) deploymentsTab(cx *core.Scope, get func() Project) core.Node {
	live := func(d Deployment) bool { l := get().Live; return l != nil && l.ID == d.ID }
	table := kit.Async[history]{Resource: p.history, IsEmpty: func(h history) bool { return len(h.list) == 0 },
		Empty: kit.Blank{Icon: lucide.Rocket, Title: locales.NoDeployments(cx), TestID: "no-deployments"},
		Then: func(cx *core.Scope, get func() history) core.Node {
			return kit.Table[Deployment]{TestID: "deployment", Label: locales.Deployments(cx), Rows: func() []Deployment { return get().list }, Key: func(d Deployment) string { return d.ID },
				OnOpen: func(d Deployment) {
					p.nav.Push(route{Project: p.name, Deployment: d.ID, Short: d.ShortID})
				},
				OnLoadMore: p.loadMore,
				Columns: []kit.Column[Deployment]{
					{Title: locales.Deployment(cx), Flex: 4, Text: func(d Deployment) string { return d.title(cx) }},
					{Title: locales.Branch(cx), Flex: 2, Text: func(d Deployment) string { return d.Branch }},
					{Title: locales.Commit(cx), Width: 64, Mono: true, Wide: true, Text: Deployment.shortCommit},
					{Title: locales.Environment(cx), Width: 88, Text: func(d Deployment) string { return environmentText(cx, d.Environment) }},
					{Title: locales.Created(cx), Width: 88, Text: func(d Deployment) string { return kit.Ago(cx, d.Created) }},
					{Title: locales.Status(cx), Width: 88, Trailing: true, Text: func(d Deployment) string { return stateText(cx, d.State, live(d)) }, Cell: func(cx *core.Scope, row func() Deployment) core.Node {
						return stateBadge(cx, func() (State, bool) { d := row(); return d.State, live(d) })
					}},
				}}
		}}
	return core.VStack(ui.FillRest,
		kit.Bar(ui.Select[Environment]{Label: locales.Environment(cx), Value: p.filter.Get, OnChange: p.filter.Set, TestID: "environment", Style: core.Style{Width: core.Pt(180)},
			Options: []ui.Option[Environment]{{Label: locales.AllEnvironments(cx)}, {Value: Production, Label: locales.Production(cx)}, {Value: Preview, Label: locales.Preview(cx)}}}),
		table, kit.Trouble(cx, p.more.Err, p.loadMore), kit.Trouble(cx, p.stale.Get, p.follow))
}
