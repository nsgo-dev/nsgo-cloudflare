package rules

import (
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows a zone's rules of every phase of this package, edits them, its snippets and its error pages, tries which of them a request meets, turns its managed transforms and URL normalization on and off, and lists its page rules. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName stands in the examples of empty fields.
	ZoneName string
	// AccountID is for the trace of a request, which is not there without it, and for the way to Cloudflare's dashboard, which asks for the account then.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs that are no phase.
const (
	tabManaged    = "managed"
	tabPageRules  = "pagerules"
	tabSnippets   = "snippets"
	tabConnector  = "connector"
	tabErrorPages = "errorpages"
)

// tabs are the phases by how often they are used, not by when they run.
var tabs = []string{string(Redirects), string(Rewrites), string(RequestHeaders), string(ResponseHeaders), string(CacheRules), string(Origins), string(Configuration), string(Compression), string(CustomErrors), tabErrorPages, tabSnippets, tabConnector, tabManaged, tabPageRules}

// tabsWidth is about what every tab takes; a narrower page has a menu of them, and where a font is wider the tabs scroll.
const tabsWidth core.Points = 1100

// route is a page of the stack: the tabs, the form of a rule of phase, whose rule has no ID when it is new, or that of snippet, which has no name then, or the trace of a request.
type route struct {
	phase   Phase
	rule    Rule
	snippet *Snippet
	trace   bool
}

// page is the view's state. Each tab loads as it is first shown.
type page struct {
	View
	cx        *core.Scope
	client    *Client
	nav       *base.Nav[route]
	tab       *core.Signal[string]
	seen      *core.Signal[[]string]
	width     *core.Signal[core.Points]
	phases    map[string]*phaseTab
	managed   *managedTab
	pageRules *pageRulesTab
	snippets  *snippetsTab
	connector *connectorTab
	errors    *errorPagesTab
	confirm   *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabs[0]), seen: core.NewSignalFunc(cx, tabs[:1:1], nil), width: core.NewSignal(cx, core.Points(0)), phases: map[string]*phaseTab{}, confirm: kit.NewConfirm(cx)}
	for _, phase := range Phases {
		p.phases[string(phase)] = newPhaseTab(p, phase)
	}
	p.managed, p.pageRules, p.snippets, p.connector, p.errors = newManagedTab(p), newPageRulesTab(p), newSnippetsTab(p), newConnectorTab(p), newErrorPagesTab(p)
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			if r.phase != "" {
				return newRulePage(p.phases[string(r.phase)], cx, r.rule).screen(cx)
			}
			if r.snippet != nil {
				return newSnippetPage(p.snippets, cx, r.snippet).screen(cx)
			}
			if r.trace {
				return newTracePage(p, cx).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.confirm,
	}}
}

// when is the source of what a tab loads: nothing until it is shown. Through a memo, as another tab's first showing would load this one again.
func (p *page) when(tab string) func() (struct{}, bool) {
	seen := core.NewMemo(p.cx, func() bool { return slices.Contains(p.seen.Get(), tab) })
	return func() (struct{}, bool) { return struct{}{}, seen.Get() }
}

func (p *page) show(tab string) {
	if seen := p.seen.GetUntracked(); !slices.Contains(seen, tab) {
		p.seen.Set(append(slices.Clone(seen), tab))
	}
	p.tab.Set(tab)
}

// tabber is what the first page asks of the tab it shows.
type tabber interface {
	view(cx *core.Scope) core.Node
	loading() bool
	refresh()
}

func (p *page) at(tab string) tabber {
	switch tab {
	case tabManaged:
		return p.managed
	case tabPageRules:
		return p.pageRules
	case tabSnippets:
		return p.snippets
	case tabConnector:
		return p.connector
	case tabErrorPages:
		return p.errors
	}
	return p.phases[tab]
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	options := make([]ui.Option[string], len(tabs))
	for i, tab := range tabs {
		options[i] = ui.Option[string]{Value: tab, Label: phaseName(cx, Phase(tab)), TestID: "tab-" + tab}
		switch tab {
		case tabManaged:
			options[i].Label = locales.Managed(cx)
		case tabPageRules:
			options[i].Label = locales.PageRules(cx)
		case tabSnippets:
			options[i].Label = locales.Snippets(cx)
		case tabConnector:
			options[i].Label = locales.CloudConnector(cx)
		case tabErrorPages:
			options[i].Label = locales.ErrorPages(cx)
		}
	}
	narrow := core.NewMemo(cx, func() bool {
		w := p.width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < tabsWidth
	})
	chooser := core.Dynamic(func(cx *core.Scope) core.Node {
		if narrow.Get() {
			return kit.Bar(ui.Select[string]{Options: options, Value: p.tab.Get, OnChange: p.show, Label: locales.Kind(cx), TestID: "kind", Style: core.Style{FlexGrow: 1, MaxWidth: core.Pt(400)}})
		}
		return kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Kind(cx), TestID: "tabs", Options: options})
	})
	body := core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { p.width.Set(b.Size.Width) }, Children: []core.Node{
		chooser,
		core.Dynamic(func(cx *core.Scope) core.Node { return p.at(p.tab.Get()).view(cx) }),
	}}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		tab := p.tab.Get()
		switch {
		case tab == tabSnippets:
			return kit.New(ui.Button{Text: locales.AddSnippet(cx), Icon: lucide.Plus, OnPress: func() { p.nav.Push(route{snippet: &Snippet{}}) }, TestID: "add"})
		case tab == tabConnector:
			return kit.New(ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, OnPress: p.connector.add, TestID: "add"})
		case p.phases[tab] != nil:
			return kit.New(ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, OnPress: func() { p.phases[tab].open(newRule(Phase(tab))) }, TestID: "add"})
		}
		return core.Group{}
	})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		place := kit.DashRules
		switch p.tab.Get() {
		case tabPageRules:
			place = kit.DashPageRules
		case tabConnector:
			place = kit.DashConnector
		case tabErrorPages:
			place = kit.DashErrorPages
		}
		address := place.In(p.AccountID, p.ZoneName)
		if p.AccountID == "" {
			return kit.DashboardMenu(cx, address)
		}
		// A trace needs the account.
		return kit.More(core.NewSignal(cx, false), locales.More(cx),
			ui.MenuItem{Text: locales.TraceTitle(cx), Icon: lucide.Crosshair, TestID: "trace-request", OnSelect: func() { p.nav.Push(route{trace: true}) }},
			kit.InDashboard(cx, address))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "rules", Body: body, Actions: []core.Node{
		kit.Refresh(cx, func() bool { return p.at(p.tab.Get()).loading() }, func() { p.at(p.tab.GetUntracked()).refresh() }), menu, add}}.Screen(cx)
}

// phaseTab is the rules of a phase.
type phaseTab struct {
	*page
	phase Phase
	rules *core.Resource[Ruleset]
	task  *kit.Task
}

func newPhaseTab(p *page, phase Phase) *phaseTab {
	return &phaseTab{page: p, phase: phase, task: kit.NewTask(p.cx), rules: kit.NewResource(p.cx, p.Session, p.ZoneID+"/"+string(phase), p.when(string(phase)), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Ruleset, error) {
		return p.client.Rules(ctx, p.ZoneID, phase)
	})}
}

func (t *phaseTab) loading() bool { return t.rules.Loading() }

func (t *phaseTab) refresh() { t.rules.Refetch() }

func (t *phaseTab) open(r Rule) { t.nav.Push(route{phase: t.phase, rule: r}) }

func ruleName(cx *core.Scope, r Rule) string {
	if r.Description == "" {
		return locales.Unnamed(cx)
	}
	return r.Description
}

// called is what a rule goes by in a sentence: its name, or without one the place the table numbers it with.
func (t *phaseTab) called(cx *core.Scope, r Rule) string {
	if r.Description != "" {
		return r.Description
	}
	set, _ := t.rules.Get()
	if i := slices.IndexFunc(set.Rules, func(o Rule) bool { return o.ID == r.ID }); i >= 0 {
		return locales.Numbered(cx, strconv.Itoa(i+1))
	}
	return ruleName(cx, r)
}

// view is the phase's rules in the order they run.
func (t *phaseTab) view(cx *core.Scope) core.Node {
	return kit.Async[Ruleset]{Resource: t.rules, IsEmpty: func(s Ruleset) bool { return len(s.Rules) == 0 },
		Empty: kit.Blank{Icon: lucide.Route, Title: locales.NoRules(cx), TestID: "no-rules"},
		Then: func(cx *core.Scope, get func() Ruleset) core.Node {
			indexByID := core.NewMemoFunc(cx, func() map[string]int {
				rules := get().Rules
				m := make(map[string]int, len(rules))
				for i, o := range rules {
					m[o.ID] = i
				}
				return m
			}, nil)
			index := func(r Rule) int {
				if i, ok := indexByID.Get()[r.ID]; ok {
					return i
				}
				return -1
			}
			return kit.Table[Rule]{TestID: "rule", Label: phaseName(cx, t.phase), Rows: func() []Rule { return get().Rules }, Key: func(r Rule) string { return r.ID },
				OnOpen: t.open, Name: func(r Rule) string { return t.called(cx, r) },
				Acts: func(r Rule) []kit.Act {
					acts := kit.Acts(t.ruleItems(cx, func() Rule { return r }, get, index)...)
					if !t.task.Busy() {
						acts = append(acts, kit.Switching(cx, r.Enabled, func(on bool) { t.enable(r, on) }))
					}
					return acts
				},
				Columns: []kit.Column[Rule]{
					{Title: locales.Rule(cx), Flex: 2, Text: func(r Rule) string { return ruleName(cx, r) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
							core.Text{ContentFunc: func() string { return strconv.Itoa(index(row()) + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(14)})},
							core.Text{ContentFunc: func() string { return ruleName(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
								s := ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
								if r := row(); !r.Enabled || r.Description == "" {
									s.Color = core.ColorTextMuted
								}
								return s
							}})
					}},
					{Title: locales.Does(cx), Flex: 3, Text: func(r Rule) string { return summary(cx, r) }},
					{Title: locales.Expression(cx), Flex: 3, Mono: true, Wide: true, Text: func(r Rule) string { return oneLine(r.Expression) }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r Rule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, t.called(cx, row())) }, Disabled: t.task.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "rule-enabled",
							OnChange: func(on bool) { t.enable(core.Untracked(cx, row), on) }}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Rule) core.Node { return t.menu(cx, row, get, index) }},
				}}
		}}
}

// ruleItems is what the menu of row does.
func (t *phaseTab) ruleItems(cx *core.Scope, row func() Rule, get func() Ruleset, index func(Rule) int) []core.Node {
	rule := func() Rule { return core.Untracked(cx, row) }
	// Changes go one at a time, since each answers with all the rules.
	first := func() bool { return index(row()) <= 0 || t.task.Busy() }
	last := func() bool { return index(row()) >= len(get().Rules)-1 || t.task.Busy() }
	// to moves the rule before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			before := core.Untracked(cx, func() string {
				rules := get().Rules
				if i := index(row()) + places; i < len(rules) {
					return rules[max(i, 0)].ID
				}
				return ""
			})
			t.move(rule(), before)
		}
	}
	const end = 1 << 20
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { t.open(rule()) }, TestID: "rule-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.MoveTop(cx), Icon: lucide.ArrowUpToLine, Disabled: first, OnSelect: to(-end), TestID: "rule-top"},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: first, OnSelect: to(-1), TestID: "rule-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: last, OnSelect: to(2), TestID: "rule-down"},
		ui.MenuItem{Text: locales.MoveBottom(cx), Icon: lucide.ArrowDownToLine, Disabled: last, OnSelect: to(end), TestID: "rule-bottom"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { t.remove(rule(), nil) }, TestID: "rule-delete"},
	}
}

func (t *phaseTab) menu(cx *core.Scope, row func() Rule, get func() Ruleset, index func(Rule) int) core.Node {
	open := core.NewSignal(cx, false)
	label := func() string { return locales.MoreFor(cx, t.called(cx, row())) }
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "rule-menu",
		Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: t.ruleItems(cx, row, get, index)}
}

// current is the phase's rules as they show.
func (t *phaseTab) current() Ruleset {
	return core.Untracked(t.cx, func() Ruleset { s, _ := t.rules.Get(); return s })
}

// change runs a request that answers with the phase's rules as they then are, and shows them; when it fails, the rules load again, since what shows may be what was asked for.
func (t *phaseTab) change(work func(ctx context.Context) (Ruleset, error)) {
	var set Ruleset
	t.task.Run(func(ctx context.Context) (err error) {
		if set, err = work(ctx); err != nil {
			t.cx.Post(t.rules.Refetch)
		}
		return err
	}, func() { kit.Settle(t.cx, t.rules, set) })
}

// enable turns r on or off, and shows it at once.
func (t *phaseTab) enable(r Rule, on bool) {
	if core.Untracked(t.cx, t.task.Busy) {
		return
	}
	set := t.current()
	set.Rules = slices.Clone(set.Rules)
	if i := slices.IndexFunc(set.Rules, func(o Rule) bool { return o.ID == r.ID }); i >= 0 {
		set.Rules[i].Enabled = on
		t.rules.Mutate(set)
	}
	gone := locales.Gone(t.cx)
	t.change(func(ctx context.Context) (Ruleset, error) {
		set, err := t.client.EditRule(ctx, t.ZoneID, t.phase, r.ID, func(r *Rule) error { r.Enabled = on; return nil })
		return set, explained(err, gone)
	})
}

func (t *phaseTab) move(r Rule, before string) {
	set := t.current()
	t.change(func(ctx context.Context) (Ruleset, error) {
		return t.client.MoveRule(ctx, t.ZoneID, set.ID, r.ID, before)
	})
}

func (t *phaseTab) remove(r Rule, done func()) {
	set := t.current()
	var left Ruleset
	name := core.Untracked(t.cx, func() string { return t.called(t.cx, r) })
	t.confirm.Ask(locales.DeleteTitle(t.cx, name), locales.DeleteText(t.cx), kit.DeleteLabel(t.cx), func(ctx context.Context) (err error) {
		left, err = t.client.DeleteRule(ctx, t.ZoneID, t.phase, set.ID, r.ID)
		return err
	}, func() {
		kit.Settle(t.cx, t.rules, left)
		kit.Notify(t.cx, locales.Deleted(t.cx))
		if done != nil {
			done()
		}
	})
}
