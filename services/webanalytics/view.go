package webanalytics

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Web Analytics sites, and shows each one's visitors, snippet and rules. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the site with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list with no site, else the site's own, which starts with its snippet when it was just made.
type route struct {
	site Site
	made bool
}

// page is the view's state: the list, and the dialogs its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	sites   *core.Resource[[]Site]
	query   *core.Signal[string]
	confirm *kit.Confirm

	// The dialog makes a site for the website zone, or for host when outside holds.
	open, outside, manual *core.Signal[bool]
	zone, host            *core.Signal[string]
	zones                 *core.Resource[[]Zone]
	// wanted turns true with the first dialog, so that a page that only shows never asks for the websites.
	wanted *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), outside: core.NewSignal(cx, false), manual: core.NewSignal(cx, false),
		zone: core.NewSignal(cx, ""), host: core.NewSignal(cx, ""), wanted: core.NewSignal(cx, false)}
	p.sites = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Site, error) {
		return client.List(ctx, v.AccountID)
	})
	p.zones = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, p.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Zone, error) {
		return client.Zones(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.sites, func(s Site) route { return route{site: s} }), func(r route) kit.Item { return kit.Item{ID: r.site.ID, Name: r.site.Name} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			if r.site.ID == "" {
				if v.Back != nil {
					kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
				}
				return p.list(cx)
			}
			return newDetail(p, cx, r).screen(cx)
		}),
		p.form(cx), p.confirm,
	}}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	body := kit.Async[[]Site]{Resource: p.sites, IsEmpty: func(l []Site) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Site) core.Node {
			shown := func() []Site {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(s Site) bool { return !kit.Matches(q, s.Name, s.ID) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Site]{TestID: "site", Label: locales.Title(cx), Rows: shown, Key: func(s Site) string { return s.ID },
					OnOpen: func(s Site) { p.nav.Push(route{site: s}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Site]{
						{Title: locales.Site(cx), Flex: 3, Compare: kit.ByText(func(s Site) string { return s.Name }), Text: func(s Site) string { return s.Name }},
						{Title: locales.Setup(cx), Flex: 2, Text: func(s Site) string { return setupText(cx, s.Setup) }},
						{Title: locales.Added(cx), Width: 120, Trailing: true, Compare: kit.ByTime(func(s Site) time.Time { return s.Created }), Text: func(s Site) string { return kit.Ago(cx, s.Created) }},
					}})
		}}
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.add})
	return kit.Page{Title: locales.Title(cx), TestID: "sites", Body: body, Actions: []core.Node{kit.Refresh(cx, p.sites.Loading, p.sites.Refetch), kit.DashboardMenu(cx, kit.DashWebAnalytics.In(p.AccountID)), add}}.Screen(cx)
}

func setupText(cx *core.Scope, s Setup) string {
	switch s {
	case Automatic:
		return locales.Automatic(cx)
	case Off:
		return locales.Off(cx)
	}
	return locales.Manual(cx)
}

// add opens the dialog that makes a site.
func (p *page) add() {
	p.outside.Set(false)
	p.manual.Set(false)
	p.zone.Set("")
	p.host.Set("")
	p.wanted.Set(true)
	p.open.Set(true)
}

func (p *page) form(cx *core.Scope) core.Node {
	choice := func(text string, value *core.Signal[bool], is bool, testID string) core.Node {
		return ui.Radio{Text: text, Checked: func() bool { return value.Get() == is }, OnChange: func(bool) { value.Set(is) }, TestID: testID}
	}
	radios := func(label string, choices ...core.Node) core.Node {
		return kit.Field{Label: label, Control: ui.RadioGroup{Label: label, Children: choices}}
	}
	host := func() string { return input.Host(p.host.Get()) }
	var made Site
	return kit.Form{Open: p.open, Title: locales.Add(cx), Action: locales.AddShort(cx), TestID: "site-form", Reload: p.sites.Refetch,
		Valid: func() bool {
			if p.outside.Get() {
				return strings.Contains(host(), ".") && !strings.ContainsAny(host(), " *,")
			}
			return p.zone.Get() != ""
		},
		Fields: []core.Node{
			radios(locales.Site(cx), choice(locales.OnCloudflare(cx), p.outside, false, "on-cloudflare"), choice(locales.Elsewhere(cx), p.outside, true, "elsewhere")),
			core.Show{When: p.outside.Get,
				Then: func(cx *core.Scope) core.Node {
					return kit.TextField(locales.Hostname(cx), p.host, ui.Input{Placeholder: "www.example.com", AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: "site-host"})
				},
				Else: func(cx *core.Scope) core.Node {
					return core.VStack(core.Style{Gap: 16, AlignItems: core.AlignStretch}, p.websites(cx),
						radios(locales.Setup(cx), choice(locales.AddsSnippet(cx), p.manual, false, "automatic"), choice(locales.OwnSnippet(cx), p.manual, true, "manual")))
				}},
		},
		Submit: func() func(ctx context.Context) error {
			n := NewSite{Host: core.Untracked(p.cx, host)}
			if !p.outside.GetUntracked() {
				n = NewSite{ZoneID: p.zone.GetUntracked(), Automatic: !p.manual.GetUntracked()}
			}
			return func(ctx context.Context) (err error) {
				made, err = p.client.Create(ctx, p.AccountID, n)
				return err
			}
		},
		Done: func() {
			p.sites.Refetch()
			p.nav.Push(route{site: made, made: true})
		}}
}

// websites is the field for one of the account's websites that has no site yet.
func (p *page) websites(cx *core.Scope) core.Node {
	options := func() []ui.Option[string] {
		zones, _ := p.zones.Get()
		sites, _ := p.sites.Get()
		var free []ui.Option[string]
		for _, z := range zones {
			if !slices.ContainsFunc(sites, func(s Site) bool { return s.ZoneID == z.ID }) {
				free = append(free, ui.Option[string]{Value: z.ID, Label: z.Name})
			}
		}
		return free
	}
	return core.VStack(core.Style{Gap: 6, AlignItems: core.AlignStretch},
		kit.Field{Label: locales.Website(cx), Control: ui.Select[string]{OptionsFunc: options, Value: p.zone.Get, OnChange: p.zone.Set, Label: locales.Website(cx), Searchable: true, SearchPlaceholder: locales.FilterWebsites(cx), Empty: locales.NoMatch(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "site-zone",
			Disabled: func() bool { return len(options()) == 0 },
			PlaceholderFunc: func() string {
				if _, ok := p.zones.Get(); !ok {
					return "…"
				}
				if len(options()) == 0 {
					return locales.NoWebsite(cx)
				}
				return locales.PickWebsite(cx)
			}}},
		kit.Trouble(cx, func() error {
			if p.zones.State() != core.ResourceErrored {
				return nil
			}
			return p.zones.Err()
		}, p.zones.Refetch))
}
