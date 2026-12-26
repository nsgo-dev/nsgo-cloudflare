package securitycenter

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/securitycenter/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists what Cloudflare's scans found in an account by severity, and archives and restores it. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the insight with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// page is the view's state. Its stack has an insight for each page, one without an ID for the list.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[Insight]
	// active and archived are the two lists, of which archived holds which shows. The second loads once it is shown.
	active, archivedList *core.Resource[[]Insight]
	archived, wanted     *core.Signal[bool]
	severity             *core.Signal[Severity]
	query                *core.Signal[string]
	changing             *kit.Task
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, Insight{}), archived: core.NewSignal(cx, false), wanted: core.NewSignal(cx, false), severity: core.NewSignal(cx, Severity("")), query: core.NewSignal(cx, ""), changing: kit.NewTask(cx)}
	p.active = kit.NewResource(cx, v.Session, v.AccountID+"/active", nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Insight, error) {
		list, err := p.client.List(ctx, v.AccountID, false)
		// What a later scan no longer found asks for nothing.
		return slices.DeleteFunc(list, func(i Insight) bool { return i.Resolved }), err
	})
	p.archivedList = kit.NewResource(cx, v.Session, v.AccountID+"/archived", func() (struct{}, bool) { return struct{}{}, p.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Insight, error) {
		return p.client.List(ctx, v.AccountID, true)
	})
	at := kit.Arrive(cx, v.Item)
	// Looking for all there are would load what no tab asked for yet.
	at.Lists = nil
	kit.Follow(cx, at, p.nav, func() ([]Insight, bool, error) { return p.find(at.Item) }, func(i Insight) kit.Item { return kit.Item{ID: i.ID, Name: i.Title()} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, i Insight, _ func() int) base.NavPage {
			if i.ID == "" {
				if v.Back != nil {
					kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
				}
				return p.list(cx)
			}
			return p.detail(cx, i)
		}),
	}}
}

// set archives i or brings it back, moves it between the lists and then gives done what it is now.
func (p *page) set(i Insight, dismissed bool, done func(Insight)) {
	p.changing.Run(func(ctx context.Context) error { return p.client.SetDismissed(ctx, p.AccountID, i.ID, dismissed) }, func() {
		i.Dismissed = dismissed
		for _, l := range []struct {
			list *core.Resource[[]Insight]
			has  bool
		}{{p.active, !dismissed && !i.Resolved}, {p.archivedList, dismissed}} {
			var now []Insight
			var ok, loading bool
			p.cx.Untrack(func() { now, ok = l.list.Get(); loading = l.list.Loading() })
			if !ok {
				if loading {
					// Its first answer may be from before the change.
					l.list.Refetch()
				}
				continue
			}
			now = slices.DeleteFunc(slices.Clone(now), func(o Insight) bool { return o.ID == i.ID })
			if l.has {
				now = append(now, i)
				slices.SortStableFunc(now, compare)
			}
			kit.Settle(p.cx, l.list, now)
		}
		text := locales.Restored(p.cx)
		if dismissed {
			text = locales.ArchivedOne(p.cx)
		}
		kit.Notify(p.cx, text)
		done(i)
	})
}

func (p *page) list(cx *core.Scope) base.NavPage {
	shown := func() *core.Resource[[]Insight] {
		if p.archived.Get() {
			return p.archivedList
		}
		return p.active
	}
	tabs := ui.Tabs[bool]{Variant: ui.TabsUnderline, Value: p.archived.Get, Label: locales.Title(cx), TestID: "tabs", OnChange: func(archived bool) {
		if archived {
			p.wanted.Set(true)
		}
		p.archived.Set(archived)
	}, Options: []ui.Option[bool]{{Value: false, Label: locales.Active(cx), TestID: "tab-active"}, {Value: true, Label: locales.Archived(cx), TestID: "tab-archived"}}}
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{tabs}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			none, icon := locales.None(cx), lucide.ShieldCheck
			if p.archived.Get() {
				none, icon = locales.NoneArchived(cx), lucide.Archive
			}
			return kit.Async[[]Insight]{Resource: shown(), IsEmpty: func(l []Insight) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: icon, Title: none, TestID: "empty"}, Then: p.table}
		}))
	return kit.Page{Title: locales.Title(cx), TestID: "insights", Body: body, Actions: []core.Node{kit.Refresh(cx, func() bool { return shown().Loading() }, func() { core.Untracked(cx, shown).Refetch() }), kit.DashboardMenu(cx, kit.DashInsights.In(p.AccountID))}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, get func() []Insight) core.Node {
	severities := func() []ui.Option[Severity] {
		options := []ui.Option[Severity]{{Label: locales.AllSeverities(cx), TestID: "severity-all"}}
		for _, s := range []Severity{Critical, Moderate, Low} {
			n := 0
			for _, i := range get() {
				if i.Severity == s {
					n++
				}
			}
			options = append(options, ui.Option[Severity]{Value: s, Label: severityText(cx, s) + " · " + kit.Count(cx, float64(n)), TestID: "severity-" + strings.ToLower(string(s))})
		}
		return options
	}
	rows := func() []Insight {
		q, severity := p.query.Get(), p.severity.Get()
		return slices.DeleteFunc(slices.Clone(get()), func(i Insight) bool {
			return severity != "" && i.Severity != severity || !kit.Matches(q, i.Title(), i.Class, i.Subject, typeText(cx, i.Type))
		})
	}
	put := func(i Insight) { p.set(i, !i.Dismissed, func(Insight) {}) }
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.Filter(cx)), ui.Select[Severity]{OptionsFunc: severities, Value: p.severity.Get, OnChange: p.severity.Set, Label: locales.SeverityLabel(cx), Style: core.Style{Width: core.Pt(140)}, TestID: "severity"}),
		kit.Table[Insight]{TestID: "insight", Label: locales.Title(cx), Rows: rows, Key: func(i Insight) string { return i.ID }, OnOpen: func(i Insight) { p.nav.Push(i) },
			Acts: func(i Insight) []kit.Act {
				if p.changing.Busy() {
					return nil
				}
				return []kit.Act{{Label: putText(cx, i.Dismissed), Do: func() { put(i) }}}
			},
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Insight]{
				{Title: locales.Insight(cx), Flex: 4, Text: Insight.Title},
				{Title: locales.Concerns(cx), Flex: 3, Text: func(i Insight) string { return i.Subject }},
				{Title: locales.Type(cx), Flex: 3, Wide: true, Text: func(i Insight) string { return typeText(cx, i.Type) }},
				{Title: locales.Found(cx), Width: 88, Wide: true, Text: func(i Insight) string { return kit.Ago(cx, i.Since) }},
				{Title: locales.SeverityLabel(cx), Width: 84, Trailing: true, Text: func(i Insight) string { return severityText(cx, i.Severity) }, Cell: func(cx *core.Scope, row func() Insight) core.Node {
					return severityBadge(cx, func() Severity { return row().Severity })
				}},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Insight) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						icon := lucide.Archive
						if row().Dismissed {
							icon = lucide.ArchiveRestore
						}
						return ui.IconButton{Icon: icon, LabelFunc: func() string {
							return putText(cx, row().Dismissed) + ": " + row().Title() + ", " + row().Subject
						}, Disabled: p.changing.Busy, OnPress: func() { put(core.Untracked(cx, row)) }, TestID: "put"}
					})
				}},
			}})
}

// find looks for the insight id among the active ones, then among the archived, whose tab then shows.
func (p *page) find(id string) (all []Insight, known bool, err error) {
	if p.active.Loading() {
		return nil, false, nil
	}
	is := func(i Insight) bool { return i.ID == id }
	if all, _ = p.active.Get(); slices.ContainsFunc(all, is) {
		return all, true, nil
	}
	p.wanted.Set(true)
	if all, _ = p.archivedList.Get(); slices.ContainsFunc(all, is) {
		p.archived.Set(true)
	}
	// Only one that neither list has is gone. While the active ones cannot be read, their tab shows why.
	if state := p.archivedList.State(); p.active.State() == core.ResourceReady {
		known, err = state == core.ResourceReady || state == core.ResourceErrored, p.archivedList.Err()
	}
	return all, known, err
}

// putText is what the button of an insight does, which is archived now or not.
func putText(cx *core.Scope, dismissed bool) string {
	if dismissed {
		return locales.Restore(cx)
	}
	return locales.Archive(cx)
}

func severityText(cx *core.Scope, s Severity) string {
	switch s {
	case Critical:
		return locales.Critical(cx)
	case Moderate:
		return locales.Moderate(cx)
	case Low:
		return locales.Low(cx)
	}
	return string(s)
}

func severityBadge(cx *core.Scope, of func() Severity) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return severityText(cx, of()) }, TestID: "severity-badge", VariantFunc: func() ui.BadgeVariant {
		switch of() {
		case Critical:
			return ui.BadgeDanger
		case Moderate:
			return ui.BadgeWarn
		}
		return ui.BadgeNeutral
	}}}}
}

func typeText(cx *core.Scope, t Type) string {
	switch t {
	case Compliance:
		return locales.TypeCompliance(cx)
	case Email:
		return locales.TypeEmail(cx)
	case Exposed:
		return locales.TypeExposed(cx)
	case Insecure:
		return locales.TypeInsecure(cx)
	case Authentication:
		return locales.TypeAuthentication(cx)
	case Suggestion:
		return locales.TypeSuggestion(cx)
	}
	return string(t)
}

// detail is an insight's page.
func (p *page) detail(cx *core.Scope, i Insight) base.NavPage {
	now := core.NewSignal(cx, i)
	dismissed := func() bool { return now.Get().Dismissed }
	put := ui.Button{TextFunc: func() string { return putText(cx, dismissed()) }, Variant: ui.ButtonSecondary, Busy: p.changing.Busy, TestID: "put-one", OnPress: func() {
		one := now.GetUntracked()
		p.set(one, !one.Dismissed, now.Set)
	}}
	row := func(title, value string) core.Node {
		if value == "" {
			return core.Group{}
		}
		return ui.FormRow{Title: title, Value: func() string { return value }}
	}
	about := []core.Node{ui.FormRow{Title: locales.SeverityLabel(cx), Control: severityBadge(cx, func() Severity { return i.Severity })}}
	if i.Subject != "" {
		about = append(about, kit.Value(cx, locales.Concerns(cx), func() string { return i.Subject }))
	}
	about = append(about, row(locales.Type(cx), typeText(cx, i.Type)))
	if i.Source != "" && i.Source != "cloudflare" {
		about = append(about, row(locales.FoundBy(cx), i.Source))
	}
	if i.Resolved {
		about = append(about, row(locales.State(cx), locales.Resolved(cx)))
	}
	about = append(about, row(locales.Found(cx), kit.Time(cx, i.Since)), row(locales.Checked(cx), kit.Time(cx, i.Checked)))
	sections := []core.Node{ui.FormSection{Children: about}}
	if i.Method != "" {
		sections = append(sections, ui.FormSection{Title: locales.Method(cx), Children: []core.Node{ui.FormRow{Title: i.Method}}, TestID: "method"})
	}
	if advice := adviceRow(cx, i); advice != nil {
		sections = append(sections, ui.FormSection{Title: locales.Advice(cx), Children: []core.Node{advice}, TestID: "advice"})
	}
	if i.More {
		sections = append(sections, p.context(cx, i.ID))
	}
	return kit.Page{Title: i.Title(), TestID: "insight-page", Back: func() { p.nav.Pop(1) }, Actions: []core.Node{kit.DashboardMenu(cx, kit.DashInsights.In(p.AccountID)), put}, Body: kit.Scroll(sections...)}.Screen(cx)
}

// adviceRow is what Cloudflare says to do, and leads there when it says where.
func adviceRow(cx *core.Scope, i Insight) core.Node {
	u, err := url.Parse(i.Link)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		if i.Advice == "" {
			return nil
		}
		return ui.FormRow{Title: i.Advice}
	}
	text := i.Advice
	if text == "" {
		text = locales.Open(cx)
	}
	return ui.FormRow{Title: text, Variant: ui.FormRowAccent, OnPress: func() { cx.OpenURL(i.Link, nil) }, TestID: "resolve"}
}

// context is the rest of what Cloudflare knows, which each kind of insight has in a shape of its own.
func (p *page) context(cx *core.Scope, id string) core.Node {
	more := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (string, error) {
		return p.client.Context(ctx, p.AccountID, id)
	})
	return kit.Async[string]{Resource: more, IsEmpty: func(s string) bool { return s == "" }, Empty: core.Group{}, Then: func(cx *core.Scope, get func() string) core.Node {
		return core.VStack(core.Style{Gap: 6}, core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 12}},
			core.Text{Content: locales.Details(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(), kit.CopyButton(cx, locales.Details(cx), get)),
			core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
				editor.Editor{Value: get, LanguageFunc: func() string { return "json" }, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 1, MaxRows: 40, ScrollBeyondLastLine: -1, Label: locales.Details(cx), TestID: "context"},
			}})
	}}
}
