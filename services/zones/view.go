package zones

import (
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's websites and opens each on its own pages. It fills what holds it.
type View struct {
	Session *session.Session
	// AccountID is the account whose websites show and to which new ones are added.
	AccountID string
	// Item opens the website with this ID or domain, over the list, and Page the one of its Pages with that ID, over its overview. A website that is not there says so and leaves the list.
	Item, Page string
	// Pages are what a website opens beside its overview, Pages() when nil. A console appends those of other packages to Pages().
	Pages []Page
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// ZoneView is one website: its overview, which opens its pages. It fills what holds it.
type ZoneView struct {
	Session *session.Session
	ZoneID  string
	// Pages are what the overview opens, Pages() when nil.
	Pages []Page
	// Back, when set, puts a back button before the overview's title. It also runs once the website is deleted.
	Back func()
}

// Page is a page of a website, which its overview opens.
type Page struct {
	// ID is the page's own among Pages.
	ID string
	// Title is read again as the language changes.
	Title func(cx *core.Scope) string
	Icon  func() *core.SVG
	// View fills the page and draws its own header, whose back button runs back.
	View func(s *session.Session, zone Zone, back func()) core.Node
}

// Pages returns the pages this module has, in the order the overview shows them.
func Pages() []Page {
	return []Page{
		{ID: "dns", Title: func(*core.Scope) string { return "DNS" }, Icon: lucide.Network, View: func(s *session.Session, z Zone, back func()) core.Node {
			return dns.View{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Free: z.Plan == freePlan, Back: back}
		}},
		{ID: "caching", Title: func(cx *core.Scope) string { return locales.Caching(cx) }, Icon: lucide.DatabaseZap, View: func(s *session.Session, z Zone, back func()) core.Node {
			return Caching{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Back: back}
		}},
		{ID: "ssl", Title: func(cx *core.Scope) string { return locales.Ssl(cx) }, Icon: lucide.LockKeyhole, View: func(s *session.Session, z Zone, back func()) core.Node {
			return SSL{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, NoUploads: z.Plan == freePlan || z.Plan == proPlan, Back: back}
		}},
		{ID: "security", Title: func(cx *core.Scope) string { return locales.Security(cx) }, Icon: lucide.ShieldCheck, View: func(s *session.Session, z Zone, back func()) core.Node {
			return Security{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Back: back}
		}},
		{ID: "speed", Title: func(cx *core.Scope) string { return locales.Speed(cx) }, Icon: lucide.Zap, View: func(s *session.Session, z Zone, back func()) core.Node {
			return Speed{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Back: back}
		}},
		{ID: "speedtests", Title: func(cx *core.Scope) string { return locales.SpeedTests(cx) }, Icon: lucide.Gauge, View: func(s *session.Session, z Zone, back func()) core.Node {
			return SpeedTests{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Back: back}
		}},
		{ID: "health", Title: func(cx *core.Scope) string { return locales.HealthChecks(cx) }, Icon: lucide.HeartPulse, View: func(s *session.Session, z Zone, back func()) core.Node {
			return HealthChecks{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Free: z.Plan == freePlan, Back: back}
		}},
		{ID: "crawlers", Title: func(cx *core.Scope) string { return locales.AiCrawlers(cx) }, Icon: lucide.Bot, View: func(s *session.Session, z Zone, back func()) core.Node {
			return Crawlers{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Free: z.Plan == freePlan, Back: back}
		}},
	}
}

// What Zone.Plan holds on the plans that lack something the others have.
const (
	freePlan = "Free Website"
	proPlan  = "Pro Website"
)

// route is a page of the stack: the list without a zone, a zone's overview without a page.
type route struct {
	zone Zone
	page string
}

// scanPage is the page of a route that looks for the zone's DNS records at its present provider.
const scanPage = "dns/scan"

// site is what the pages of a stack share.
type site struct {
	session *session.Session
	client  *Client
	pages   []Page
	nav     *base.Nav[route]
	// changed runs after a zone changed, and gone after one is deleted, to leave its pages.
	changed, gone func()
}

// screen is the page of r, a zone's.
func (s *site) screen(cx *core.Scope, r route, back func()) base.NavPage {
	if r.page == scanPage {
		return kit.Embed(dns.View{Session: s.session, AccountID: r.zone.AccountID, ZoneID: r.zone.ID, ZoneName: r.zone.Name, Scan: true, Free: r.zone.Plan == freePlan, Back: back})
	}
	if r.page == plansPage {
		return s.plans(cx, r.zone, back)
	}
	for _, p := range s.pages {
		if p.ID == r.page {
			return kit.Embed(p.View(s.session, r.zone, back))
		}
	}
	return s.overview(cx, r.zone, back).Screen(cx)
}

// Render implements core.Node.
func (v ZoneView) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

func (v ZoneView) build(cx *core.Scope) core.Node {
	stackKey.Provide(cx, cx)
	s := &site{session: v.Session, client: NewClient(v.Session), pages: v.Pages, nav: base.NewNav(cx, route{zone: Zone{ID: v.ZoneID}}), changed: func() {}, gone: v.Back}
	if s.pages == nil {
		s.pages = Pages()
	}
	return s.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.page != "" {
			return s.screen(cx, r, func() { s.nav.Pop(1) })
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return s.screen(cx, r, nil)
	})
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

func (v View) build(cx *core.Scope) core.Node {
	stackKey.Provide(cx, cx)
	l := &list{accountID: v.AccountID, query: core.NewSignal(cx, ""), open: core.NewSignal(cx, false), name: core.NewSignal(cx, "")}
	l.site = &site{session: v.Session, client: NewClient(v.Session), pages: v.Pages, nav: base.NewNav(cx, route{})}
	if l.pages == nil {
		l.pages = Pages()
	}
	l.zones = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Zone, error) {
		return l.client.List(ctx, v.AccountID)
	})
	l.changed = l.zones.Refetch
	l.gone = l.nav.PopToRoot
	at := kit.Arrive(cx, v.Item, v.Page)
	kit.Follow(cx, at, l.nav, kit.Listed(l.zones, func(z Zone) route { return route{zone: z} }), func(r route) kit.Item {
		// Looking for the zone's records is part of its DNS page.
		page, _, _ := strings.Cut(r.page, "/")
		return kit.Item{ID: r.zone.ID, Name: r.zone.Name, Page: page}
	}, func(r route) {
		l.nav.Push(r)
		for _, p := range l.pages {
			if p.ID == at.Page {
				l.nav.Push(route{zone: r.zone, page: at.Page})
				break
			}
		}
	})
	return l.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.zone.ID == "" {
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return l.root(cx)
		}
		return l.screen(cx, r, func() { l.nav.Pop(1) })
	})
}

// list is the first page of View.
type list struct {
	*site
	accountID string
	zones     *core.Resource[[]Zone]
	query     *core.Signal[string]
	// The dialog that adds a website.
	open *core.Signal[bool]
	name *core.Signal[string]
}

func (l *list) root(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: func() { l.name.Set(""); l.open.Set(true) }, TestID: "add"})
	table := kit.Async[[]Zone]{Resource: l.zones, IsEmpty: func(z []Zone) bool { return len(z) == 0 },
		Empty: kit.Blank{Icon: lucide.Globe, Title: locales.None(cx), TestID: "empty"}, Then: l.table}
	return kit.Page{Title: locales.Title(cx), TestID: "zones", Body: core.Group{table, l.form(cx)},
		Actions: []core.Node{kit.Refresh(cx, l.zones.Loading, l.zones.Refetch), kit.DashboardMenu(cx, kit.DashZones.In(l.accountID), l.export(cx)), add}}.Screen(cx)
}

// shown are the websites that match the filter.
func (l *list) shown() []Zone {
	zones, _ := l.zones.Get()
	return kit.Filter(zones, l.query.Get(), func(m kit.Matcher, z Zone) bool { return m.MatchOne(z.Name) })
}

// export saves them.
func (l *list) export(cx *core.Scope) core.Node {
	return kit.ExportItem(cx, "websites", l.zones, []string{"name", "status", "paused", "plan", "type", "name_servers", "created", "activated", "id"}, l.shown, func(z Zone) []string {
		return []string{z.Name, z.Status, strconv.FormatBool(z.Paused), z.Plan, z.Type, strings.Join(z.NameServers, " "), sheet.Time(z.Created), sheet.Time(z.Activated), z.ID}
	})
}

func (l *list) table(cx *core.Scope, _ func() []Zone) core.Node {
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, l.query, locales.Filter(cx))),
		kit.Table[Zone]{TestID: "zone", Label: locales.Title(cx), Rows: l.shown, Key: func(z Zone) string { return z.ID },
			OnOpen: func(z Zone) { l.nav.Push(route{zone: z}) },
			Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Zone]{
				{Title: locales.Domain(cx), Flex: 3, Compare: kit.ByText(func(z Zone) string { return z.Name }), Text: func(z Zone) string { return z.Name }},
				{Title: locales.Plan(cx), Flex: 1, Compare: kit.ByText(plan), Text: plan},
				{Title: locales.Status(cx), Width: 110, Trailing: true, Text: func(z Zone) string { text, _ := status(cx, z); return text }, Cell: zoneBadge},
			}},
	)
}

// form adds a website, then opens it: its overview asks for the name servers it was given.
func (l *list) form(cx *core.Scope) core.Node {
	var made Zone
	return kit.Form{Open: l.open, Title: locales.Add(cx), Action: locales.AddShort(cx), TestID: "zone-form",
		Reload: l.changed,
		Valid:  func() bool { return strings.Contains(domainOf(l.name.Get()), ".") },
		Submit: func() func(ctx context.Context) error {
			name := domainOf(l.name.GetUntracked())
			return func(ctx context.Context) (err error) {
				made, err = l.client.Create(ctx, l.accountID, name)
				return err
			}
		},
		Done: func() {
			l.changed()
			l.nav.Push(route{zone: made})
		},
		Fields: []core.Node{kit.TextField(locales.Domain(cx), l.name, ui.Input{Placeholder: "example.com", AutoFocus: true, TestID: "zone-name"})}}
}

// domainOf is the domain in text, which may be an address copied from a browser.
func domainOf(text string) string {
	return strings.Trim(input.Host(text), ".")
}

// plan is the plan's name without the word every one ends in.
func plan(z Zone) string { return strings.TrimSuffix(z.Plan, " Website") }

// status is what a zone's badge says.
func status(cx *core.Scope, z Zone) (string, ui.BadgeVariant) {
	switch {
	case z.Status == StatusMoved:
		return locales.Moved(cx), ui.BadgeDanger
	case z.Paused:
		return locales.Paused(cx), ui.BadgeWarn
	case z.Status == StatusActive:
		return locales.Active(cx), ui.BadgeSuccess
	case z.Status == StatusPending, z.Status == StatusInitializing:
		return locales.Pending(cx), ui.BadgeAccent
	}
	return z.Status, ui.BadgeNeutral
}

func zoneBadge(cx *core.Scope, zone func() Zone) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := status(cx, zone()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := status(cx, zone()); return v }, TestID: "status"}
}
