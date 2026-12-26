package lists

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows an account's lists, the items on each, which it adds, imports, edits and deletes, and the bulk redirect rules. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the list with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page.
const (
	tabLists = "lists"
	tabRules = "rules"
)

// page is the view's state, which its pages share. A route of the stack is a list's page, the first page when it has no ID.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[List]
	tab    *core.Signal[string]
	lists  *core.Resource[[]List]
	query  *core.Signal[string]
	// rules load once a page that shows them is open.
	rules    *core.Resource[Ruleset]
	redirect *core.Signal[bool]
	switches *kit.Task
	rule     *ruleForm
	confirm  *kit.Confirm

	// The dialog makes a list, or describes the one editing.
	open        *core.Signal[bool]
	editing     *core.Signal[List]
	name        *core.Signal[string]
	kind        *core.Signal[Kind]
	description *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, List{}), tab: core.NewSignal(cx, tabLists), query: core.NewSignal(cx, ""), redirect: core.NewSignal(cx, false), switches: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		open: core.NewSignal(cx, false), editing: core.NewSignal(cx, List{}), name: core.NewSignal(cx, ""), kind: core.NewSignal(cx, IPs), description: core.NewSignal(cx, "")}
	p.lists = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]List, error) {
		return client.Lists(ctx, v.AccountID)
	})
	p.rules = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, p.redirect.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Ruleset, error) {
		return client.Rules(ctx, v.AccountID)
	})
	p.rule = newRuleForm(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.lists, func(l List) List { return l }), func(l List) kit.Item { return kit.Item{ID: l.ID, Name: l.Name} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, l List, _ func() int) base.NavPage {
			if l.ID == "" {
				if v.Back != nil {
					kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
				}
				return p.first(cx)
			}
			return newListPage(p, cx, l).screen(cx)
		}),
		p.form(cx), p.rule.dialog(cx), p.confirm,
	}}
}

func (p *page) show(tab string) {
	if tab == tabRules {
		p.redirect.Set(true)
	}
	p.tab.Set(tab)
}

func (p *page) first(cx *core.Scope) base.NavPage {
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabLists, Label: locales.Title(cx), TestID: "tab-lists"}, {Value: tabRules, Label: locales.BulkRedirects(cx), TestID: "tab-rules"}}}
	listed := func() bool { return p.tab.Get() == tabLists }
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{tabs}},
		core.Show{When: listed, Then: p.table, Else: p.rulesView})
	loading := func() bool {
		if listed() {
			return p.lists.Loading()
		}
		return p.rules.Loading()
	}
	refresh := func() {
		if p.tab.GetUntracked() == tabRules {
			p.rules.Refetch()
		}
		// The rules' form chooses among the lists.
		p.lists.Refetch()
	}
	add := core.Show{When: listed, Then: func(cx *core.Scope) core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.edit(List{Kind: IPs}) }})
	}, Else: func(cx *core.Scope) core.Node {
		return kit.New(ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, TestID: "add-rule", OnPress: p.rule.add,
			// A rule is made for one of the lists.
			Disabled: func() bool { _, known := p.lists.Get(); return !known && p.lists.Err() == nil }})
	}}
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		if listed() {
			return kit.DashboardMenu(cx, kit.DashConfigurations.In(p.AccountID))
		}
		return kit.DashboardMenu(cx, kit.DashRedirects.In(p.AccountID))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "lists", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// table is the account's lists.
func (p *page) table(cx *core.Scope) core.Node {
	return kit.Async[[]List]{Resource: p.lists, IsEmpty: func(l []List) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ListChecks, Title: locales.None(cx), TestID: "no-lists"},
		Then: func(cx *core.Scope, get func() []List) core.Node {
			shown := func() []List {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(l List) bool { return !kit.Matches(q, l.Name, l.Description, kindText(cx, l.Kind)) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[List]{TestID: "list", Label: locales.Title(cx), Rows: shown, Key: func(l List) string { return l.ID }, OnOpen: p.nav.Push,
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[List]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(l List) string { return l.Name }), Text: func(l List) string { return l.Name }},
						{Title: locales.Content(cx), Width: 130, Text: func(l List) string { return countText(cx, l.Kind, l.Items) }},
						{Title: locales.Description(cx), Flex: 3, Text: func(l List) string { return l.Description }},
						{Title: locales.Rules(cx), Width: 60, End: true, Wide: true, Text: func(l List) string { return kit.Count(cx, float64(l.Rules)) }},
						{Title: locales.Modified(cx), Width: 110, Wide: true, Compare: kit.ByTime(func(l List) time.Time { return l.Modified }), Text: func(l List) string { return kit.Ago(cx, l.Modified) }},
					}})
		}}
}

func kindText(cx *core.Scope, k Kind) string {
	switch k {
	case IPs:
		return locales.Ips(cx)
	case Hostnames:
		return locales.Hostnames(cx)
	case ASNs:
		return locales.Asns(cx)
	case Redirects:
		return locales.Redirects(cx)
	}
	return string(k)
}

func countText(cx *core.Scope, k Kind, n int) string {
	switch k {
	case Hostnames:
		return locales.HostnameCount(cx, n)
	case ASNs:
		return locales.AsnCount(cx, n)
	case Redirects:
		return locales.RedirectCount(cx, n)
	}
	return locales.IpCount(cx, n)
}

// edit opens the dialog on l, a new list when it has no ID.
func (p *page) edit(l List) {
	p.editing.Set(l)
	p.name.Set(l.Name)
	p.kind.Set(l.Kind)
	p.description.Set(l.Description)
	p.open.Set(true)
}

func (p *page) form(*core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.editing.Get()
		form := kit.Form{Open: p.open, Title: locales.EditDescription(cx), TestID: "list-form", Reload: p.lists.Refetch,
			Fields: []core.Node{kit.TextField(locales.Description(cx), p.description, ui.Input{AutoFocus: old.ID != "", MaxLength: MaxText, TestID: "list-description"})},
			Submit: func() func(ctx context.Context) error {
				text := strings.TrimSpace(p.description.GetUntracked())
				return func(ctx context.Context) error { return p.client.Describe(ctx, p.AccountID, old.ID, text) }
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				p.lists.Refetch()
			}}
		if old.ID != "" {
			return form
		}
		kinds := make([]ui.Option[Kind], len(Kinds))
		for i, k := range Kinds {
			kinds[i] = ui.Option[Kind]{Value: k, Label: kindText(cx, k)}
			if k == Hostnames || k == ASNs {
				kinds[i].Label = locales.Enterprise(cx, kinds[i].Label)
			}
		}
		name := func() string { return strings.TrimSpace(p.name.Get()) }
		bad := func() bool { return name() != "" && !ValidName(name()) }
		field := kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: true, MaxLength: MaxName, Placeholder: "blocked_ips", Invalid: bad, TestID: "list-name"})
		field.Rule = locales.BadName(cx)
		var made List
		form.Title, form.Action = locales.Add(cx), locales.Create(cx)
		form.Fields = append([]core.Node{field,
			kit.Field{Label: locales.Kind(cx), Control: ui.Select[Kind]{Options: kinds, Value: p.kind.Get, OnChange: p.kind.Set, Label: locales.Kind(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "list-kind"}}}, form.Fields...)
		form.Valid = func() bool { return ValidName(name()) }
		form.Submit = func() func(ctx context.Context) error {
			l := List{Name: core.Untracked(cx, name), Kind: p.kind.GetUntracked(), Description: strings.TrimSpace(p.description.GetUntracked())}
			return func(ctx context.Context) (err error) {
				made, err = p.client.Create(ctx, p.AccountID, l)
				return err
			}
		}
		form.Done = func() {
			p.lists.Refetch()
			p.nav.Push(made)
		}
		return form
	})
}

// told is work, a change of a list's items, with the failure of its operation in the user's language where Cloudflare gave no reason or did not say how it ended.
func (p *page) told(work func(ctx context.Context) error) func(ctx context.Context) error {
	unexplained, unknown := locales.OperationFailed(p.cx), locales.OperationUnknown(p.cx)
	return func(ctx context.Context) error {
		err := work(ctx)
		switch failed, ok := errors.AsType[*OperationError](err); {
		case ok && failed.Unknown:
			return errors.New(unknown + " " + failed.Message)
		case ok && failed.Message == "":
			return errors.New(unexplained)
		}
		return err
	}
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}
