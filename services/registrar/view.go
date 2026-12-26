package registrar

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists the domains an account registered with Cloudflare, shows each one's registration, and looks for others. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the domain of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list when empty, a registered domain's, the search, or that of a name found there.
type route struct {
	domain Domain
	find   bool
	offer  string
}

// page is the view's state, which its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	domains *core.Resource[[]Domain]
	query   *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, "")}
	p.domains = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Domain, error) {
		return p.client.List(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.domains, func(d Domain) route { return route{domain: d} }), func(r route) kit.Item { return kit.Item{ID: r.domain.Name, Name: r.domain.Name} })
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.domain.Name != "":
			return newDetail(p, cx, r.domain).screen(cx)
		case r.offer != "":
			return newSale(p, cx, r.offer).screen(cx)
		case r.find:
			return newFinder(p, cx).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
}

func (p *page) back() { p.nav.Pop(1) }

// dashboard opens the account's registrations in Cloudflare's dashboard, which does what the API does not.
func (p *page) dashboard() {
	p.cx.OpenURL(kit.DashRegistrations.In(p.AccountID), nil)
}

func (p *page) list(cx *core.Scope) base.NavPage {
	find := func() core.Node {
		return ui.Button{Text: locales.Find(cx), Icon: lucide.Search, TestID: "find", OnPress: func() { p.nav.Push(route{find: true}) }}
	}
	body := kit.Async[[]Domain]{Resource: p.domains, IsEmpty: func(l []Domain) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.BadgeCheck, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Domain) core.Node {
			shown := func() []Domain {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(d Domain) bool { return !kit.Matches(q, d.Name) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Domain]{TestID: "domain", Label: locales.Title(cx), Rows: shown, Key: func(d Domain) string { return d.Name },
					OnOpen: func(d Domain) { p.nav.Push(route{domain: d}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Domain]{
						{Title: locales.Domain(cx), Flex: 3, Compare: kit.ByText(func(d Domain) string { return d.Name }), Text: func(d Domain) string { return d.Name }},
						{Title: locales.Expires(cx), Width: 120, Compare: kit.ByTime(func(d Domain) time.Time { return d.Expires }), Text: func(d Domain) string { return day(cx, d.Expires) }},
						{Title: locales.AutoRenew(cx), Width: 96, Wide: true, Text: func(d Domain) string { return kit.OnOff(cx, d.AutoRenew) }},
						{Title: locales.Status(cx), Width: 120, Trailing: true, Text: func(d Domain) string { text, _ := status(cx, d); return text }, Cell: badge},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "domains", Body: body, Actions: []core.Node{kit.Refresh(cx, p.domains.Loading, p.domains.Refetch), kit.DashboardMenu(cx, kit.DashRegistrations.In(p.AccountID)), find()}}.Screen(cx)
}

// day is t's date in the user's zone, empty for a time never set.
func day(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return kit.Date(cx, t.Local(), "yMMMd")
}

// renewal is how long before a domain expires Cloudflare first tries to renew it. One that is still to expire sooner has nothing left to wait for.
const renewal = 30 * 24 * time.Hour

// expiresSoon reports whether d is within the time in which Cloudflare renews.
func (d Domain) expiresSoon() bool { return !d.Expires.IsZero() && time.Until(d.Expires) < renewal }

// status is what a domain's badge says.
func status(cx *core.Scope, d Domain) (string, ui.BadgeVariant) {
	switch d.Status {
	case Active:
		if d.expiresSoon() {
			return locales.Soon(cx), ui.BadgeWarn
		}
		return locales.Active(cx), ui.BadgeSuccess
	case Registering:
		return locales.Registering(cx), ui.BadgeAccent
	case Transferring:
		return locales.Transferring(cx), ui.BadgeAccent
	case Expired:
		return locales.Expired(cx), ui.BadgeDanger
	case Suspended:
		return locales.Suspended(cx), ui.BadgeDanger
	case Redemption:
		return locales.Redemption(cx), ui.BadgeDanger
	case Deleting:
		return locales.Deleting(cx), ui.BadgeDanger
	}
	return string(d.Status), ui.BadgeNeutral
}

func badge(cx *core.Scope, domain func() Domain) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := status(cx, domain()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := status(cx, domain()); return v }, TestID: "status"}
}
