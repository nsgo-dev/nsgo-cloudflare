package aigateway

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's gateways and opens each on its logs, its numbers, its provider keys and its URLs. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the gateway with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list of gateways, one of them, one of its logs, or its settings, with whether its logs are in Workers Logs; a dynamic route within a gateway, a version of one, or what writes one; or the account's own providers.
type route struct {
	gateway             Gateway
	log                 Log
	settings, elsewhere bool
	dynamic             *DynamicRoute
	version             *versionOf
	writing             *draftOf
	customs             bool
}

// of reports whether r is a page of the dynamic route with that ID.
func (r route) of(id string) bool {
	return r.dynamic != nil && r.dynamic.ID == id || r.version != nil && r.version.route.ID == id || r.writing != nil && r.writing.id == id
}

// overview is the list of gateways, which the other pages keep up to date.
type overview struct {
	cx       *core.Scope
	client   *Client
	gateways *core.Resource[[]Gateway]
	nav      *base.Nav[route]
	// customs are the account's own providers, read once a page wants them.
	customs     *core.Resource[[]CustomProvider]
	wantCustoms *core.Signal[bool]
	// routed counts the changes of dynamic routes, each of which loads them again.
	routed *core.Signal[int]
}

func (v View) build(cx *core.Scope) core.Node {
	o := &overview{cx: cx, client: NewClient(v.Session, v.AccountID), nav: base.NewNav(cx, route{}), wantCustoms: core.NewSignal(cx, false), routed: core.NewSignal(cx, 0)}
	o.gateways = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Gateway, error) {
		return o.client.Gateways(ctx)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), o.nav, kit.Listed(o.gateways, func(g Gateway) route { return route{gateway: g} }), func(r route) kit.Item { return kit.Item{ID: r.gateway.ID, Name: r.gateway.ID} })
	o.customs = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, o.wantCustoms.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]CustomProvider, error) {
		return o.client.CustomProviders(ctx)
	})
	return o.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		back := func() { o.nav.Pop(1) }
		switch {
		case r.log.ID != "" || r.log.Event != nil:
			return newLogPage(cx, o.client, r.gateway.ID, r.log).page(cx, back)
		case r.settings:
			return newSettingsPage(cx, o, r.gateway, r.elsewhere).page(cx)
		case r.writing != nil:
			return newFlowForm(cx, o, r.writing).page(cx)
		case r.version != nil:
			return o.versionPage(cx, r.version, back)
		case r.dynamic != nil:
			return newFlowPage(cx, o, r.gateway.ID, *r.dynamic).page(cx, back)
		case r.customs:
			return newCustomsPage(cx, o).page(cx, back)
		case r.gateway.ID != "":
			return newGatewayPage(cx, o, r.gateway).page(cx, back)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return o.page(cx)
	})
}

func (o *overview) page(cx *core.Scope) base.NavPage {
	form := newEditor(cx, o.client, func(g Gateway) {
		kit.Notify(o.cx, locales.Added(o.cx))
		o.gateways.Refetch()
		o.nav.Push(route{gateway: g})
	}, o.gateways.Refetch)
	add := func(id string) core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: form.create, TestID: id})
	}
	return kit.Page{Title: locales.Title(cx), TestID: "aigateway", Actions: []core.Node{kit.Refresh(cx, o.gateways.Loading, o.gateways.Refetch), kit.More(core.NewSignal(cx, false), locales.More(cx), ui.MenuItem{Text: locales.CustomProviders(cx), Icon: lucide.Plug, TestID: "custom-providers", OnSelect: func() { o.nav.Push(route{customs: true}) }}, kit.InDashboard(cx, kit.DashAIGateway.In(o.client.accountID))), add("add")},
		Body: core.Group{kit.Async[[]Gateway]{Resource: o.gateways, IsEmpty: func(l []Gateway) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Waypoints, Title: locales.None(cx), TestID: "empty"}, Then: o.table}, form},
	}.Screen(cx)
}

func (o *overview) table(cx *core.Scope, get func() []Gateway) core.Node {
	return kit.Table[Gateway]{TestID: "gateway", Label: locales.Title(cx), Rows: get, Key: func(g Gateway) string { return g.ID }, OnOpen: func(g Gateway) { o.nav.Push(route{gateway: g}) },
		Columns: []kit.Column[Gateway]{
			{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(g Gateway) string { return g.ID }), Text: func(g Gateway) string { return g.ID }},
			{Title: locales.Logs(cx), Width: 72, Wide: true, Text: func(g Gateway) string { return onOff(cx, g.CollectLogs) }},
			{Title: locales.Cache(cx), Width: 88, Wide: true, Text: func(g Gateway) string { return cacheText(cx, g.CacheTTL) }},
			{Title: locales.RateLimit(cx), Width: 180, Wide: true, Text: func(g Gateway) string { return rateText(cx, g.Settings) }},
			{Title: locales.Changed(cx), Width: 96, Compare: kit.ByTime(func(g Gateway) time.Time { return g.Modified }), Text: func(g Gateway) string { return kit.Ago(cx, g.Modified) }},
			{Title: locales.Access(cx), Width: 130, Trailing: true, Text: func(g Gateway) string { return accessText(cx, g) }, Cell: func(cx *core.Scope, row func() Gateway) core.Node {
				return ui.Badge{TextFunc: func() string { return accessText(cx, row()) }, VariantFunc: func() ui.BadgeVariant {
					if row().Authentication {
						return ui.BadgeNeutral
					}
					return ui.BadgeWarn
				}}
			}},
		}}
}

// accessText is who may send requests through g.
func accessText(cx *core.Scope, g Gateway) string {
	if g.Authentication {
		return locales.TokenRequired(cx)
	}
	return locales.OpenToAll(cx)
}

func onOff(cx *core.Scope, on bool) string {
	if on {
		return locales.On(cx)
	}
	return locales.Off(cx)
}

// span writes a number of seconds in the largest unit that has it whole: "5 min".
func span(cx *core.Scope, seconds int, w i18n.Width) string {
	unit := "second"
	for _, u := range []struct {
		size int
		name string
	}{{60, "minute"}, {60, "hour"}, {24, "day"}} {
		if seconds%u.size != 0 {
			break
		}
		seconds, unit = seconds/u.size, u.name
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(seconds), unit, w)
}

func cacheText(cx *core.Scope, ttl int) string {
	if ttl <= 0 {
		return locales.Off(cx)
	}
	return span(cx, ttl, i18n.ShortWidth)
}

func intervalText(cx *core.Scope, seconds int) string {
	switch seconds {
	case 60:
		return locales.PerMinute(cx)
	case 60 * 60:
		return locales.PerHour(cx)
	case 24 * 60 * 60:
		return locales.PerDay(cx)
	}
	return locales.PerSpan(cx, span(cx, seconds, i18n.ShortWidth))
}

func rateText(cx *core.Scope, s Settings) string {
	if s.RateLimit <= 0 || s.RateInterval <= 0 {
		return locales.Off(cx)
	}
	return locales.Rate(cx, kit.Count(cx, float64(s.RateLimit)), intervalText(cx, s.RateInterval))
}

// costText writes dollars with the digits a request's small cost needs, and nothing for none.
func costText(cost float64) string {
	const least = 0.000001
	switch {
	case cost <= 0:
		return ""
	case cost < least:
		return "<$0.000001"
	case cost >= 1:
		return "$" + strconv.FormatFloat(cost, 'f', 2, 64)
	}
	return "$" + strings.TrimRight(strconv.FormatFloat(cost, 'f', 6, 64), "0")
}

func durationText(cx *core.Scope, d time.Duration) string {
	if d < time.Second {
		return i18n.FormatUnit(cx.Env().Language(), float64(d.Milliseconds()), "millisecond", i18n.ShortWidth)
	}
	return i18n.FormatUnit(cx.Env().Language(), math.Round(d.Seconds()*10)/10, "second", i18n.ShortWidth)
}

// statusBadge is how a request ended.
func statusBadge(cx *core.Scope, log func() Log) core.Node {
	return ui.Badge{TextFunc: func() string { return statusText(cx, log()) }, VariantFunc: func() ui.BadgeVariant {
		switch l := log(); {
		case !l.Success:
			return ui.BadgeDanger
		case l.Cached:
			return ui.BadgeAccent
		}
		return ui.BadgeSuccess
	}, TestID: "status"}
}

func statusText(cx *core.Scope, l Log) string {
	switch {
	case !l.Success && l.Status > 0:
		return strconv.Itoa(l.Status)
	case !l.Success:
		return locales.Failed(cx)
	case l.Cached:
		return locales.Cached(cx)
	}
	return locales.Succeeded(cx)
}
