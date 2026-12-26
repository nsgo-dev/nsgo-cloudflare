package aigateway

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// gatewayPage is a gateway's logs and URLs.
type gatewayPage struct {
	*overview
	cx      *core.Scope
	gateway *core.Signal[Gateway]
	urls    *core.Signal[bool]
	form    *editor
	confirm *kit.Confirm

	model, provider *core.Signal[string]
	outcome, cached *core.Signal[answer]
	first           *core.Resource[firstPage]
	// models are the ones seen in the gateway's logs, which its filter offers.
	models  *core.Signal[[]string]
	seen    *core.Signal[bool]
	rows    *core.Signal[[]Log]
	next    *core.Signal[int]
	loading *core.Signal[bool]
	failed  *core.Signal[error]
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
	provider, model string
	outcome, cached answer
}

// firstPage is the newest logs that match what was asked, of which filtered says whether it was less than all.
type firstPage struct {
	LogPage
	filtered bool
}

func (f filters) query(page int) LogQuery {
	return LogQuery{Provider: f.provider, Model: f.model, Success: f.outcome.query(), Cached: f.cached.query(), Page: page}
}

func newGatewayPage(cx *core.Scope, o *overview, g Gateway) *gatewayPage {
	p := &gatewayPage{overview: o, cx: cx, gateway: core.NewSignal(cx, g), urls: core.NewSignal(cx, false), confirm: kit.NewConfirm(cx), model: core.NewSignal(cx, ""), provider: core.NewSignal(cx, ""),
		outcome: core.NewSignal(cx, either), cached: core.NewSignal(cx, either), seen: core.NewSignal(cx, false), rows: core.NewSignalFunc[[]Log](cx, nil, nil), models: core.NewSignalFunc(cx, nil, slices.Equal[[]string]),
		next: core.NewSignal(cx, 0), loading: core.NewSignal(cx, false), failed: core.NewSignal[error](cx, nil)}
	p.form = newEditor(cx, o.client, func(g Gateway) {
		p.gateway.Set(g)
		kit.Notify(o.cx, locales.Saved(o.cx))
		o.gateways.Refetch()
	}, o.gateways.Refetch)
	p.first = core.NewResource(cx, func() (filters, bool) { return p.filters(), true }, func(ctx context.Context, f filters, _ core.ResourceInfo) (firstPage, error) {
		page, err := o.client.Logs(ctx, g.ID, f.query(1))
		return firstPage{page, f != filters{}}, err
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
		p.next.Set(first.Next)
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
	return filters{provider: p.provider.Get(), model: p.model.Get(), outcome: p.outcome.Get(), cached: p.cached.Get()}
}

func (p *gatewayPage) filtered() bool { return p.filters() != filters{} }

// more loads the next page of logs under the ones shown.
func (p *gatewayPage) more() {
	page := p.next.GetUntracked()
	if page == 0 {
		return
	}
	p.wanted = true
	if p.loading.GetUntracked() || core.Untracked(p.cx, p.first.Loading) {
		return
	}
	p.loading.Set(true)
	p.failed.Set(nil)
	generation, query := p.generation, core.Untracked(p.cx, p.filters).query(page)
	// The pages go on from the logs that are here: those that came since would push them out of reach.
	if rows := p.rows.GetUntracked(); len(rows) > 0 && !rows[0].Time.IsZero() {
		query.Until = rows[0].Time.Truncate(time.Second).Add(time.Second)
	}
	var ctx context.Context
	p.cx.Run(func() { ctx = p.cx.Context() })
	id := p.gateway.GetUntracked().ID
	go func() {
		answer, err := p.client.Logs(ctx, id, query)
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
			p.next.Set(answer.Next)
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

func (p *gatewayPage) page(cx *core.Scope, back func()) base.NavPage {
	menu := core.NewSignal(cx, false)
	id := p.gateway.GetUntracked().ID
	remove := func() {
		text := locales.DeleteText(cx)
		if p.gateway.GetUntracked().Default {
			text = locales.DeleteDefaultText(cx)
		}
		p.confirm.AskTyped(id, locales.DeleteTitle(cx), text, kit.DeleteLabel(cx), func(ctx context.Context) error { return p.client.Delete(ctx, id) }, func() {
			kit.Notify(p.overview.cx, locales.Deleted(p.overview.cx))
			p.gateways.Refetch()
			back()
		})
	}
	return kit.Page{Title: id, Back: back, TestID: "gateway-page",
		Actions: []core.Node{
			core.Show{When: func() bool { return !p.urls.Get() }, Then: func(cx *core.Scope) core.Node {
				return kit.Refresh(cx, func() bool { return p.first.Loading() || p.gateways.Loading() }, func() { p.first.Refetch(); p.gateways.Refetch() })
			}},
			ui.IconButton{Icon: lucide.Pencil, Label: locales.Edit(cx), OnPress: func() { p.form.edit(p.gateway.GetUntracked()) }, TestID: "edit"},
			kit.More(menu, locales.More(cx), kit.InDashboard(cx, kit.DashGateway.In(p.client.accountID, id)), ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: remove, TestID: "delete"}),
		},
		Body: core.Group{core.VStack(ui.FillRest,
			kit.Bar(ui.Tabs[bool]{Label: id, Value: p.urls.Get, OnChange: p.urls.Set, Options: []ui.Option[bool]{{Value: false, Label: locales.Logs(cx)}, {Value: true, Label: locales.Endpoints(cx)}}, TestID: "tabs"}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if p.urls.Get() {
					return p.endpoints(cx)
				}
				return p.logs(cx)
			})), p.form, p.confirm},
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
	return core.HStack(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		ui.Select[string]{Label: locales.Model(cx), Value: p.model.Get, OnChange: p.model.Set, OptionsFunc: models, Searchable: true, SearchPlaceholder: locales.Model(cx), OnQueryChange: typed.Set, TestID: "model-filter",
			Style: core.Style{FlexGrow: 2, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(300), MinWidth: core.Pt(0)}},
		ui.Select[string]{Label: locales.Provider(cx), Value: p.provider.Get, OnChange: p.provider.Set, Style: share(126), TestID: "provider-filter", OptionsFunc: func() []ui.Option[string] {
			options := []ui.Option[string]{{Label: locales.AllProviders(cx)}}
			for _, provider := range sortedProviders(p.rows.Get()) {
				options = append(options, ui.Option[string]{Value: provider.Slug, Label: provider.Name})
			}
			return options
		}},
		question(p.outcome, locales.AnyStatus(cx), locales.Succeeded(cx), locales.Failed(cx), locales.Status(cx), "status-filter"),
		question(p.cached, locales.AnyCache(cx), locales.Cached(cx), locales.NotCached(cx), locales.Cache(cx), "cache-filter"),
	)
}

func (p *gatewayPage) logs(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return p.seen.Get() || p.filtered() }, Then: p.filterBar},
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
			{Title: locales.Provider(cx), Width: 124, Text: func(l Log) string { return ProviderName(l.Provider) }},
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
	// Without its filters the list may still be the one of before, on its way out.
	case p.filtered() || shown.filtered:
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
	case !p.gateway.Get().CollectLogs:
		return kit.Blank{Icon: lucide.ScrollText, Title: locales.LogsOff(cx), TestID: "logs-off", Action: ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, OnPress: func() { p.form.edit(p.gateway.GetUntracked()) }}}
	case p.logsElsewhere():
		return kit.Blank{Icon: lucide.ScrollText, Title: locales.NoLogs(cx), TestID: "logs-elsewhere", Action: core.VStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, MaxWidth: core.Pt(360)},
			core.Text{Content: locales.LogsElsewhere(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter})}, ui.Link{Text: locales.LearnMore(cx), Href: workersLogs})}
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
	for _, provider := range sortedProviders(nil) {
		urls = append(urls, row(provider.Name, p.client.ProviderURL(id, provider.Slug), provider.Slug))
	}
	return kit.Scroll(
		ui.FormSection{Title: locales.RestApi(cx), Children: []core.Node{row(locales.BaseURL(cx), p.client.RESTURL(), "rest"), row(locales.GatewayHeader(cx), GatewayHeader+": "+id, "gateway-header")}},
		ui.FormSection{Title: locales.ProviderURLs(cx), Children: urls},
	)
}
