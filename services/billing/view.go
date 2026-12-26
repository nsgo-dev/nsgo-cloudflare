package billing

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows an account's usage and its cost, the limits and alerts on it, its subscriptions and its billing history. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page, which are also the names of what they load.
const (
	tabUsage         = "usage"
	tabLimits        = "limits"
	tabSubscriptions = "subscriptions"
	tabHistory       = "history"
)

// route is a page of the stack: the tabs when it names no product.
type route struct{ family, name, unit string }

// page is the view's state. What its tabs show loads as they first open.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	tab    *core.Signal[string]
	wanted *core.Signal[string]
	query  *core.Signal[string]

	periods *core.Resource[[]Period]
	// chosen is the place among periods of the one that shows.
	chosen        *core.Signal[int]
	usage         *core.Resource[report]
	limits        *limitsTab
	subscriptions *core.Resource[[]Subscription]
	history       *core.Resource[[]Entry]
	// entry is what the dialog shows of history.
	entry *core.Signal[Entry]
	open  *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabUsage), wanted: core.NewSignal(cx, tabUsage), query: core.NewSignal(cx, ""),
		chosen: core.NewSignal(cx, 0), entry: core.NewSignal(cx, Entry{}), open: core.NewSignal(cx, false)}
	p.periods = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Period, error) {
		return p.client.Periods(ctx, v.AccountID)
	})
	p.usage = core.NewResource(cx, p.period, func(ctx context.Context, at Period, _ core.ResourceInfo) (report, error) {
		u, err := p.client.Usage(ctx, v.AccountID, at)
		return report{Usage: u, period: at}, err
	})
	p.limits = newLimitsTab(p)
	p.subscriptions = kit.NewResource(cx, v.Session, v.AccountID, p.when(tabSubscriptions), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Subscription, error) {
		return p.client.Subscriptions(ctx, v.AccountID)
	})
	p.history = kit.NewResource(cx, v.Session, v.AccountID, p.when(tabHistory), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Entry, error) {
		return p.client.History(ctx, v.AccountID)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			if r != (route{}) {
				return p.product(cx, r)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.first(cx)
		}),
		core.Dynamic(p.entryInfo), core.Dynamic(p.limits.limitForm), core.Dynamic(p.limits.budgetForm), p.limits.confirm,
	}}
}

func (p *page) when(tab string) func() (struct{}, bool) {
	return func() (struct{}, bool) { return struct{}{}, strings.Contains(p.wanted.Get(), tab) }
}

func (p *page) show(tab string) {
	p.query.Set("")
	if now := p.wanted.GetUntracked(); !strings.Contains(now, tab) {
		p.wanted.Set(now + " " + tab)
	}
	p.tab.Set(tab)
}

func (p *page) first(cx *core.Scope) base.NavPage {
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabUsage, Label: locales.Usage(cx), TestID: "tab-usage"}, {Value: tabLimits, Label: locales.Limits(cx), TestID: "tab-limits"}, {Value: tabSubscriptions, Label: locales.Subscriptions(cx), TestID: "tab-subscriptions"}, {Value: tabHistory, Label: locales.History(cx), TestID: "tab-history"}}}
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink}, Children: []core.Node{tabs}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch p.tab.Get() {
			case tabLimits:
				return p.limits.view(cx)
			case tabSubscriptions:
				return p.subscriptionsView(cx)
			case tabHistory:
				return p.historyView(cx)
			}
			return p.usageView(cx)
		}))
	loading := func() bool {
		switch p.tab.Get() {
		case tabLimits:
			return p.limits.loading()
		case tabSubscriptions:
			return p.subscriptions.Loading()
		case tabHistory:
			return p.history.Loading()
		}
		return p.loadingUsage()
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabLimits:
			p.limits.refresh()
		case tabSubscriptions:
			p.subscriptions.Refetch()
		case tabHistory:
			p.history.Refetch()
		default:
			p.refreshUsage()
		}
	}
	return kit.Page{Title: locales.Title(cx), TestID: "billing", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashBilling.In(p.AccountID))}}.Screen(cx)
}

func (p *page) subscriptionsView(cx *core.Scope) core.Node {
	return kit.Async[[]Subscription]{Resource: p.subscriptions, IsEmpty: func(l []Subscription) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.CreditCard, Title: locales.NoSubscriptions(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Subscription) core.Node {
			shown := func() []Subscription {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(s Subscription) bool { return !kit.Matches(q, s.Name, s.Zone, statusText(cx, s)) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterSubscriptions(cx))),
				kit.Table[Subscription]{TestID: "subscription", Label: locales.Subscriptions(cx), Rows: shown, Key: func(s Subscription) string { return s.ID },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Subscription]{
						{Title: locales.Name(cx), Flex: 3, Text: func(s Subscription) string { return s.Name }},
						{Title: locales.Status(cx), Width: 180, Text: func(s Subscription) string { return statusText(cx, s) }, Cell: func(cx *core.Scope, row func() Subscription) core.Node {
							return core.Text{ContentFunc: func() string { return statusText(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
								color := core.ColorTextMuted
								if s := row().State; s == "AwaitingPayment" || s == "Failed" || s == "Expired" {
									color = core.ColorDanger
								}
								return ui.TypeCaption.Merge(core.Style{Color: color})
							}}
						}},
						// After the status, since the account's own have none, which would leave a gap at the start of a stacked row's line.
						{Title: locales.Website(cx), Flex: 2, Text: func(s Subscription) string { return s.Zone }},
						{Title: locales.Price(cx), Width: 130, End: true, Trailing: true, Text: func(s Subscription) string { return priceText(cx, s) }},
					}})
		}}
}

// billingDate is the day a period ends, in UTC as Cloudflare's billing dates and the periods of the usage are.
func billingDate(cx *core.Scope, t time.Time) string { return kit.Date(cx, t.UTC(), "yMMMd") }

// priceText is what a subscription costs and how often.
func priceText(cx *core.Scope, s Subscription) string {
	price := money(cx, s.Price)
	switch {
	case s.Contract:
		return locales.ByContract(cx)
	case s.Price.Nanos == 0:
		return locales.Free(cx)
	case s.Frequency == "weekly":
		return locales.Weekly(cx, price)
	case s.Frequency == "monthly":
		return locales.Monthly(cx, price)
	case s.Frequency == "quarterly":
		return locales.Quarterly(cx, price)
	case s.Frequency == "yearly":
		return locales.Yearly(cx, price)
	}
	return price
}

// statusText is what becomes of a subscription, and when.
func statusText(cx *core.Scope, s Subscription) string {
	ends := func(with func(cx *core.Scope, date string) string, without string) string {
		if s.Ends.IsZero() {
			return without
		}
		return with(cx, billingDate(cx, s.Ends))
	}
	switch s.State {
	case "Paid", "Provisioned":
		return ends(locales.Renews, locales.Active(cx))
	case "Trial":
		return ends(locales.TrialUntil, locales.Trial(cx))
	case "Cancelled":
		return ends(locales.EndsOn, locales.Cancelled(cx))
	case "AwaitingPayment":
		return locales.AwaitingPayment(cx)
	case "Failed":
		return locales.Failed(cx)
	case "Expired":
		return locales.Expired(cx)
	}
	return s.State
}

func (p *page) historyView(cx *core.Scope) core.Node {
	return kit.Async[[]Entry]{Resource: p.history, IsEmpty: func(l []Entry) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ReceiptText, Title: locales.NoHistory(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Entry) core.Node {
			shown := func() []Entry {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(e Entry) bool {
					return !kit.Matches(q, entryTitle(e), e.Type, kindText(cx, e.Type), e.Invoice, outcome(cx, e))
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterHistory(cx))),
				kit.Table[Entry]{TestID: "entry", Label: locales.History(cx), Rows: shown, Key: func(e Entry) string { return e.ID },
					OnOpen: func(e Entry) {
						p.entry.Set(e)
						p.open.Set(true)
					},
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Entry]{
						{Title: locales.Description(cx), Flex: 3, Text: entryTitle},
						{Title: locales.Date(cx), Width: 110, Text: func(e Entry) string { return dateText(cx, e.Time) }},
						{Title: locales.Status(cx), Width: 120, Text: func(e Entry) string { return outcome(cx, e) }, Cell: func(cx *core.Scope, row func() Entry) core.Node {
							return core.Text{ContentFunc: func() string { return outcome(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
								color := core.ColorTextMuted
								if row().Due.Nanos > 0 {
									color = core.ColorDanger
								}
								return ui.TypeCaption.Merge(core.Style{Color: color})
							}}
						}},
						{Title: locales.Amount(cx), Width: 100, End: true, Trailing: true, Text: func(e Entry) string { return money(cx, e.Amount) }},
					}})
		}}
}

func dateText(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return kit.Date(cx, t.Local(), "yMMMd")
}

// entryTitle is what an entry is about, in Cloudflare's words.
func entryTitle(e Entry) string {
	for _, s := range []string{e.Description, e.Action, e.Type} {
		if s != "" {
			return s
		}
	}
	return e.ID
}

// outcome is what became of an entry: what is still to be paid, or else Cloudflare's word.
func outcome(cx *core.Scope, e Entry) string {
	if e.Due.Nanos > 0 {
		return locales.Due(cx, money(cx, e.Due))
	}
	if strings.EqualFold(e.Status, "paid") {
		return locales.Paid(cx)
	}
	return e.Status
}

// kindText is an entry's type or action. The API lists no values for them, so one not seen yet shows as it came.
func kindText(cx *core.Scope, word string) string {
	switch strings.ToLower(word) {
	case "charge":
		return locales.Charge(cx)
	case "refund":
		return locales.Refund(cx)
	case "subscription":
		return locales.Subscription(cx)
	}
	return word
}

func (p *page) entryInfo(cx *core.Scope) core.Node {
	e := p.entry.Get()
	var rows []core.Node
	add := func(title, value, testID string) {
		if value != "" {
			rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }, TestID: testID})
		}
	}
	add(locales.Amount(cx), money(cx, e.Amount), "entry-amount")
	add(locales.Status(cx), outcome(cx, e), "entry-status")
	add(locales.Date(cx), kit.Time(cx, e.Time), "entry-date")
	add(locales.Kind(cx), strings.Trim(kindText(cx, e.Type)+" · "+kindText(cx, e.Action), " ·"), "entry-kind")
	if e.Invoice != "" {
		rows = append(rows, kit.Value(cx, locales.Invoice(cx), func() string { return e.Invoice }))
	}
	return kit.Info{Open: p.open, Title: entryTitle(e), TestID: "entry-info", Children: []core.Node{ui.FormSection{Children: rows}}}
}
