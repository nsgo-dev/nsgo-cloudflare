package browser

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View opens web pages in Cloudflare's browsers and shows what they made of them, goes through whole sites, and lists an account's browser sessions. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the crawl with this ID, over the list of crawls. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const (
	tabSessions = "sessions"
	tabPages    = "pages"
	tabCrawls   = "crawls"
)

// route is a page over the first one; the zero route is that one. key tells the pages apart, and the others are what one shows.
type route struct {
	key   int
	run   *run
	crawl string
	page  *CrawledPage
}

// page is what the view's pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	keys   int
	tab    *core.Signal[string]

	// runs are the pages opened since the view was, the latest first.
	runs    *core.Signal[[]*run]
	opening *core.Signal[bool]

	// jobs are the crawls begun or opened on this device, the latest first.
	jobs     *core.Signal[[]job]
	checking *kit.Task
	starting *core.Signal[bool]
	finding  *core.Signal[bool]

	query    *core.Signal[string]
	sessions *core.Resource[SessionPage]
	more     *kit.Task
	// lists counts the times the sessions began anew.
	lists int
	// closing are the sessions asked to close, which takes them a moment.
	closing *core.Signal[[]string]

	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabSessions),
		runs: core.NewSignalFunc[[]*run](cx, nil, nil), opening: core.NewSignal(cx, false),
		jobs: core.NewSignalFunc[[]job](cx, nil, nil), checking: kit.NewTask(cx), starting: core.NewSignal(cx, false), finding: core.NewSignal(cx, false),
		query: core.NewSignal(cx, ""), more: kit.NewTask(cx), closing: core.NewSignalFunc[[]string](cx, nil, nil), confirm: kit.NewConfirm(cx)}
	p.recall()
	p.loadSessions(cx)
	kit.WhileAway(cx, awayEvery, p.check)
	at := kit.Arrive(cx, v.Item)
	// Cloudflare has no list of the crawls there are.
	at.Lists = nil
	sought := core.NewResource(cx, func() (string, bool) { return at.Item, at.Item != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (Crawl, error) {
		return p.client.Crawl(ctx, v.AccountID, id)
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		c, _ := sought.Get()
		return []route{{crawl: c.ID}}, !sought.Loading(), sought.Err()
	}, p.itemOf, func(r route) {
		c, _ := sought.Get()
		p.know(c)
		p.tab.Set(tabCrawls)
		p.push(r)
	})
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.run != nil:
			return p.runPage(cx, r.key, r.run)
		case r.page != nil:
			return p.crawledPage(cx, r.key, *r.page)
		case r.crawl != "":
			return newCrawling(p, cx, r.key, r.crawl).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.screen(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.runForm(cx), p.crawlForm(cx), p.findForm(cx), p.confirm}}
}

// itemOf is the crawl a page is of. The pages opened since the view was are nowhere else, and Cloudflare does not find a session by its ID.
func (p *page) itemOf(r route) kit.Item {
	if r.crawl == "" {
		return kit.Item{}
	}
	i := kit.Item{ID: r.crawl, Name: r.crawl}
	all := p.jobs.Get()
	if at := slices.IndexFunc(all, func(j job) bool { return j.ID == r.crawl }); at >= 0 && all[at].Address != "" {
		i.Name = site(all[at].Address)
	}
	return i
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

func (p *page) screen(cx *core.Scope) base.NavPage {
	tabs := kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabSessions, Label: locales.Sessions(cx), TestID: "tab-sessions"}, {Value: tabPages, Label: locales.Pages(cx), TestID: "tab-pages"}, {Value: tabCrawls, Label: locales.Crawls(cx), TestID: "tab-crawls"}}})
	core.Watch(cx, p.tab.Get, func(tab string) {
		if tab == tabCrawls {
			p.check()
		}
	})
	loading := func() bool {
		switch p.tab.Get() {
		case tabCrawls:
			return p.checking.Busy()
		case tabSessions:
			return p.sessions.Loading()
		}
		return false
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabCrawls:
			p.check()
		case tabSessions:
			// One that is still open after all can be closed again.
			p.closing.Set(nil)
			p.sessions.Refetch()
		}
	}
	body := core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabPages:
			return p.runList(cx)
		case tabCrawls:
			return p.crawlList(cx)
		}
		return p.sessionList(cx)
	})
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.tab.Get() == tabCrawls {
			return kit.New(ui.Button{Text: locales.CrawlSite(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.starting.Set(true) }})
		}
		return kit.New(ui.Button{Text: locales.OpenPage(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.opening.Set(true) }})
	})
	return kit.Page{Title: locales.Title(cx), TestID: "browser-page", Body: core.VStack(ui.FillRest, tabs, body),
		Actions: []core.Node{kit.Refresh(cx, loading, refresh),
			kit.MoreWhile(locales.More(cx),
				kit.Choice{When: func() bool { return p.tab.Get() == tabCrawls }, Item: ui.MenuItem{Text: locales.FindCrawl(cx), Icon: lucide.Search, TestID: "find", OnSelect: func() { p.finding.Set(true) }}},
				kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashBrowser.In(p.AccountID))}),
			add}}.Screen(cx)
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

// addressField is where a web address is typed.
func addressField(cx *core.Scope, address *core.Signal[string], id string) kit.Field {
	f := kit.TextField(locales.Address(cx), address, ui.Input{Placeholder: "https://example.com", AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: id, Invalid: func() bool { return strings.TrimSpace(address.Get()) != "" && webAddress(address.Get()) == "" }})
	f.Rule = locales.AddressRule(cx)
	return f
}

// site is the host of a web address, for the name of a page or file.
func site(address string) string {
	if a, err := url.Parse(address); err == nil && a.Host != "" {
		return a.Hostname()
	}
	return address
}

// maxShown is how much of a text shows. Saving gives all of it.
const maxShown = 256 << 10

// textBox shows a text in language, or how it begins.
func textBox(cx *core.Scope, text, language, label string) core.Node {
	all := len(text)
	if all > maxShown {
		text = text[:maxShown]
		// The end may fall inside a character.
		for i := 0; i < utf8.UTFMax && !utf8.ValidString(text); i++ {
			text = text[:len(text)-1]
		}
	}
	children := []core.Node{editor.Editor{DefaultValue: text, Language: language, ReadOnly: true, SoftWrap: true, NoActiveLine: true, ScrollBeyondLastLine: -1, Label: label, TestID: "text", Style: ui.FillRest}}
	if all > maxShown {
		children = append(children, core.Text{Content: locales.Beginning(cx, kit.Bytes(cx, maxShown)), TestID: "cut",
			Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(6, kit.Gutter), Background: ui.ColorInset})})
	}
	return core.VStack(ui.FillRest, children...)
}

// head is the line over a page's content: the address, and what else there is to say.
func head(address string, said func() string) core.Node {
	return core.VStack(core.Style{Gap: 2, Padding: core.Symmetric(8, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
		core.Text{Content: address, MaxLines: 2, Selectable: core.SelectableOn, Style: ui.TypeLabel, TestID: "address"},
		core.Text{ContentFunc: said, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "about"})
}

// joined is what there is to say of parts, on one line.
func joined(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// length is d as long as it is worth saying: tenths of a second at first, minutes later.
func length(cx *core.Scope, d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < 10*time.Second:
		return kit.Length(cx, max(d.Round(100*time.Millisecond), 100*time.Millisecond))
	case d < time.Minute:
		return kit.Length(cx, d.Round(time.Second))
	case d < time.Hour:
		return kit.Length(cx, d.Round(time.Minute))
	}
	return kit.Length(cx, d.Round(time.Hour))
}
