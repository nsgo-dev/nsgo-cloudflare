package urlscanner

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/urlscanner/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View scans web addresses with Cloudflare's URL Scanner and shows what each scan found. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the scan with this ID, over the list. One that is not there, or goes on still, says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page over the list; the zero route is the list. key tells the pages apart, scan is what one shows, and fetched has it show only what the page asked for.
type route struct {
	key     int
	scan    Scan
	fetched []Fetched
}

// page is what the view's pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	keys   int
	query  *core.Signal[string]
	scans  *core.Resource[[]Scan]
	// begun are the scans started here that the list does not have yet, the latest first.
	begun *core.Signal[[]Scan]

	scanning *core.Signal[bool]
	// address is what the form scans.
	address *core.Signal[string]
	finding *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), begun: core.NewSignalFunc[[]Scan](cx, nil, nil), scanning: core.NewSignal(cx, false), address: core.NewSignal(cx, ""), finding: core.NewSignal(cx, false)}
	p.scans = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Scan, error) {
		return p.client.Scans(ctx, v.AccountID)
	})
	at := kit.Arrive(cx, v.Item)
	// The list has the latest scans of these credentials, and not all there are.
	at.Lists = nil
	listed := kit.Listed(p.scans, func(s Scan) route { return route{scan: s} })
	lacks := core.NewMemo(cx, func() bool {
		all, known, _ := listed()
		return at.Item != "" && known && !slices.ContainsFunc(all, func(r route) bool { return r.scan.ID == at.Item })
	})
	sought := core.NewResource(cx, func() (string, bool) { return at.Item, lacks.Get() }, func(ctx context.Context, id string, _ core.ResourceInfo) (Scan, error) {
		r, err := p.client.Report(ctx, v.AccountID, id)
		if err == ErrUnfinished {
			return Scan{}, nil
		}
		return r.Scan, err
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		if !lacks.Get() {
			return listed()
		}
		s, _ := sought.Get()
		state := sought.State()
		return []route{{scan: s}}, state == core.ResourceReady || state == core.ResourceErrored, sought.Err()
	}, func(r route) kit.Item { return kit.Item{ID: r.scan.ID, Name: host(r.scan.Address)} }, p.push)
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.fetched != nil:
			return p.fetchedPage(cx, r)
		case r.scan.ID != "":
			return newDetail(p, cx, r.scan).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.screen(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.scanForm(cx), p.findForm(cx)}}
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// show opens the form on address, or empty.
func (p *page) show(address string) {
	p.cx.Batch(func() {
		p.address.Set(address)
		p.scanning.Set(true)
	})
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	all := func() []Scan {
		got, _ := p.scans.Get()
		return append(slices.DeleteFunc(slices.Clone(p.begun.Get()), func(s Scan) bool {
			return slices.ContainsFunc(got, func(o Scan) bool { return o.ID == s.ID })
		}), got...)
	}
	rows := func() []Scan {
		q := p.query.Get()
		return slices.DeleteFunc(all(), func(s Scan) bool { return !kit.Matches(q, s.Address, s.Final, s.ID) })
	}
	// verdict is a scan's in the list. One that goes on is not in Cloudflare's yet.
	verdict := func(s Scan) (string, ui.BadgeVariant) {
		if got, _ := p.scans.Get(); !slices.ContainsFunc(got, func(o Scan) bool { return o.ID == s.ID }) {
			return locales.Scanning(cx), ui.BadgeAccent
		}
		// A page that did not open asked for nothing, and nobody looked at it.
		if s.Requests == 0 && !s.Malicious {
			return locales.NoVerdict(cx), ui.BadgeNeutral
		}
		if !s.Malicious {
			// The list does not tell a site found harmless from one that nothing judged, as the report does.
			return locales.NotFlagged(cx), ui.BadgeNeutral
		}
		return verdictText(cx, true)
	}
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.query.Get() != "" {
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		}
		return kit.Blank{Icon: lucide.ScanSearch, Title: locales.None(cx), TestID: "empty"}
	})
	body := core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.Search(cx))),
		kit.Async[[]Scan]{Resource: p.scans, Then: func(cx *core.Scope, get func() []Scan) core.Node {
			return core.VStack(ui.FillRest,
				kit.Table[Scan]{TestID: "scan", Label: locales.Scans(cx), Rows: rows, Key: func(s Scan) string { return s.ID }, OnOpen: func(s Scan) { p.push(route{scan: s}) }, Empty: empty,
					Columns: []kit.Column[Scan]{
						{Title: locales.Address(cx), Flex: 4, Compare: kit.ByText(func(s Scan) string { return s.Address }), Text: func(s Scan) string { return s.Address }},
						{Title: locales.Scanned(cx), Width: 120, Compare: kit.ByTime(func(s Scan) time.Time { return s.Started }), Text: func(s Scan) string { return kit.Ago(cx, s.Started) }},
						{Title: locales.Visibility(cx), Width: 100, Text: func(s Scan) string { return visibilityText(cx, s.Public) }},
						{Title: locales.Verdict(cx), Width: 120, Trailing: true, Text: func(s Scan) string { text, _ := verdict(s); return text }, Cell: func(cx *core.Scope, row func() Scan) core.Node {
							return badge(func() (string, ui.BadgeVariant) { return verdict(row()) })
						}},
					}},
				core.Show{When: func() bool { return len(get()) == Most }, Then: func(cx *core.Scope) core.Node {
					return core.HStack(core.Style{MinHeight: core.Pt(36), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
						core.Text{Content: locales.Latest(cx, Most), TestID: "latest", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
				}})
		}})
	return kit.Page{Title: locales.Title(cx), TestID: "scanner-page", Body: body, Actions: []core.Node{
		kit.Refresh(cx, p.scans.Loading, p.scans.Refetch),
		kit.MoreWhile(locales.More(cx),
			kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{Text: locales.Find(cx), Icon: lucide.Search, TestID: "find", OnSelect: func() { p.finding.Set(true) }}},
			kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashInvestigate.In(p.AccountID))}),
		kit.New(ui.Button{Text: locales.ScanAddress(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.show("") }}),
	}}.Screen(cx)
}

func visibilityText(cx *core.Scope, public bool) string {
	if public {
		return locales.Public(cx)
	}
	return locales.Unlisted(cx)
}

func verdictText(cx *core.Scope, malicious bool) (string, ui.BadgeVariant) {
	if malicious {
		return locales.Malicious(cx), ui.BadgeDanger
	}
	return locales.NoThreats(cx), ui.BadgeNeutral
}

func badge(says func() (string, ui.BadgeVariant)) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := says(); return text }, VariantFunc: func() ui.BadgeVariant { _, v := says(); return v }, TestID: "verdict"}
}

// host is that of a web address, for the title of a page.
func host(address string) string {
	if a, err := url.Parse(address); err == nil && a.Host != "" {
		return a.Hostname()
	}
	return address
}

// webAddress is text as an address Cloudflare can open, over https where it names no scheme, or "" when it is none.
func webAddress(text string) string {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	a, err := url.Parse(text)
	if err != nil || a.Scheme != "http" && a.Scheme != "https" || a.Hostname() == "" || strings.ContainsAny(text, " \t\n") {
		return ""
	}
	return input.Address(a)
}

// scanForm scans an address. It begins unlisted each time, as nobody can take a public scan back.
func (p *page) scanForm(cx *core.Scope) core.Node {
	const unlisted, public = "unlisted", "public"
	visibility, screen := core.NewSignal(cx, unlisted), core.NewSignal(cx, Desktop)
	core.Watch(cx, p.scanning.Get, func(open bool) {
		if open {
			visibility.Set(unlisted)
		}
	})
	address := kit.TextField(locales.Address(cx), p.address, ui.Input{Placeholder: "https://example.com", AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: "scan-address", Invalid: func() bool { return strings.TrimSpace(p.address.Get()) != "" && webAddress(p.address.Get()) == "" }})
	address.Rule = locales.AddressRule(cx)
	var next Scan
	return kit.Form{Open: p.scanning, Title: locales.ScanAddress(cx), Action: locales.Scan(cx), TestID: "scan-form",
		Fields: []core.Node{
			address,
			kit.Field{Label: locales.Visibility(cx), Control: core.VStack(core.Style{Gap: 6},
				ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Visibility(cx), Value: visibility.Get, OnChange: visibility.Set, TestID: "scan-visibility", Options: []ui.Option[string]{
					{Value: unlisted, Label: locales.Unlisted(cx), TestID: "scan-unlisted"}, {Value: public, Label: locales.Public(cx), TestID: "scan-public"}}},
				core.Text{TestID: "visibility-means", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
					if visibility.Get() == public {
						return locales.PublicMeans(cx)
					}
					return locales.UnlistedMeans(cx)
				}})},
			kit.Field{Label: locales.Screen(cx), Control: ui.Tabs[Screen]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Screen(cx), Value: screen.Get, OnChange: screen.Set, TestID: "scan-screen", Options: []ui.Option[Screen]{
				{Value: Desktop, Label: locales.Desktop(cx), TestID: "scan-desktop"}, {Value: Tablet, Label: locales.Tablet(cx), TestID: "scan-tablet"}, {Value: Phone, Label: locales.Phone(cx), TestID: "scan-phone"}}}},
		},
		Valid: func() bool { return webAddress(p.address.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			r := Request{Address: webAddress(p.address.GetUntracked()), Public: visibility.GetUntracked() == public, Screen: screen.GetUntracked()}
			return func(ctx context.Context) error {
				id, err := p.client.Scan(ctx, p.AccountID, r)
				next = Scan{ID: id, Address: r.Address, Public: r.Public, Started: time.Now()}
				return err
			}
		},
		Done: func() {
			p.begun.Set(append([]Scan{next}, p.begun.GetUntracked()...))
			p.push(route{scan: next})
		},
		Reload: p.scans.Refetch}
}

// findForm opens a scan by its ID, such as an unlisted one that someone passed on.
func (p *page) findForm(cx *core.Scope) core.Node {
	id := core.NewSignal(cx, "")
	core.Watch(cx, p.finding.Get, func(bool) { id.Set("") })
	var found Report
	return kit.Form{Open: p.finding, Title: locales.Find(cx), Action: locales.Open(cx), Reads: true, TestID: "find-form",
		Fields: []core.Node{kit.TextField(locales.ScanId(cx), id, ui.Input{AutoFocus: true, Style: ui.TypeCode, TestID: "find-id"})},
		Valid:  func() bool { return strings.TrimSpace(id.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			id := strings.TrimSpace(id.GetUntracked())
			unfinished := locales.NotThere(cx)
			return func(ctx context.Context) (err error) {
				if found, err = p.client.Report(ctx, p.AccountID, id); err == ErrUnfinished {
					return notThere(unfinished)
				}
				return err
			}
		},
		Done: func() { p.push(route{scan: found.Scan}) }}
}

// notThere is ErrUnfinished in the user's language.
type notThere string

func (e notThere) Error() string { return string(e) }
