package zones

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SpeedTests is a zone's page of how fast its pages load, as Google Lighthouse measures them. It fills what holds it.
type SpeedTests struct {
	Session *session.Session
	ZoneID  string
	// ZoneName is where the pages to test are, and with AccountID leads to the zone in Cloudflare's dashboard: without a name there is no way there, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Back, when set, puts a back button before the title.
	Back func()
}

const (
	// While a test runs, the page looks for its result every lookEvery, and gives up after so many looks.
	lookEvery = 5 * time.Second
	looks     = 60
)

// speedPages is the page's state.
type speedPages struct {
	SpeedTests
	cx     *core.Scope
	client *Client
	// nav has a tested page for each page over the list, which is the one without an address.
	nav   *base.Nav[TestedPage]
	list  *core.Resource[[]TestedPage]
	quota *core.Resource[SpeedQuota]
	// The dialog's fields.
	open                   *core.Signal[bool]
	address, region, every *core.Signal[string]
}

// Render implements core.Node.
func (v SpeedTests) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		p := &speedPages{SpeedTests: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, TestedPage{}), open: core.NewSignal(cx, false), address: core.NewSignal(cx, ""), region: core.NewSignal(cx, ""), every: core.NewSignal(cx, "")}
		p.list = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]TestedPage, error) {
			return p.client.TestedPages(ctx, v.ZoneID)
		})
		p.quota = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (SpeedQuota, error) {
			return p.client.SpeedQuota(ctx, v.ZoneID)
		})
		lookAgain(cx, p.list, func(l []TestedPage) bool {
			return slices.ContainsFunc(l, func(t TestedPage) bool { return len(t.Tests) > 0 && t.Tests[0].Running() })
		})
		return core.View{Style: ui.FillRest, Children: []core.Node{
			p.nav.Stack(ui.FillRest, func(cx *core.Scope, t TestedPage, _ func() int) base.NavPage {
				if t.URL != "" {
					return newSpeedDetail(p, cx, t).screen(cx)
				}
				if v.Back != nil {
					kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
				}
				return p.screen(cx)
			}),
			p.form(cx),
		}}
	})
}

// lookAgain loads r again every little while as long as running holds for what it has.
func lookAgain[T any](cx *core.Scope, r *core.Resource[T], running func(T) bool) {
	left := looks
	cx.Effect(func() {
		v, ok := r.Get()
		if !ok || r.Loading() || r.Err() != nil {
			return
		}
		if !running(v) {
			left = looks
		} else if left > 0 {
			left--
			cx.AfterFunc(lookEvery, r.Refetch)
		}
	})
}

// spent reports whether the plan has no test left this month.
func (p *speedPages) spent() bool {
	q, ok := p.quota.Get()
	return ok && p.quota.Err() == nil && q.Tests <= 0
}

func (p *speedPages) screen(cx *core.Scope) base.NavPage {
	width := core.NewSignal(cx, core.Points(0))
	// The table stacks its rows below this width too, and then no title tells the two scores apart.
	narrow := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	score := func(device string, icon func() *core.SVG, of func(SpeedTest) SpeedReport) (text func(TestedPage) string, cell func(cx *core.Scope, row func() TestedPage) core.Node) {
		report := func(t TestedPage) SpeedReport {
			if len(t.Tests) == 0 {
				return SpeedReport{}
			}
			return of(t.Tests[0])
		}
		text = func(t TestedPage) string {
			text, _ := scoreOf(cx, report(t))
			if narrow.Get() {
				return device + " " + text
			}
			return text
		}
		return text, func(cx *core.Scope, row func() TestedPage) core.Node {
			return core.HStack(core.Style{Gap: 4, AlignItems: core.AlignCenter},
				core.Show{When: narrow.Get, Then: func(*core.Scope) core.Node {
					return core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: core.ColorTextMuted, FlexShrink: core.NoShrink}}
				}},
				scoreBadge("", func() (string, ui.BadgeVariant) { return scoreOf(cx, report(row())) }))
		}
	}
	mobile, mobileCell := score(locales.OnMobile(cx), lucide.Smartphone, func(t SpeedTest) SpeedReport { return t.Mobile })
	desktop, desktopCell := score(locales.OnDesktop(cx), lucide.Monitor, func(t SpeedTest) SpeedReport { return t.Desktop })
	body := core.VStack(ui.FillRest,
		core.Show{When: func() bool { _, ok := p.quota.Get(); return ok && p.quota.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return kit.Bar(core.Text{TestID: "quota", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
				q, _ := p.quota.Get()
				return locales.TestsLeft(cx, max(q.Tests, 0))
			}})
		}},
		kit.Async[[]TestedPage]{Resource: p.list, IsEmpty: func(l []TestedPage) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Gauge, Title: locales.NoTests(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() []TestedPage) core.Node {
			return kit.Table[TestedPage]{TestID: "tested", Label: locales.SpeedTests(cx), Rows: get, Key: TestedPage.key, OnOpen: func(t TestedPage) { p.nav.Push(t) }, Columns: []kit.Column[TestedPage]{
				{Title: locales.TestedPage(cx), Flex: 3, Compare: kit.ByText(func(t TestedPage) string { return t.URL }), Text: func(t TestedPage) string { return t.URL }},
				{Title: locales.TestRegion(cx), Flex: 2, Compare: kit.ByText(func(t TestedPage) string { return t.Region.Name }), Text: func(t TestedPage) string { return t.Region.Name }},
				{Title: locales.TestRepeat(cx), Width: 100, Wide: true, Text: func(t TestedPage) string { return repeatText(cx, t.Every) }},
				{Title: locales.TestTime(cx), Width: 130, Wide: true, Compare: kit.ByTime(TestedPage.tested), Text: func(t TestedPage) string {
					if len(t.Tests) == 0 {
						return ""
					}
					return kit.Ago(cx, t.Tests[0].Time)
				}},
				{Title: locales.OnMobile(cx), Width: 90, Trailing: true, Text: mobile, Cell: mobileCell},
				{Title: locales.OnDesktop(cx), Width: 90, Trailing: true, Text: desktop, Cell: desktopCell},
			}}
		}})
	body.OnLayout = func(b core.Bounds) { width.Set(b.Size.Width) }
	return kit.Page{Title: locales.SpeedTests(cx), TestID: "speedtests", Body: body, Actions: []core.Node{
		kit.Refresh(cx, p.list.Loading, func() { p.list.Refetch(); p.quota.Refetch() }), kit.DashboardMenu(cx, kit.DashSpeedTests.In(p.AccountID, p.ZoneName)),
		kit.New(ui.Button{Text: locales.TestPage(cx), Icon: lucide.Plus, TestID: "add", Disabled: p.spent, OnPress: func() {
			p.address.Set("")
			p.every.Set("")
			p.region.Set("")
			p.open.Set(true)
		}})}}.Screen(cx)
}

// tested is when the page was tested last, zero for never.
func (t TestedPage) tested() time.Time {
	if len(t.Tests) == 0 {
		return time.Time{}
	}
	return t.Tests[0].Time
}

// key tells a page from the same one tested elsewhere.
func (t TestedPage) key() string { return t.URL + "|" + t.Region.ID }

func repeatText(cx *core.Scope, every string) string {
	switch every {
	case SpeedDaily:
		return locales.EveryDay(cx)
	case SpeedWeekly:
		return locales.EveryWeek(cx)
	}
	return ""
}

// scoreOf is what a report came to, in the colours Lighthouse gives its scores.
func scoreOf(cx *core.Scope, r SpeedReport) (string, ui.BadgeVariant) {
	switch {
	case r.State == SpeedRunning:
		return locales.TestRunning(cx), ui.BadgeNeutral
	case r.State == SpeedFailed:
		return locales.TestFailed(cx), ui.BadgeDanger
	case r.State != SpeedComplete:
		return "—", ui.BadgeNeutral
	case r.Score >= 90:
		return kit.Count(cx, float64(r.Score)), ui.BadgeSuccess
	case r.Score >= 50:
		return kit.Count(cx, float64(r.Score)), ui.BadgeWarn
	}
	return kit.Count(cx, float64(r.Score)), ui.BadgeDanger
}

// scoreBadge is in a view of its own, which keeps it in the middle of its row.
func scoreBadge(id string, score func() (string, ui.BadgeVariant)) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { text, _ := score(); return text }, VariantFunc: func() ui.BadgeVariant { _, v := score(); return v }, TestID: id}}}
}

func (p *speedPages) form(cx *core.Scope) core.Node {
	full := core.Style{Width: core.Pct(100)}
	home := p.ZoneName
	if home == "" {
		home = "example.com"
	}
	outside := func() bool {
		_, host := SpeedAddress(p.address.Get())
		return host == "" || p.ZoneName != "" && host != p.ZoneName && !strings.HasSuffix(host, "."+p.ZoneName)
	}
	// The regions may come after the dialog opened.
	cx.Effect(func() {
		if q, _ := p.quota.Get(); p.open.Get() && p.region.Get() == "" && len(q.Regions) > 0 {
			p.region.Set(q.Regions[0].ID)
		}
	})
	var made TestedPage
	return kit.Form{Open: p.open, Title: locales.TestPage(cx), Action: locales.StartTest(cx), TestID: "speed-form", Reload: func() { p.list.Refetch(); p.quota.Refetch() },
		Fields: []core.Node{
			kit.Field{Label: locales.TestedPage(cx), Rule: locales.TestedPageRule(cx, home), Invalid: func() bool { return strings.TrimSpace(p.address.Get()) != "" && outside() },
				Control: ui.Input{Label: locales.TestedPage(cx), Value: p.address.Get, OnChange: p.address.Set, Placeholder: home + "/", AutoFocus: true, KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "speed-address"}},
			kit.Field{Label: locales.TestRegion(cx), Control: ui.Select[string]{Label: locales.TestRegion(cx), Value: p.region.Get, OnChange: p.region.Set, Style: full, TestID: "speed-region", OptionsFunc: func() []ui.Option[string] {
				q, _ := p.quota.Get()
				options := make([]ui.Option[string], len(q.Regions))
				for i, r := range q.Regions {
					options[i] = ui.Option[string]{Value: r.ID, Label: r.Name}
				}
				return options
			}}},
			kit.Field{Label: locales.TestRepeat(cx), Control: ui.Select[string]{Label: locales.TestRepeat(cx), Value: p.every.Get, OnChange: p.every.Set, Style: full, TestID: "speed-every", OptionsFunc: func() []ui.Option[string] {
				once := []ui.Option[string]{{Value: "", Label: locales.TestOnce(cx)}}
				if q, _ := p.quota.Get(); q.Schedules <= 0 {
					return once
				}
				return append(once, ui.Option[string]{Value: SpeedDaily, Label: locales.EveryDay(cx)}, ui.Option[string]{Value: SpeedWeekly, Label: locales.EveryWeek(cx)})
			}}},
		},
		Valid: func() bool { return !outside() && p.region.Get() != "" },
		Submit: func() func(ctx context.Context) error {
			address, _ := SpeedAddress(p.address.GetUntracked())
			region, every := p.region.GetUntracked(), p.every.GetUntracked()
			return func(ctx context.Context) (err error) {
				var t SpeedTest
				if every == "" {
					t, err = p.client.TestSpeed(ctx, p.ZoneID, address, region)
				} else {
					t, err = p.client.RepeatSpeedTest(ctx, p.ZoneID, address, region, every)
				}
				made = TestedPage{URL: address, Region: SpeedRegion{ID: region, Name: t.Region.Name}, Every: every, Tests: []SpeedTest{t}}
				return err
			}
		},
		Done: func() {
			p.list.Refetch()
			p.quota.Refetch()
			p.nav.Push(made)
		}}
}

// history is what a page's tests came to, with more if there are older ones.
type history struct {
	tests []SpeedTest
	more  bool
}

// speedDetail is a tested page's page.
type speedDetail struct {
	*speedPages
	cx   *core.Scope
	page TestedPage
	// pages is how many pages of tests are asked for, and shown the test whose result shows, the newest while empty.
	pages *core.Signal[int]
	shown *core.Signal[string]
	every *core.Signal[string]
	tests *core.Resource[history]
	task  *kit.Task
}

func newSpeedDetail(p *speedPages, cx *core.Scope, t TestedPage) *speedDetail {
	d := &speedDetail{speedPages: p, cx: cx, page: t, pages: core.NewSignal(cx, 1), shown: core.NewSignal(cx, ""), every: core.NewSignal(cx, t.Every), task: kit.NewTask(cx)}
	d.tests = core.NewResourceWithValue(cx, history{tests: t.Tests}, func() (int, bool) { return d.pages.Get(), true }, func(ctx context.Context, pages int, _ core.ResourceInfo) (h history, err error) {
		for number := 1; number <= pages; number++ {
			next, more, err := p.client.SpeedTests(ctx, p.ZoneID, t.URL, t.Region.ID, number)
			if err != nil {
				return history{}, err
			}
			// A test that began meanwhile moves the others on to the next page.
			next = slices.DeleteFunc(next, func(n SpeedTest) bool {
				return slices.ContainsFunc(h.tests, func(had SpeedTest) bool { return had.ID == n.ID })
			})
			h.tests, h.more = append(h.tests, next...), more
			if !more {
				break
			}
		}
		return h, nil
	})
	lookAgain(cx, d.tests, func(h history) bool { return len(h.tests) > 0 && h.tests[0].Running() })
	return d
}

// current is the test whose result shows.
func (d *speedDetail) current() SpeedTest {
	h, _ := d.tests.Get()
	if i := slices.IndexFunc(h.tests, func(t SpeedTest) bool { return t.ID == d.shown.Get() }); i >= 0 {
		return h.tests[i]
	}
	if len(h.tests) == 0 {
		return SpeedTest{}
	}
	return h.tests[0]
}

// run starts a test now, or has Cloudflare repeat it when every says how often.
func (d *speedDetail) run(every string) {
	d.task.Run(func(ctx context.Context) (err error) {
		if every == "" {
			_, err = d.client.TestSpeed(ctx, d.ZoneID, d.page.URL, d.page.Region.ID)
		} else {
			_, err = d.client.RepeatSpeedTest(ctx, d.ZoneID, d.page.URL, d.page.Region.ID, every)
		}
		return err
	}, func() {
		if every != "" {
			d.every.Set(every)
		}
		d.shown.Set("")
		d.tests.Refetch()
		d.list.Refetch()
		d.quota.Refetch()
	})
}

func (d *speedDetail) screen(cx *core.Scope) base.NavPage {
	repeat := func(every, text string) kit.Choice {
		return kit.Choice{When: func() bool { q, _ := d.quota.Get(); return d.every.Get() == "" && q.Schedules > 0 }, Item: ui.MenuItem{Text: text, Icon: lucide.CalendarClock, Disabled: d.task.Busy, TestID: "repeat-" + strings.ToLower(every), OnSelect: func() { d.run(every) }}}
	}
	menu := []kit.Choice{repeat(SpeedDaily, locales.RepeatDaily(cx)), repeat(SpeedWeekly, locales.RepeatWeekly(cx)),
		{When: func() bool { return d.every.Get() != "" }, Item: ui.MenuItem{Text: locales.RepeatStop(cx), Icon: lucide.CalendarX, Disabled: d.task.Busy, TestID: "repeat-stop", OnSelect: func() {
			d.task.Run(func(ctx context.Context) error {
				return d.client.StopSpeedTest(ctx, d.ZoneID, d.page.URL, d.page.Region.ID)
			}, func() {
				d.every.Set("")
				d.list.Refetch()
				d.quota.Refetch()
			})
		}}}, {When: func() bool { return d.ZoneName != "" }, Item: kit.InDashboard(cx, kit.DashSpeedTests.In(d.AccountID, d.ZoneName))}}
	again := kit.New(ui.Button{Text: locales.TestAgain(cx), Variant: ui.ButtonSecondary, TestID: "again", Busy: d.task.Busy, Disabled: func() bool { return d.spent() || d.current().Running() }, OnPress: func() { d.run("") }})
	return kit.Page{Title: d.page.URL, TestID: "speed-page", Back: func() { d.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, d.tests.Loading, d.tests.Refetch), kit.MoreWhile(locales.More(cx), menu...), again},
		Body: kit.Async[history]{Resource: d.tests, IsEmpty: func(h history) bool { return len(h.tests) == 0 }, Empty: kit.Blank{Icon: lucide.Gauge, Title: locales.NoTests(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() history) core.Node {
			return kit.Scroll(
				core.Dynamic(func(cx *core.Scope) core.Node { return d.result(cx, d.current()) }),
				d.trend(cx, get),
				d.history(cx, get))
		}}}.Screen(cx)
}

// result is what a test measured.
func (d *speedDetail) result(cx *core.Scope, t SpeedTest) core.Node {
	about := []string{kit.Time(cx, t.Time)}
	for _, more := range []string{d.page.Region.Name, repeatText(cx, d.every.Get())} {
		if more != "" {
			about = append(about, more)
		}
	}
	return core.Group{
		core.Text{Content: strings.Join(about, " · "), TestID: "about", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(0, 12)})},
		speedNumbers(cx, locales.OnMobile(cx), "mobile", t.Mobile), speedNumbers(cx, locales.OnDesktop(cx), "desktop", t.Desktop),
	}
}

// speedNumbers are a report's numbers, or why it has none.
func speedNumbers(cx *core.Scope, title, id string, r SpeedReport) core.Node {
	score := ui.FormRow{Title: locales.Score(cx), Control: scoreBadge(id+"-score", func() (string, ui.BadgeVariant) { return scoreOf(cx, r) })}
	if r.State == SpeedFailed {
		score.Detail = problemText(cx, r)
	}
	rows := []core.Node{score}
	if r.State == SpeedComplete {
		number := func(title, value string) {
			rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
		}
		took := func(title string, d time.Duration) {
			unit, n := "millisecond", float64(d.Round(time.Millisecond).Milliseconds())
			if d >= time.Second {
				unit, n = "second", d.Round(10*time.Millisecond).Seconds()
			}
			number(title, i18n.FormatUnit(cx.Env().Language(), n, unit, i18n.ShortWidth))
		}
		took(locales.LargestPaint(cx), r.LargestPaint)
		took(locales.BlockingTime(cx), r.Blocking)
		number(locales.LayoutShift(cx), i18n.FormatNumberWith(cx.Env().Language(), r.LayoutShift, i18n.NumberOptions{MaxFraction: 3}))
		took(locales.FirstPaint(cx), r.FirstPaint)
		took(locales.SpeedIndex(cx), r.VisualSpeed)
		took(locales.TimeToInteractive(cx), r.Interactive)
		took(locales.FirstByte(cx), r.FirstByte)
	}
	return ui.FormSection{Title: title, TestID: id, Children: rows}
}

func problemText(cx *core.Scope, r SpeedReport) string {
	switch r.Problem {
	case "NOT_REACHABLE":
		return locales.TestUnreachable(cx)
	case "DNS_FAILURE":
		return locales.TestNoName(cx)
	case "NOT_HTML":
		return locales.TestNotHtml(cx)
	case "LIGHTHOUSE_TIMEOUT":
		return locales.TestTooSlow(cx)
	}
	return r.Detail
}

// trend draws the scores of the tests that have one, the oldest first, once there are two to compare.
func (d *speedDetail) trend(cx *core.Scope, get func() history) core.Node {
	desktop := core.NewSignal(cx, false)
	scores := core.NewMemoFunc(cx, func() kit.Series {
		var s kit.Series
		for _, t := range slices.Backward(get().tests) {
			r := t.Mobile
			if desktop.Get() {
				r = t.Desktop
			}
			if r.State == SpeedComplete {
				s.Times, s.Values = append(s.Times, t.Time.UTC()), append(s.Values, float64(r.Score))
			}
		}
		return s
	}, nil)
	return core.Show{When: func() bool { return len(scores.Get().Values) > 1 || desktop.Get() }, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 8},
			core.HStack(core.Style{Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween},
				core.Text{Content: locales.ScoreTrend(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
				ui.Tabs[bool]{Size: ui.SizeSmall, Label: locales.ScoreTrend(cx), Value: desktop.Get, OnChange: desktop.Set, TestID: "trend-of", Options: []ui.Option[bool]{{Value: false, Label: locales.OnMobile(cx), TestID: "trend-mobile"}, {Value: true, Label: locales.OnDesktop(cx), TestID: "trend-desktop"}}}),
			kit.Chart(cx, kit.Metric{Title: func(cx *core.Scope) string { return locales.Score(cx) }, Text: kit.Count, Whole: true, Color: core.ColorAccent}, scores.Get))
	}}
}

// history are the tests, of which a pressed one shows its result above.
func (d *speedDetail) history(cx *core.Scope, get func() history) core.Node {
	return ui.FormSection{Title: locales.TestHistory(cx), TestID: "history", Children: []core.Node{
		core.Each(func() []SpeedTest { return get().tests }, func(t SpeedTest) string { return t.ID }, func(cx *core.Scope, item func() SpeedTest, _ func() int) core.Node {
			said := func(name string, r SpeedReport) string { text, _ := scoreOf(cx, r); return name + " " + text }
			return kit.Row(ui.FormRow{Title: kit.Time(cx, core.Untracked(cx, item).Time), TestID: "test-" + core.Untracked(cx, item).ID,
				DetailFunc: func() string {
					return said(locales.OnMobile(cx), item().Mobile) + " · " + said(locales.OnDesktop(cx), item().Desktop)
				},
				Checked: func() bool { return d.current().ID == item().ID },
				Control: core.Show{When: func() bool { return d.current().ID == item().ID }, Then: func(*core.Scope) core.Node {
					return core.Icon{SVGFunc: lucide.Check, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorAccent}}
				}},
				OnPress: func() { d.shown.Set(item().ID) }})
		}),
		core.Show{When: func() bool { return get().more }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.OlderTests(cx), Variant: ui.FormRowAccent, Disabled: d.tests.Loading, TestID: "older", OnPress: func() { d.pages.Set(d.pages.GetUntracked() + 1) }}
		}},
	}}
}
