package aigateway

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// tab is a part of a gateway's page.
type tab uint8

const (
	tabLogs tab = iota
	tabUsage
	tabRoutes
	tabKeys
	tabEndpoints
)

// gatewayPage is a gateway's logs, numbers, dynamic routes, provider keys and URLs.
type gatewayPage struct {
	*overview
	cx      *core.Scope
	gateway *core.Signal[Gateway]
	tab     *core.Signal[tab]
	history *history
	flows   *flows
	keys    *keyring
	confirm *kit.Confirm

	search, model, provider *core.Signal[string]
	// typed is what stands in the search field, which counts once it is entered.
	typed           *core.Signal[string]
	period          *core.Signal[time.Duration]
	outcome, cached *core.Signal[answer]
	first           *core.Resource[firstPage]
	// found is where the logs are, once that is known, and at the same for what shows them.
	found atomic.Pointer[place]
	at    *core.Signal[place]
	// models are the ones seen in the gateway's logs, which its filter offers.
	models  *core.Signal[[]string]
	seen    *core.Signal[bool]
	rows    *core.Signal[[]Log]
	next    *core.Signal[mark]
	loading *core.Signal[bool]
	failed  *core.Signal[error]
	// query is what the logs shown were asked for with, so that later pages count their period from the same moment.
	query LogQuery
	// generation counts the lists of logs, so that a page asked for by filters no longer set is dropped.
	generation int
	// wanted is whether the next page was asked for and has not come. The list asks once per number of rows, so what first brings again has to ask for it itself.
	wanted bool
}

// answer is what a filter of a yes or no question keeps.
type answer uint8

const (
	either answer = iota
	yes
	no
)

func (a answer) query() *bool {
	if a == either {
		return nil
	}
	is := a == yes
	return &is
}

// filters are what the logs shown match, comparable so that only a change loads them again.
type filters struct {
	search, provider, model string
	// period goes back from now, and is 0 for all there is.
	period          time.Duration
	outcome, cached answer
}

// firstPage is the newest logs that match what was asked with query, of which filtered says whether it was less than all.
type firstPage struct {
	LogPage
	filtered bool
	query    LogQuery
	at       place
}

// mark is where a page of logs begins: its number, or in Workers Logs the log before it. The zero mark is none.
type mark struct {
	page  int
	after string
}

func (f filters) query(now time.Time) LogQuery {
	q := LogQuery{Search: f.search, Provider: f.provider, Model: f.model, Success: f.outcome.query(), Cached: f.cached.query()}
	if f.period > 0 {
		q.Since = now.Add(-f.period)
	}
	return q
}

// place is where an account's logs are.
type place struct {
	// workers says that it is Workers Logs, where they have fields.
	workers bool
	fields  LogFields
	// locked says that the session may not read them there.
	locked bool
}

// logsMoved is the day from which a new account's requests are logged in Workers Logs.
var logsMoved = time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)

// find looks for the logs of the gateway called id.
func (c *Client) find(ctx context.Context, id string) (place, error) {
	workers, err := c.LogsInWorkers(ctx)
	if err != nil {
		// Without an answer there is what Cloudflare says of accounts by their first gateway, which only counts where there are no logs.
		page, err := c.Logs(ctx, id, LogQuery{})
		if err != nil || len(page.Logs) > 0 {
			return place{}, err
		}
		list, err := c.Gateways(ctx)
		if err != nil {
			return place{}, err
		}
		workers = !slices.ContainsFunc(list, func(g Gateway) bool { return g.Created.Before(logsMoved) })
	}
	if !workers {
		return place{}, nil
	}
	fields, err := c.LogFields(ctx)
	if forbidden(err) {
		return place{workers: true, locked: true}, nil
	}
	return place{workers: true, fields: fields}, err
}

// forbidden reports whether err says that the session is good, but may not do what it asked: Cloudflare answers some of that with 401.
func forbidden(err error) bool {
	if session.KindOf(err) == session.KindSignedOut {
		e, ok := session.AsAPIError(err)
		return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == session.CodeAuthentication })
	}
	return session.KindOf(err) == session.KindForbidden
}

// page returns a page of the logs of the gateway called id.
func (c *Client) page(ctx context.Context, id string, at place, q LogQuery) (LogPage, error) {
	switch {
	case at.locked:
		return LogPage{}, nil
	case at.workers:
		return c.WorkersLogs(ctx, id, at.fields, q)
	}
	return c.Logs(ctx, id, q)
}

func newGatewayPage(cx *core.Scope, o *overview, g Gateway) *gatewayPage {
	p := &gatewayPage{overview: o, cx: cx, gateway: core.NewSignalFunc(cx, g, nil), tab: core.NewSignal(cx, tabLogs), confirm: kit.NewConfirm(cx), model: core.NewSignal(cx, ""), provider: core.NewSignal(cx, ""), search: core.NewSignal(cx, ""), typed: core.NewSignal(cx, ""), period: core.NewSignal(cx, time.Duration(0)), at: core.NewSignal(cx, place{}),
		outcome: core.NewSignal(cx, either), cached: core.NewSignal(cx, either), seen: core.NewSignal(cx, false), rows: core.NewSignalFunc[[]Log](cx, nil, nil), models: core.NewSignalFunc(cx, nil, slices.Equal[[]string]),
		next: core.NewSignal(cx, mark{}), loading: core.NewSignal(cx, false), failed: core.NewSignal[error](cx, nil)}
	usage := core.NewMemo(cx, func() bool { return p.tab.Get() == tabUsage })
	p.history = newHistory(cx, o.client, g.ID, usage.Get)
	routes := core.NewMemo(cx, func() bool { return p.tab.Get() == tabRoutes })
	p.flows = newFlows(cx, o, g.ID, routes.Get)
	o.wantCustoms.Set(true)
	keys := core.NewMemo(cx, func() bool { return p.tab.Get() == tabKeys })
	p.keys = newKeyring(cx, o.client, g.ID, func() bool { return p.gateway.Get().Authentication }, p.confirm, keys.Get)
	p.first = core.NewResource(cx, func() (filters, bool) { return p.filters(), true }, func(ctx context.Context, f filters, info core.ResourceInfo) (firstPage, error) {
		at := p.found.Load()
		if at == nil || info.Refetching {
			found, err := o.client.find(ctx, g.ID)
			if err != nil {
				return firstPage{}, err
			}
			at = &found
			p.found.Store(at)
		}
		now := time.Now()
		q := f.query(now)
		if at.workers {
			q.Until = now
		}
		page, err := o.client.page(ctx, g.ID, *at, q)
		return firstPage{page, f != filters{}, q, *at}, err
	})
	// A list loaded again, as by Refresh, has the gateway as it is now.
	cx.Effect(func() {
		list, _ := o.gateways.Get()
		if i := slices.IndexFunc(list, func(now Gateway) bool { return now.ID == g.ID }); i >= 0 {
			p.gateway.Set(list[i])
		}
	})
	cx.Effect(func() {
		seen := slices.Clone(p.models.GetUntracked())
		for _, l := range p.rows.Get() {
			if l.Model != "" && !slices.Contains(seen, l.Model) {
				seen = append(seen, l.Model)
			}
		}
		slices.Sort(seen)
		p.models.Set(seen)
	})
	cx.Effect(func() {
		first, ok := p.first.Get()
		if !ok {
			return
		}
		p.generation++
		p.rows.Set(first.Logs)
		p.next.Set(mark{first.Next, first.After})
		p.query = first.query
		p.at.Set(first.at)
		p.loading.Set(false)
		p.failed.Set(nil)
		if len(first.Logs) > 0 {
			p.seen.Set(true)
		}
		if p.wanted {
			p.wanted = false
			cx.Post(p.more)
		}
	})
	return p
}

func (p *gatewayPage) filters() filters {
	return filters{search: p.search.Get(), period: p.period.Get(), provider: p.provider.Get(), model: p.model.Get(), outcome: p.outcome.Get(), cached: p.cached.Get()}
}

func (p *gatewayPage) filtered() bool { return p.filters() != filters{} }

// more loads the next page of logs under the ones shown.
func (p *gatewayPage) more() {
	next := p.next.GetUntracked()
	if next == (mark{}) {
		return
	}
	p.wanted = true
	if p.loading.GetUntracked() || core.Untracked(p.cx, p.first.Loading) {
		return
	}
	p.loading.Set(true)
	p.failed.Set(nil)
	generation, query, at := p.generation, p.query, p.at.GetUntracked()
	query.Page, query.After = next.page, next.after
	// The numbered pages go on from the logs that are here: those that came since would push them out of reach.
	if rows := p.rows.GetUntracked(); !at.workers && len(rows) > 0 && !rows[0].Time.IsZero() {
		query.Until = rows[0].Time.Truncate(time.Second).Add(time.Second)
	}
	var ctx context.Context
	p.cx.Run(func() { ctx = p.cx.Context() })
	id := p.gateway.GetUntracked().ID
	go func() {
		answer, err := p.client.page(ctx, id, at, query)
		p.cx.Post(func() {
			if generation != p.generation {
				return
			}
			p.loading.Set(false)
			if err != nil {
				p.failed.Set(err)
				return
			}
			p.wanted = false
			p.next.Set(mark{answer.Next, answer.After})
			p.rows.Update(func(rows []Log) []Log {
				rows = slices.Clone(rows)
				for _, l := range answer.Logs {
					if !slices.ContainsFunc(rows, func(r Log) bool { return r.ID == l.ID }) {
						rows = append(rows, l)
					}
				}
				return rows
			})
		})
	}()
}

func (p *gatewayPage) settings() {
	p.nav.Push(route{gateway: p.gateway.GetUntracked(), settings: true, elsewhere: p.at.GetUntracked().workers})
}

// deleteLogs deletes the logs the filters find.
func (p *gatewayPage) deleteLogs() {
	cx, id, chosen := p.cx, p.gateway.GetUntracked().ID, core.Untracked(p.cx, p.filters)
	title, text := locales.DeleteAllLogs(cx), locales.DeleteAllLogsText(cx)
	if chosen != (filters{}) {
		title, text = locales.DeleteTheseLogs(cx), locales.DeleteTheseLogsText(cx, strings.Join(p.said(chosen), " · "))
	}
	// The logs shown may still be those of other filters.
	query, unlike := chosen.query(time.Now()), errors.New(locales.FilterIgnored(cx))
	p.confirm.AskTyped(id, title, text, kit.DeleteLabel(cx), func(ctx context.Context) error {
		err := p.client.DeleteLogs(ctx, id, query)
		if errors.Is(err, ErrNoFilter) {
			return unlike
		}
		return err
	}, func() {
		kit.Notify(cx, locales.LogsDeleted(cx))
		p.first.Refetch()
	})
}

// said is what the filters keep, in words.
func (p *gatewayPage) said(f filters) []string {
	cx := p.cx
	var all []string
	switch f.period {
	case time.Hour:
		all = append(all, locales.LastHour(cx))
	case 24 * time.Hour:
		all = append(all, locales.LastDay(cx))
	case 7 * 24 * time.Hour:
		all = append(all, locales.LastWeek(cx))
	case 30 * 24 * time.Hour:
		all = append(all, locales.LastMonth(cx))
	}
	if f.provider != "" {
		all = append(all, p.providerName(f.provider))
	}
	if f.model != "" {
		all = append(all, f.model)
	}
	switch f.outcome {
	case yes:
		all = append(all, locales.Succeeded(cx))
	case no:
		all = append(all, locales.Failed(cx))
	}
	switch f.cached {
	case yes:
		all = append(all, locales.Cached(cx))
	case no:
		all = append(all, locales.NotCached(cx))
	}
	return all
}

func (p *gatewayPage) page(cx *core.Scope, back func()) base.NavPage {
	always := func() bool { return true }
	id := p.gateway.GetUntracked().ID
	remove := func() {
		text := locales.DeleteText(cx)
		if p.gateway.GetUntracked().Default {
			text = locales.DeleteDefaultText(cx)
		}
		p.confirm.AskTyped(id, locales.DeleteTitle(cx), text, kit.DeleteLabel(cx), func(ctx context.Context) error { return p.client.Delete(ctx, id) }, func() {
			kit.Notify(p.overview.cx, locales.Deleted(p.overview.cx))
			p.gateways.Refetch()
			p.nav.Remove(func(r route) bool { return r.gateway.ID == id })
		})
	}
	return kit.Page{Title: id, Back: back, TestID: "gateway-page",
		Actions: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch p.tab.Get() {
				case tabLogs:
					return kit.Refresh(cx, func() bool { return p.first.Loading() || p.gateways.Loading() }, func() { p.first.Refetch(); p.gateways.Refetch() })
				case tabUsage:
					return kit.Refresh(cx, p.history.usage.Loading, p.history.usage.Refetch)
				case tabRoutes:
					return kit.Refresh(cx, p.flows.routes.Loading, p.flows.routes.Refetch)
				case tabKeys:
					return kit.Refresh(cx, p.keys.keys.Loading, p.keys.keys.Refetch)
				}
				return nil
			}),
			ui.IconButton{Icon: lucide.Settings, Label: locales.Settings(cx), OnPress: p.settings, TestID: "settings"},
			kit.MoreWhile(locales.More(cx), kit.Choice{When: always, Item: kit.InDashboard(cx, kit.DashGateway.In(p.client.accountID, id))},
				// Logs in Workers Logs go by themselves after a week.
				kit.Choice{When: func() bool { return p.tab.Get() == tabLogs && p.seen.Get() && !p.at.Get().workers }, Item: ui.MenuItem{TextFunc: func() string {
					if p.search.Get() != "" {
						return locales.DeleteLogsSearch(cx)
					}
					return locales.DeleteLogs(cx)
				}, Icon: lucide.Eraser, Variant: ui.MenuItemDanger, Disabled: func() bool { return p.search.Get() != "" || len(p.rows.Get()) == 0 }, OnSelect: p.deleteLogs, TestID: "delete-logs"}},
				kit.Choice{When: always, Item: ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: remove, TestID: "delete"}}),
			core.Show{When: func() bool { return p.tab.Get() == tabKeys }, Then: func(cx *core.Scope) core.Node {
				return kit.New(ui.Button{Text: locales.AddKey(cx), Icon: lucide.Plus, OnPress: p.keys.add, TestID: "add-key"})
			}},
			core.Show{When: func() bool { return p.tab.Get() == tabRoutes }, Then: func(cx *core.Scope) core.Node {
				return kit.New(ui.Button{Text: locales.AddRoute(cx), Icon: lucide.Plus, OnPress: p.flows.add, TestID: "add-route"})
			}},
		},
		Body: core.Group{core.VStack(ui.FillRest,
			core.VStack(core.Style{Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}, FlexShrink: core.NoShrink}, kit.Strip(cx, ui.Tabs[tab]{Label: id, Value: p.tab.Get, OnChange: p.tab.Set, Options: []ui.Option[tab]{{Value: tabLogs, Label: locales.Logs(cx), TestID: "tab-logs"}, {Value: tabUsage, Label: locales.Analytics(cx), TestID: "tab-analytics"}, {Value: tabRoutes, Label: locales.Routes(cx), TestID: "tab-routes"}, {Value: tabKeys, Label: locales.Keys(cx), TestID: "tab-keys"}, {Value: tabEndpoints, Label: locales.Endpoints(cx), TestID: "tab-endpoints"}}, TestID: "tabs"})),
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch p.tab.Get() {
				case tabUsage:
					return p.history.view(cx)
				case tabRoutes:
					return p.flows.view(cx)
				case tabKeys:
					return p.keys.view(cx)
				case tabEndpoints:
					return p.endpoints(cx)
				}
				return p.logs(cx)
			})), p.keys.form(), p.confirm},
	}.Screen(cx)
}

func (p *gatewayPage) filterBar(cx *core.Scope) core.Node {
	typed := core.NewSignal(cx, "")
	// The API matches whole names only, so the filter offers the models of the logs seen so far, and what is typed when none of them has it in its name: an older log's.
	models := func() []ui.Option[string] {
		names := slices.Clone(p.models.Get())
		if chosen := p.model.Get(); chosen != "" && !slices.Contains(names, chosen) {
			names = append(names, chosen)
		}
		if text := strings.TrimSpace(typed.Get()); text != "" && !slices.ContainsFunc(names, func(name string) bool { return strings.Contains(strings.ToLower(name), strings.ToLower(text)) }) {
			names = append(names, text)
		}
		options := []ui.Option[string]{{Label: locales.AllModels(cx)}}
		for _, name := range names {
			options = append(options, ui.Option[string]{Value: name, Label: name})
		}
		return options
	}
	// On a phone the model's field has a line of its own.
	share := func(least core.Points) core.Style {
		return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(least), MinWidth: core.Pt(0), MaxWidth: core.Pt(170)}
	}
	question := func(value *core.Signal[answer], all, is, not, label, id string) core.Node {
		return ui.Select[answer]{Label: label, Value: value.Get, OnChange: value.Set, Style: share(104), TestID: id, Options: []ui.Option[answer]{{Value: either, Label: all}, {Value: yes, Label: is}, {Value: no, Label: not}}}
	}
	enter := func(s string) { p.search.Set(strings.TrimSpace(s)) }
	periods := func() []ui.Option[time.Duration] {
		const hour, day = time.Hour, 24 * time.Hour
		options := []ui.Option[time.Duration]{{Label: locales.AnyTime(cx)}, {Value: hour, Label: locales.LastHour(cx)}, {Value: day, Label: locales.LastDay(cx)}, {Value: 7 * day, Label: locales.LastWeek(cx)}, {Value: 30 * day, Label: locales.LastMonth(cx)}}
		if p.at.Get().workers {
			// A week is all it keeps.
			options = []ui.Option[time.Duration]{options[1], options[2], {Label: locales.LastWeek(cx)}}
		}
		return options
	}
	// can shows a filter only where the logs have the field it goes by.
	can := func(has func(LogFields) bool, filter core.Node) core.Node {
		return core.Show{When: func() bool { at := p.at.Get(); return !at.workers || has(at.fields) }, Then: func(*core.Scope) core.Node { return filter }}
	}
	return core.HStack(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		// Each search is a query of its own, so it waits for the whole text.
		ui.Input{Value: p.typed.Get, OnChange: func(s string) {
			p.typed.Set(s)
			if s == "" {
				enter(s)
			}
		}, OnSubmit: enter, OnBlur: func() { enter(p.typed.GetUntracked()) }, Placeholder: locales.SearchLogs(cx), Label: locales.SearchLogs(cx), Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch, NoAutoCorrect: true,
			AutoCapitalize: core.AutoCapitalizeNone, TestID: "log-search", Style: core.Style{FlexGrow: 2, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(200), MinWidth: core.Pt(0)}},
		ui.Select[time.Duration]{Label: locales.Period(cx), Value: p.period.Get, OnChange: p.period.Set, OptionsFunc: periods, Style: share(126), TestID: "period-filter"},
		can(func(f LogFields) bool { return f.Model.Key != "" }, ui.Select[string]{Label: locales.Model(cx), Value: p.model.Get, OnChange: p.model.Set, OptionsFunc: models, Searchable: true, SearchPlaceholder: locales.Model(cx), OnQueryChange: typed.Set, TestID: "model-filter",
			Style: core.Style{FlexGrow: 2, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(300), MinWidth: core.Pt(0)}}),
		can(func(f LogFields) bool { return f.Provider.Key != "" }, ui.Select[string]{Label: locales.Provider(cx), Value: p.provider.Get, OnChange: p.provider.Set, Style: share(126), TestID: "provider-filter", OptionsFunc: func() []ui.Option[string] {
			options := []ui.Option[string]{{Label: locales.AllProviders(cx)}}
			for _, provider := range p.providers(p.rows.Get()) {
				options = append(options, ui.Option[string]{Value: provider.Slug, Label: provider.Name})
			}
			return options
		}}),
		can(LogFields.Outcome, question(p.outcome, locales.AnyStatus(cx), locales.Succeeded(cx), locales.Failed(cx), locales.Status(cx), "status-filter")),
		can(func(f LogFields) bool { return f.Cached.Key != "" }, question(p.cached, locales.AnyCache(cx), locales.Cached(cx), locales.NotCached(cx), locales.Cache(cx), "cache-filter")),
	)
}

func (p *gatewayPage) logs(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return p.seen.Get() || p.filtered() }, Then: p.filterBar},
		core.Show{When: func() bool {
			list, _ := p.gateways.Get()
			at := p.at.Get()
			return p.seen.Get() && at.workers && at.fields.Gateway.Key == "" && len(list) > 1
		}, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.AllGateways(cx), TestID: "all-gateways", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}})}
		}},
		kit.Async[firstPage]{Resource: p.first, IsEmpty: func(first firstPage) bool { return len(first.Logs) == 0 && !p.seen.Get() && !p.filtered() }, Empty: core.Dynamic(p.empty), Then: func(cx *core.Scope, _ func() firstPage) core.Node {
			return core.VStack(ui.FillRest, p.table(cx),
				kit.Trouble(cx, p.failed.Get, p.more))
		}})
}

func (p *gatewayPage) table(cx *core.Scope) core.Node {
	return kit.Table[Log]{TestID: "log", Label: locales.Logs(cx), Rows: p.rows.Get, Key: func(l Log) string { return l.ID }, OnOpen: func(l Log) { p.nav.Push(route{gateway: p.gateway.GetUntracked(), log: l}) },
		// The end of the rows comes near again with every scroll, which is no reason to repeat what failed.
		OnLoadMore: func() {
			if p.failed.GetUntracked() == nil {
				p.more()
			}
		},
		Empty: core.Dynamic(p.empty),
		Columns: []kit.Column[Log]{
			{Title: locales.Model(cx), Flex: 1, Text: modelText},
			{Title: locales.Provider(cx), Width: 124, Text: func(l Log) string { return p.providerName(l.Provider) }},
			{Title: locales.Time(cx), Width: 132, Text: func(l Log) string {
				return kit.Date(cx, l.Time.Local(), "MMMdjms")
			}},
			{Title: locales.Tokens(cx), Width: 104, End: true, Wide: true, Text: func(l Log) string {
				if l.TokensIn == 0 && l.TokensOut == 0 {
					return ""
				}
				return locales.InOut(cx, kit.Count(cx, float64(l.TokensIn)), kit.Count(cx, float64(l.TokensOut)))
			}},
			{Title: locales.Cost(cx), Width: 76, End: true, Text: func(l Log) string { return costText(l.Cost) }},
			{Title: locales.Duration(cx), Width: 68, End: true, Wide: true, Text: func(l Log) string { return durationText(cx, l.Duration) }},
			{Title: locales.Status(cx), Width: 92, Trailing: true, Text: func(l Log) string { return statusText(cx, l) }, Cell: statusBadge},
		}}
}

// modelText names a request by its model, or by what it asked for where it has none.
func modelText(l Log) string { return cmp.Or(l.Model, l.Path, l.ID) }

// workersLogs explains where the logs of newer accounts are.
const workersLogs = "https://developers.cloudflare.com/ai-gateway/observability/logging/"

// empty is why there are no logs.
func (p *gatewayPage) empty(cx *core.Scope) core.Node {
	shown, _ := p.first.Get()
	switch {
	case shown.at.locked:
		return kit.Blank{Icon: lucide.Lock, Title: locales.LogsLocked(cx), TestID: "logs-locked", Action: core.VStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, MaxWidth: core.Pt(360)},
			core.Text{Content: locales.LogsLockedText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter})}, ui.Link{Text: locales.LearnMore(cx), Href: workersLogs, Style: core.Style{AlignSelf: core.AlignCenter}})}
	// Without its filters the list may still be the one of before, on its way out.
	case p.filtered() || shown.filtered:
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
	case !p.gateway.Get().CollectLogs:
		return kit.Blank{Icon: lucide.ScrollText, Title: locales.LogsOff(cx), TestID: "logs-off", Action: ui.Button{Text: locales.Settings(cx), Variant: ui.ButtonSecondary, OnPress: p.settings}}
	}
	return kit.Blank{Icon: lucide.ScrollText, Title: locales.NoLogs(cx), TestID: "no-logs"}
}

// endpoints are the addresses an app sends its requests to instead of a provider's.
func (p *gatewayPage) endpoints(cx *core.Scope) core.Node {
	id := p.gateway.GetUntracked().ID
	row := func(title, value, key string) core.Node {
		return ui.FormRow{Title: title, Detail: value, DetailStyle: ui.TypeCode, Control: kit.CopyButton(cx, title, func() string { return value }), TestID: "url-" + key}
	}
	var urls []core.Node
	if p.gateway.Get().Authentication {
		urls = append(urls, row(locales.TokenHeader(cx), AuthorizationHeader+": Bearer TOKEN", "token-header"))
	}
	urls = append(urls, row(locales.Compat(cx), p.client.CompatURL(id), "compat"))
	for _, provider := range p.providers(nil) {
		urls = append(urls, row(provider.Name, p.client.ProviderURL(id, provider.Slug), provider.Slug))
	}
	return kit.Scroll(
		ui.FormSection{Title: locales.RestApi(cx), Children: []core.Node{row(locales.BaseURL(cx), p.client.RESTURL(), "rest"), row(locales.GatewayHeader(cx), GatewayHeader+": "+id, "gateway-header")}},
		ui.FormSection{Title: locales.ProviderURLs(cx), Children: urls},
	)
}
