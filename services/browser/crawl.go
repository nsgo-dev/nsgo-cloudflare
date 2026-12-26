package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// job is what this device remembers of a crawl, which Cloudflare gives back by its ID alone.
type job struct {
	ID      string     `json:"id"`
	Address string     `json:"address"`
	Started time.Time  `json:"started"`
	State   CrawlState `json:"state"`
}

// maxJobs is how many crawls are remembered, and jobLife how long: one may take seven days, and Cloudflare keeps it for 14 more.
const (
	maxJobs = 50
	jobLife = 21 * 24 * time.Hour
)

func (p *page) jobsKey() string { return "nsgo-cloudflare crawls " + p.AccountID }

// recall reads the crawls that this device remembers.
func (p *page) recall() {
	text := core.Untracked(p.cx, func() string { t, _ := p.cx.Storage().GetItem(p.jobsKey()); return t })
	var all []job
	// What another version wrote is no reason to fail.
	_ = json.Unmarshal([]byte(text), &all)
	p.jobs.Set(slices.DeleteFunc(all, func(j job) bool { return j.ID == "" || time.Since(j.Started) > jobLife }))
}

func (p *page) remember(all []job) {
	all = all[:min(len(all), maxJobs)]
	p.jobs.Set(all)
	if data, err := json.Marshal(all); err == nil {
		// The list still shows where the storage is full.
		_ = p.cx.Storage().SetItem(p.jobsKey(), string(data))
	}
}

// addJob puts a crawl in front of the others. Its address is kept without what may be a secret in it.
func (p *page) addJob(j job) {
	if a, err := url.Parse(j.Address); err == nil {
		a.User, a.RawQuery, a.Fragment = nil, "", ""
		j.Address = a.String()
	}
	p.remember(append([]job{j}, slices.DeleteFunc(slices.Clone(p.jobs.GetUntracked()), func(o job) bool { return o.ID == j.ID })...))
}

// know puts a crawl that something else began among those of this device, if it is not there.
func (p *page) know(c Crawl) {
	if !slices.ContainsFunc(p.jobs.GetUntracked(), func(j job) bool { return j.ID == c.ID }) {
		// Cloudflare does not say when it began.
		p.addJob(job{ID: c.ID, Address: c.Address, Started: time.Now(), State: c.State})
	}
}

// settle notes how the crawls are that states tells of, and forgets those it has no state for. It tells of those that came to their end by themselves.
func (p *page) settle(states map[string]CrawlState) {
	var all []job
	for _, j := range p.jobs.GetUntracked() {
		state, ok := states[j.ID]
		if ok && state == "" {
			continue
		}
		if ok {
			if j.State == Running && state != Running && state != Cancelled {
				why := ""
				if state != Completed {
					why, _ = crawlText(p.cx, state)
				}
				kit.TellWork(p.cx, kit.Crawling, j.ID, cmp.Or(site(j.Address), j.ID), why, state != Completed)
			}
			j.State = state
		}
		all = append(all, j)
	}
	p.remember(all)
}

// check asks how the crawls are that were running.
func (p *page) check() {
	var ids []string
	for _, j := range p.jobs.GetUntracked() {
		if j.State == Running {
			ids = append(ids, j.ID)
		}
	}
	if len(ids) == 0 {
		p.checking.Reset()
		return
	}
	states := map[string]CrawlState{}
	p.checking.RunQuiet(func(ctx context.Context) error {
		for _, id := range ids {
			c, err := p.client.Crawl(ctx, p.AccountID, id)
			if session.KindOf(err) == session.KindNotFound {
				states[id] = ""
				continue
			} else if err != nil {
				return err
			}
			if c.State != "" {
				states[id] = c.State
			}
		}
		return nil
	}, func() { p.settle(states) })
}

func crawlBadge(cx *core.Scope, state func() CrawlState) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := crawlText(cx, state()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := crawlText(cx, state()); return v }, TestID: "state"}
}

func crawlText(cx *core.Scope, s CrawlState) (string, ui.BadgeVariant) {
	switch s {
	case Running:
		return locales.Running(cx), ui.BadgeAccent
	case Completed:
		return locales.Completed(cx), ui.BadgeSuccess
	case Errored:
		return locales.Failed(cx), ui.BadgeDanger
	case Cancelled:
		return locales.Cancelled(cx), ui.BadgeNeutral
	case TimedOut:
		return locales.TimedOut(cx), ui.BadgeWarn
	case OverLimit:
		return locales.OverLimit(cx), ui.BadgeWarn
	}
	return string(s), ui.BadgeNeutral
}

func (p *page) crawlList(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		kit.Table[job]{TestID: "crawl", Label: locales.Crawls(cx), Rows: p.jobs.Get, Key: func(j job) string { return j.ID }, OnOpen: func(j job) { p.push(route{crawl: j.ID}) },
			Empty: kit.Blank{Icon: lucide.Waypoints, Title: locales.NoCrawls(cx), TestID: "no-crawls"},
			Columns: []kit.Column[job]{
				{Title: locales.Address(cx), Flex: 3, Compare: kit.ByText(func(j job) string { return j.Address }), Text: func(j job) string { return j.Address }},
				{Title: locales.Started(cx), Width: 130, Compare: kit.ByTime(func(j job) time.Time { return j.Started }), Text: func(j job) string { return kit.Ago(cx, j.Started) }},
				{Title: locales.State(cx), Width: 130, Trailing: true, Text: func(j job) string { text, _ := crawlText(cx, j.State); return text }, Cell: func(cx *core.Scope, row func() job) core.Node {
					return crawlBadge(cx, func() CrawlState { return row().State })
				}},
			}},
		kit.Trouble(cx, p.checking.Err, p.check))
}

// pageCount is how many pages a crawl is to take, 0 for Cloudflare's own number.
func pageCount(text string) (n int, ok bool) {
	if text = strings.TrimSpace(text); text == "" {
		return 0, true
	}
	n, err := strconv.Atoi(text)
	return n, err == nil && n > 0 && n <= MaxPages
}

func (p *page) crawlForm(cx *core.Scope) core.Node {
	address, pages, format := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, AsMarkdown)
	scripts, subdomains := core.NewSignal(cx, true), core.NewSignal(cx, false)
	core.Watch(cx, p.starting.Get, func(open bool) {
		if open {
			address.Set("")
		}
	})
	limit := kit.TextField(locales.MostPages(cx), pages, ui.Input{Placeholder: "10", KeyboardType: core.KeyboardNumber, TestID: "crawl-pages", Invalid: func() bool { _, ok := pageCount(pages.Get()); return !ok }})
	limit.Rule = locales.MostPagesRule(cx, kit.Count(cx, MaxPages))
	var next job
	return kit.Form{Open: p.starting, Title: locales.CrawlSite(cx), Action: locales.Crawl(cx), TestID: "crawl-form",
		Fields: []core.Node{
			addressField(cx, address, "crawl-address"),
			limit,
			kit.Field{Label: locales.Output(cx), Control: ui.Tabs[Format]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Output(cx), Value: format.Get, OnChange: format.Set, TestID: "crawl-format", Options: []ui.Option[Format]{
				{Value: AsMarkdown, Label: "Markdown", TestID: "crawl-markdown"}, {Value: AsHTML, Label: "HTML", TestID: "crawl-html"}}}},
			ui.FormRow{Title: locales.RunScripts(cx), Control: ui.Switch{Label: locales.RunScripts(cx), Checked: scripts.Get, OnChange: scripts.Set, TestID: "crawl-scripts"}},
			ui.FormRow{Title: locales.Subdomains(cx), Control: ui.Switch{Label: locales.Subdomains(cx), Checked: subdomains.Get, OnChange: subdomains.Set, TestID: "crawl-subdomains"}},
		},
		Valid: func() bool { _, ok := pageCount(pages.Get()); return ok && webAddress(address.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			n, _ := pageCount(pages.GetUntracked())
			r := CrawlRequest{Address: webAddress(address.GetUntracked()), Pages: n, Format: format.GetUntracked(), Static: !scripts.GetUntracked(), Subdomains: subdomains.GetUntracked()}
			return func(ctx context.Context) error {
				id, err := p.client.StartCrawl(ctx, p.AccountID, r)
				next = job{ID: id, Address: r.Address, Started: time.Now(), State: Running}
				return err
			}
		},
		Done: func() {
			p.addJob(next)
			p.push(route{crawl: next.ID})
		}}
}

// findForm opens a crawl that something else began, by its ID.
func (p *page) findForm(cx *core.Scope) core.Node {
	id := core.NewSignal(cx, "")
	core.Watch(cx, p.finding.Get, func(bool) { id.Set("") })
	var found Crawl
	return kit.Form{Open: p.finding, Title: locales.FindCrawl(cx), Action: locales.Open(cx), Reads: true, TestID: "find-form",
		Fields: []core.Node{kit.TextField(locales.CrawlId(cx), id, ui.Input{AutoFocus: true, Style: ui.TypeCode, TestID: "find-id"})},
		Valid:  func() bool { return strings.TrimSpace(id.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			id := strings.TrimSpace(id.GetUntracked())
			return func(ctx context.Context) (err error) {
				found, err = p.client.Crawl(ctx, p.AccountID, id)
				return err
			}
		},
		Done: func() {
			p.know(found)
			p.push(route{crawl: found.ID})
		}}
}

// looksEvery is how long a page waits before it looks again at a crawl that goes on.
const looksEvery = 5 * time.Second

// awayEvery is how long the view waits before it asks again how the crawls are while nobody looks.
const awayEvery = time.Minute

// crawling is a crawl's page.
type crawling struct {
	*page
	cx    *core.Scope
	key   int
	id    string
	crawl *core.Resource[Crawl]
	// state is which of its pages show, "" for all.
	state *core.Signal[PageState]
	pages *core.Resource[CrawlPages]
	next  *kit.Task
	lists int
}

func newCrawling(p *page, cx *core.Scope, key int, id string) *crawling {
	c := &crawling{page: p, cx: cx, key: key, id: id, state: core.NewSignal(cx, PageState("")), next: kit.NewTask(cx)}
	c.crawl = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Crawl, error) {
		return p.client.Crawl(ctx, p.AccountID, id)
	})
	c.pages = core.NewResource(cx, func() (PageState, bool) { return c.state.Get(), true }, func(ctx context.Context, state PageState, _ core.ResourceInfo) (CrawlPages, error) {
		return p.client.CrawlPages(ctx, p.AccountID, id, state, "")
	})
	cx.Effect(func() {
		if c.pages.Loading() {
			c.lists++
			c.next.Stop()
			c.next.Reset()
		}
	})
	state := core.NewMemo(cx, func() CrawlState { now, _ := c.crawl.Get(); return now.State })
	core.Watch(cx, state.Get, func(now CrawlState) {
		if now != "" {
			p.settle(map[string]CrawlState{id: now})
		}
	})
	finished := core.NewMemo(cx, func() int { return c.now().Finished })
	var last Crawl
	cx.Effect(func() {
		now := Crawl{State: state.Get(), Finished: finished.Get()}
		if ended := last.State == Running && now.State != Running; ended || now.Finished > last.Finished && core.Untracked(cx, c.follows) {
			c.pages.Refetch()
		}
		last = now
	})
	// It gives up when a look fails, until the page is refreshed.
	task := kit.NewTask(cx)
	cx.Effect(func() {
		if c.crawl.Loading() {
			task.Reset()
		}
	})
	cx.Effect(func() {
		if now, ok := c.crawl.Get(); !ok || now.State != Running || c.crawl.Loading() || c.crawl.Err() != nil || task.Busy() || task.Err() != nil || cx.Env().Lifecycle() == core.LifecycleBackground {
			return
		}
		stop := cx.AfterFunc(looksEvery, func() {
			var now Crawl
			task.RunQuiet(func(ctx context.Context) (err error) {
				now, err = p.client.Crawl(ctx, p.AccountID, id)
				return err
			}, func() { kit.Settle(cx, c.crawl, now) })
		})
		cx.Cleanup(func() { stop() })
	})
	return c
}

// follows reports whether the pages that show may change while the crawl runs. A list that someone went on in stays as it is until the end, which would else jump back to its beginning.
func (c *crawling) follows() bool {
	l, ok := c.pages.Get()
	return ok && len(l.Pages) <= pagesAtOnce && (l.Next == "" || slices.ContainsFunc(l.Pages, func(g CrawledPage) bool { return g.State == PageQueued }))
}

func (c *crawling) now() Crawl {
	now, _ := c.crawl.Get()
	return now
}

// address is where the crawl began.
func (c *crawling) address() string {
	all := c.jobs.Get()
	if at := slices.IndexFunc(all, func(j job) bool { return j.ID == c.id }); at >= 0 && all[at].Address != "" {
		return all[at].Address
	}
	return c.now().Address
}

func (c *crawling) screen(cx *core.Scope) base.NavPage {
	running := func() bool { return c.now().State == Running }
	return kit.Page{TitleFunc: func() string { return site(c.address()) }, Back: func() { c.nav.Pop(1) }, TestID: "crawl-page",
		Body: kit.Async[Crawl]{Resource: c.crawl, Then: func(cx *core.Scope, get func() Crawl) core.Node { return c.body(cx, get) }},
		Actions: []core.Node{
			kit.Refresh(cx, func() bool { return c.crawl.Loading() || c.pages.Loading() }, func() {
				c.crawl.Refetch()
				c.pages.Refetch()
			}),
			kit.MoreWhile(locales.More(cx),
				kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{Text: locales.CopyId(cx), Icon: lucide.Copy, TestID: "copy-id", OnSelect: func() {
					cx.SetClipboard(c.id)
					kit.Notify(cx, locales.Copied(cx))
				}}},
				kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashBrowser.In(c.AccountID))},
				kit.Choice{When: running, Item: ui.MenuItem{Text: locales.CancelCrawl(cx), Icon: lucide.CircleStop, Variant: ui.MenuItemDanger, TestID: "cancel", OnSelect: c.cancel}},
				kit.Choice{When: func() bool { return !running() }, Item: ui.MenuItem{Text: locales.Forget(cx), Icon: lucide.X, TestID: "forget", OnSelect: c.forget}}),
		}}.Screen(cx)
}

func (c *crawling) cancel() {
	c.confirm.Ask(locales.CancelTitle(c.page.cx, site(core.Untracked(c.cx, c.address))), locales.CancelText(c.page.cx), locales.CancelCrawl(c.page.cx),
		func(ctx context.Context) error { return c.client.CancelCrawl(ctx, c.AccountID, c.id) }, func() {
			c.crawl.Refetch()
			c.pages.Refetch()
		})
}

// forget takes the crawl off this device's list. Cloudflare has no way to delete one.
func (c *crawling) forget() {
	c.remember(slices.DeleteFunc(slices.Clone(c.jobs.GetUntracked()), func(j job) bool { return j.ID == c.id }))
	c.drop(c.key)
}

func (c *crawling) body(cx *core.Scope, get func() Crawl) core.Node {
	share := func() float32 {
		if now := get(); now.Total > 0 {
			return float32(now.Finished) / float32(now.Total) * 100
		}
		return 0
	}
	states := []ui.Option[PageState]{{Value: "", Label: locales.AllPages(cx), TestID: "show-all"}}
	for _, s := range []PageState{PageCompleted, PageErrored, PageDisallowed, PageSkipped, PageQueued, PageCancelled} {
		text, _ := pageText(cx, s)
		states = append(states, ui.Option[PageState]{Value: s, Label: text, TestID: "show-" + string(s)})
	}
	return core.VStack(ui.FillRest,
		core.VStack(core.Style{Gap: 8, Padding: core.Symmetric(8, kit.Gutter), FlexShrink: core.NoShrink},
			core.Text{ContentFunc: c.address, MaxLines: 2, Selectable: core.SelectableOn, Style: ui.TypeLabel, TestID: "address"},
			core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
				crawlBadge(cx, func() CrawlState { return get().State }),
				core.Text{TestID: "about", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1)}), ContentFunc: func() string {
					now := get()
					used := length(cx, now.Used)
					if used != "" {
						used = locales.BrowserTime(cx, used)
					}
					return joined(locales.Progress(cx, now.Finished, now.Total), used)
				}}),
			core.Show{When: func() bool { return get().State == Running }, Then: func(cx *core.Scope) core.Node {
				return ui.Progress{Label: locales.Crawl(cx), Value: share, Indeterminate: func() bool { return get().Total == 0 }, TestID: "progress"}
			}}),
		kit.Bar(ui.Select[PageState]{Options: states, Value: c.state.Get, OnChange: c.state.Set, Label: locales.State(cx), Style: core.Style{Width: core.Pt(200)}, TestID: "show"}),
		kit.Async[CrawlPages]{Resource: c.pages, IsEmpty: func(l CrawlPages) bool { return len(l.Pages) == 0 }, Empty: kit.Blank{Icon: lucide.FileText, Title: locales.NoneSuch(cx), TestID: "none"},
			Then: func(cx *core.Scope, get func() CrawlPages) core.Node {
				return kit.Table[CrawledPage]{TestID: "page", Label: locales.Pages(cx), Rows: func() []CrawledPage { return get().Pages }, Key: func(g CrawledPage) string { return g.Address }, OnOpen: func(g CrawledPage) { c.push(route{page: &g}) }, OnLoadMore: c.loadMore,
					Columns: []kit.Column[CrawledPage]{
						{Title: locales.Page(cx), Flex: 3, Text: func(g CrawledPage) string {
							if g.Title != "" {
								return g.Title
							}
							return g.Address
						}},
						{Title: locales.Address(cx), Flex: 3, Text: func(g CrawledPage) string {
							if g.Title == "" {
								return ""
							}
							return g.Address
						}},
						{Title: locales.State(cx), Width: 130, Trailing: true, Text: func(g CrawledPage) string { text, _ := pageText(cx, g.State); return text }, Cell: func(cx *core.Scope, row func() CrawledPage) core.Node {
							return ui.Badge{TextFunc: func() string { text, _ := pageText(cx, row().State); return text }, VariantFunc: func() ui.BadgeVariant { _, v := pageText(cx, row().State); return v }}
						}},
					}}
			}},
		kit.Trouble(cx, c.next.Err, c.loadMore))
}

// loadMore adds the pages after the last ones.
func (c *crawling) loadMore() {
	now := core.Untracked(c.cx, func() CrawlPages { l, _ := c.pages.Get(); return l })
	if now.Next == "" || core.Untracked(c.cx, c.pages.Loading) {
		return
	}
	state, list := c.state.GetUntracked(), c.lists
	var next CrawlPages
	c.next.RunQuiet(func(ctx context.Context) (err error) {
		next, err = c.client.CrawlPages(ctx, c.AccountID, c.id, state, now.Next)
		return err
	}, func() {
		// A refresh or another state has begun a new list meanwhile.
		if c.lists != list {
			return
		}
		all := slices.Clone(now.Pages)
		for _, g := range next.Pages {
			if !slices.ContainsFunc(now.Pages, func(o CrawledPage) bool { return o.Address == g.Address }) {
				all = append(all, g)
			}
		}
		c.pages.Mutate(CrawlPages{Pages: all, Next: next.Next})
	})
}

func pageText(cx *core.Scope, s PageState) (string, ui.BadgeVariant) {
	switch s {
	case PageQueued:
		return locales.Queued(cx), ui.BadgeNeutral
	case PageCompleted:
		return locales.Completed(cx), ui.BadgeSuccess
	case PageErrored:
		return locales.Failed(cx), ui.BadgeDanger
	case PageDisallowed:
		return locales.Disallowed(cx), ui.BadgeWarn
	case PageSkipped:
		return locales.Skipped(cx), ui.BadgeNeutral
	case PageCancelled:
		return locales.Cancelled(cx), ui.BadgeNeutral
	}
	return string(s), ui.BadgeNeutral
}

// outcomeText is why a page is without a text, "" when that is not known.
func outcomeText(cx *core.Scope, outcome string) string {
	switch outcome {
	case "robots_disallowed":
		return locales.OutcomeRobots(cx)
	case "crawl_purpose_disallowed", "content_use_disallowed":
		return locales.OutcomeSignal(cx)
	case "connection_error":
		return locales.OutcomeConnection(cx)
	case "timeout":
		return locales.OutcomeTimeout(cx)
	case "browser_unavailable":
		return locales.OutcomeBrowser(cx)
	case "format_generation_error":
		return locales.OutcomeFormat(cx)
	case "unsupported_content_type":
		return locales.OutcomeType(cx)
	case "page_error":
		return locales.OutcomePage(cx)
	case "too_large":
		return locales.OutcomeLarge(cx)
	case "", "success", "unclassified_error":
		return ""
	}
	return outcome
}

// crawledPage shows what a crawl kept of a page.
func (p *page) crawledPage(cx *core.Scope, key int, g CrawledPage) base.NavPage {
	title := g.Title
	if title == "" {
		title = site(g.Address)
	}
	about := func() string {
		state, _ := pageText(cx, g.State)
		status := ""
		if g.Status > 0 {
			status = "HTTP " + strconv.Itoa(g.Status)
		}
		return joined(state, status, outcomeText(cx, g.Outcome))
	}
	var body core.Node = kit.Blank{Icon: lucide.FileText, Title: locales.NothingThere(cx), TestID: "nothing"}
	var actions []core.Node
	if g.Text != "" {
		body = textBox(cx, g.Text, string(g.Format), title)
		ext := ".md"
		if g.Format == AsHTML {
			ext = ".html"
		}
		actions = []core.Node{kit.CopyButton(cx, title, func() string { return g.Text }),
			ui.Button{Text: locales.Save(cx), Variant: ui.ButtonSecondary, TestID: "save", OnPress: func() { save(cx, title+ext, []byte(g.Text)) }}}
	}
	return kit.Page{Title: title, Back: func() { p.nav.Pop(1) }, TestID: "crawled-page", Body: core.VStack(ui.FillRest, head(g.Address, about), body), Actions: actions}.Screen(cx)
}
