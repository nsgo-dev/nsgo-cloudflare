package firewall

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows a zone's custom rules, IP access rules, rate limiting rules, managed rules, bot settings, security.txt, security events and the scripts its pages load, and edits all but the last two. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName stands in the examples of an empty expression.
	ZoneName string
	// AccountID is for the way to Cloudflare's dashboard, which asks for the account without it.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page.
const (
	tabRules   = "rules"
	tabAccess  = "access"
	tabLimits  = "limits"
	tabManaged = "managed"
	tabBots    = "bots"
	tabEvents  = "events"
)

// The pages the first one's menu leads to.
const (
	pageScripts     = "client-scripts"
	pageSecurityTxt = "security-txt"
)

// route is a page of the stack: the tabs, one the menu leads to, or the form of a rule of phase, which has no ID when it is new. In the phase ManagedRules it is one of Cloudflare's sets, or an exception to them.
type route struct {
	page      string
	phase     string
	rule      Rule
	set       *ManagedSet
	exception *Exception
}

// page is the view's state. Each tab loads as it is first shown.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	tab    *core.Signal[string]
	seen   *core.Signal[string]
	custom *ruleList
	limits *ruleList
	// allowance is what the plan lets the rate limiting rules have.
	allowance *core.Resource[Allowance]
	access    *accessTab
	managed   *managedTab
	bots      *botsTab
	events    *eventsTab
	task      *kit.Task
	confirm   *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabRules), seen: core.NewSignal(cx, tabRules), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.custom = newRuleList(p, customPhase, nil)
	p.limits = newRuleList(p, RateLimiting, p.when(tabLimits))
	p.allowance = core.NewResource(cx, p.when(tabLimits), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Allowance, error) {
		return p.client.Allowance(ctx, v.ZoneID)
	})
	p.access = newAccessTab(p)
	p.managed = newManagedTab(p)
	p.bots = newBotsTab(p)
	p.events = newEventsTab(p)
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch r.page {
			case pageScripts:
				return p.scriptsScreen(cx)
			case pageSecurityTxt:
				return newSecurityTxtPage(p, cx).screen(cx)
			}
			switch r.phase {
			case customPhase:
				return newRulePage(p.custom, cx, r.rule).screen(cx)
			case RateLimiting:
				return newRulePage(p.limits, cx, r.rule).screen(cx)
			case ManagedRules:
				if r.set != nil {
					return newSetPage(p.managed, cx, *r.set).screen(cx)
				}
				return newExceptionPage(p.managed, cx, r.exception).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.confirm,
	}}
}

// when is the source of what a tab loads: nothing until it is shown. Through a memo, as another tab's first showing would load this one again.
func (p *page) when(tab string) func() (struct{}, bool) {
	seen := core.NewMemo(p.cx, func() bool { return strings.Contains(p.seen.Get(), tab) })
	return func() (struct{}, bool) { return struct{}{}, seen.Get() }
}

func (p *page) show(tab string) {
	if seen := p.seen.GetUntracked(); !strings.Contains(seen, tab) {
		p.seen.Set(seen + " " + tab)
	}
	p.tab.Set(tab)
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	body := core.VStack(ui.FillRest, p.tabs(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch p.tab.Get() {
			case tabAccess:
				return p.access.view(cx)
			case tabLimits:
				return p.limitsView(cx)
			case tabManaged:
				return p.managed.view(cx)
			case tabBots:
				return p.bots.view(cx)
			case tabEvents:
				return p.events.view(cx)
			}
			return p.custom.view(cx)
		}), p.events.export)
	loading := func() bool {
		switch p.tab.Get() {
		case tabAccess:
			return p.access.rules.Loading()
		case tabLimits:
			return p.limits.rules.Loading()
		case tabManaged:
			return p.managed.managed.Loading()
		case tabBots:
			return p.bots.bots.Loading()
		case tabEvents:
			return p.events.first.Loading()
		}
		return p.custom.rules.Loading()
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabAccess:
			p.access.rules.Refetch()
		case tabLimits:
			p.limits.rules.Refetch()
			p.allowance.Refetch()
		case tabManaged:
			p.managed.refresh()
		case tabBots:
			p.bots.bots.Refetch()
		case tabEvents:
			p.events.refresh()
		default:
			p.custom.rules.Refetch()
		}
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabRules:
			return p.addButton(cx, func() { p.nav.Push(route{phase: customPhase, rule: Rule{Action: ManagedChallenge, Enabled: true}}) }, nil)
		case tabAccess:
			return p.addButton(cx, func() { p.access.edit(AccessRule{Mode: Block}) }, nil)
		case tabLimits:
			return p.addButton(cx, func() { p.nav.Push(route{phase: RateLimiting, rule: newLimit()}) }, p.full)
		case tabManaged:
			return kit.New(ui.Button{Text: locales.AddException(cx), Icon: lucide.Plus, OnPress: func() { p.nav.Push(route{phase: ManagedRules, exception: &Exception{Enabled: true}}) }, TestID: "add"})
		}
		return core.Group{}
	})
	menu := kit.More(core.NewSignal(cx, false), locales.More(cx),
		core.Show{When: func() bool { return p.tab.Get() == tabEvents }, Then: p.events.exportItem},
		ui.MenuItem{Text: locales.ClientScripts(cx), Icon: lucide.FileCode, TestID: "open-" + pageScripts, OnSelect: func() { p.nav.Push(route{page: pageScripts}) }},
		ui.MenuItem{Text: locales.SecurityTxt(cx), Icon: lucide.FileText, TestID: "open-" + pageSecurityTxt, OnSelect: func() { p.nav.Push(route{page: pageSecurityTxt}) }},
		kit.InDashboard(cx, kit.DashFirewall.In(p.AccountID, p.ZoneName)))
	return kit.Page{Title: locales.Title(cx), TestID: "firewall", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// tabs choose what the first page shows. They scroll sideways where they do not fit, as on a phone.
func (p *page) tabs(cx *core.Scope) core.Node {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabRules, locales.CustomRules(cx)), option(tabAccess, locales.AccessRules(cx)), option(tabLimits, locales.RateLimits(cx)), option(tabManaged, locales.SourceManaged(cx)), option(tabBots, locales.Bots(cx)), option(tabEvents, locales.Events(cx))}}
	return kit.Strip(cx, list)
}

// actionText is what an action of a rule or an event is called. Events write the same actions without "_", and add how a challenge ended.
func actionText(cx *core.Scope, action string) string {
	name := strings.ToLower(strings.ReplaceAll(action, "_", ""))
	for _, ending := range []string{"noninteractivesolved", "interactivesolved", "solved", "bypassed"} {
		if challenge, ok := strings.CutSuffix(name, ending); ok && strings.HasSuffix(challenge, "challenge") {
			return locales.Passed(cx, actionText(cx, challenge))
		}
	}
	switch name {
	case "block":
		return locales.Block(cx)
	case "managedchallenge":
		return locales.ManagedChallenge(cx)
	case "jschallenge":
		return locales.NonInteractive(cx)
	case "challenge":
		return locales.Interactive(cx)
	case "log":
		return locales.Log(cx)
	case "skip":
		return locales.Skip(cx)
	case "allow", Allow:
		return locales.Allow(cx)
	case "bypass":
		return locales.Bypass(cx)
	case scores:
		return locales.AddScore(cx)
	}
	return action
}

// actionBadge is an action in the colour of what it does to a visitor.
func actionBadge(cx *core.Scope, action func() string) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return actionText(cx, action()) }, VariantFunc: func() ui.BadgeVariant {
		switch name := strings.ToLower(action()); {
		case name == Block:
			return ui.BadgeDanger
		case strings.HasSuffix(name, "challenge"):
			return ui.BadgeWarn
		case name == Allow || name == "allow" || strings.HasSuffix(name, "solved"):
			return ui.BadgeSuccess
		}
		return ui.BadgeNeutral
	}}}}
}

// duration writes d in its largest whole unit: "10 seconds", "1 minute".
func duration(cx *core.Scope, d time.Duration) string {
	unit, size := "second", time.Second
	for _, u := range []struct {
		unit string
		size time.Duration
	}{{"day", 24 * time.Hour}, {"hour", time.Hour}, {"minute", time.Minute}} {
		if d >= u.size && d%u.size == 0 {
			unit, size = u.unit, u.size
			break
		}
	}
	return i18n.FormatUnit(cx.Env().Language(), math.Round(float64(d)/float64(size)), unit, i18n.LongWidth)
}

// oneLine is an expression as a table shows it.
func oneLine(expression string) string { return strings.Join(strings.Fields(expression), " ") }

// code is a box of code to read, selectable, which scrolls when it is long.
func code(text string, testID string) core.Node {
	return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
		Children: []core.Node{core.Scroll{Style: core.Style{MaxHeight: core.Pt(160)}, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(8, 10)}, Children: []core.Node{core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: testID}}}}}}}
}
