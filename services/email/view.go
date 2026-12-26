package email

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows a zone's email and changes it: the rules of Email Routing, the account's destination addresses, the mail that came, whether it is on with the DNS records it needs, the domains Email Sending sends from, and the SPF and DMARC records. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName is the zone's domain, which completes the addresses of rules.
	ZoneName string
	// AccountID is the zone's account, whose destination addresses and Workers the rules send mail to.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs.
const (
	tabRules        = "rules"
	tabDestinations = "destinations"
	tabActivity     = "activity"
	tabSending      = "sending"
	tabAuth         = "authentication"
	tabSettings     = "settings"
)

// page is the view's state.
type page struct {
	View
	cx     *core.Scope
	client *Client
	tab    *core.Signal[string]

	settings *core.Resource[Settings]
	rules    *core.Resource[Rules]
	// These load as something first shows them.
	dns       *core.Resource[DNS]
	addresses *core.Resource[[]Address]
	scripts   *core.Resource[[]Script]
	wanted    *core.Signal[string]
	activity  *activity
	outgoing  *sending
	auth      *authentication

	query *core.Signal[string]
	// saving changes a rule, routing the settings.
	saving, routing *kit.Task
	confirm         *kit.Confirm
	rule            ruleForm
	address         addressForm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), tab: core.NewSignal(cx, tabRules), wanted: core.NewSignal(cx, ""), query: core.NewSignal(cx, ""),
		saving: kit.NewTask(cx), routing: kit.NewTask(cx), confirm: kit.NewConfirm(cx), rule: newRuleForm(cx), address: newAddressForm(cx)}
	p.settings = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Settings, error) {
		return p.client.Settings(ctx, v.ZoneID)
	})
	p.rules = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Rules, error) {
		return p.client.Rules(ctx, v.ZoneID)
	})
	p.dns = core.NewResource(cx, p.when(wantDNS), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (DNS, error) {
		return p.client.DNS(ctx, v.ZoneID, v.ZoneName)
	})
	p.addresses = core.NewResource(cx, p.when(wantAddresses), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Address, error) {
		return p.client.Addresses(ctx, v.AccountID)
	})
	p.scripts = core.NewResource(cx, p.when(wantScripts), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Script, error) {
		return p.client.Scripts(ctx, v.AccountID)
	})
	p.activity, p.outgoing, p.auth = newActivity(p), newSending(p), newAuthentication(p)
	return kit.Single(cx, kit.Page{Title: locales.Title(cx), Back: v.Back, TestID: "email", Body: p.body(cx), Actions: []core.Node{kit.Refresh(cx, p.loading, p.refresh), kit.DashboardMenu(cx, kit.DashEmail.In(v.AccountID, v.ZoneName)), p.add(cx)}})
}

// What loads only once it is wanted.
const (
	wantDNS       = "dns"
	wantAddresses = "addresses"
	wantScripts   = "scripts"
	wantActivity  = "activity"
	wantSending   = "sending"
	wantAuth      = "authentication"
)

func (p *page) when(what string) func() (struct{}, bool) {
	return func() (struct{}, bool) { return struct{}{}, strings.Contains(p.wanted.Get(), what) }
}

// want loads what if nothing has yet, and says whether it was there before.
func (p *page) want(what string) bool {
	if now := p.wanted.GetUntracked(); !strings.Contains(now, what) {
		p.wanted.Set(now + " " + what)
		return false
	}
	return true
}

func (p *page) show(tab string) {
	switch tab {
	case tabDestinations:
		p.want(wantAddresses)
	case tabActivity:
		p.want(wantActivity)
	case tabSending:
		p.want(wantSending)
		// A test message goes to one of them.
		p.want(wantAddresses)
	case tabAuth:
		p.want(wantAuth)
	case tabSettings:
		p.want(wantDNS)
	}
	p.tab.Set(tab)
}

// tabs scroll sideways where they do not fit, as on a phone.
func (p *page) tabs(cx *core.Scope) core.Node {
	labels := map[string]*core.Ref{}
	option := func(tab, label string) ui.Option[string] {
		labels[tab] = &core.Ref{}
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab, Content: core.Text{Content: label, MaxLines: 1, Ref: labels[tab]}}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabRules, locales.Rules(cx)), option(tabDestinations, locales.Destinations(cx)), option(tabActivity, locales.Activity(cx)), option(tabSending, locales.Sending(cx)), option(tabAuth, locales.Authentication(cx)), option(tabSettings, locales.Settings(cx))}}
	cx.Effect(func() {
		labels[p.tab.Get()].Reveal(core.RevealOptions{Horizontal: core.ScrollAlignCenter, Animated: true})
	})
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
		core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{list}}}}
}

func (p *page) body(cx *core.Scope) core.Node {
	return core.Group{core.VStack(ui.FillRest, p.tabs(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch p.tab.Get() {
			case tabDestinations:
				return p.destinationsView(cx)
			case tabActivity:
				return p.activity.view(cx)
			case tabSending:
				return p.outgoing.view(cx)
			case tabAuth:
				return p.auth.view(cx)
			case tabSettings:
				return p.settingsView(cx)
			}
			return core.VStack(ui.FillRest, p.notice(cx), p.rulesView(cx))
		})), core.Dynamic(p.ruleDialog), p.addressDialog(cx), core.Dynamic(p.addressInfo), core.Dynamic(p.activity.info), p.outgoing.dialogs(cx), p.auth.dialogs(), p.confirm}
}

func (p *page) loading() bool {
	switch p.tab.Get() {
	case tabDestinations:
		return p.addresses.Loading()
	case tabActivity:
		return p.activity.loading()
	case tabSending:
		return p.outgoing.loading()
	case tabAuth:
		return p.auth.loading()
	case tabSettings:
		return p.settings.Loading() || p.dns.Loading()
	}
	return p.settings.Loading() || p.rules.Loading()
}

func (p *page) refresh() {
	switch p.tab.GetUntracked() {
	case tabDestinations:
		p.addresses.Refetch()
	case tabActivity:
		p.activity.refetch()
	case tabSending:
		p.outgoing.refetch()
	case tabAuth:
		p.auth.refetch()
	case tabSettings:
		p.settings.Refetch()
		p.dns.Refetch()
	default:
		p.settings.Refetch()
		p.rules.Refetch()
	}
}

// add is the button of what the shown tab lists.
func (p *page) add(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabRules:
			return kit.New(ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
				p.edit(Rule{Enabled: true, Matchers: To(""), Actions: Do(Forward, "")}, false)
			}})
		case tabDestinations:
			return kit.New(ui.Button{Text: locales.AddAddress(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.address.ask})
		case tabSending:
			return kit.New(ui.Button{Text: locales.AddSending(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.outgoing.askNext})
		}
		return core.Group{}
	})
}

// domain is the zone's, as the API calls it when the app did not say.
func (p *page) domain() string {
	if p.ZoneName != "" {
		return p.ZoneName
	}
	s, _ := p.settings.Get()
	return s.Name
}

// notice stands over the rules while they do nothing, or less than they should, for want of settings.
func (p *page) notice(cx *core.Scope) core.Node {
	state := core.NewMemo(cx, func() string {
		s, ok := p.settings.Get()
		switch {
		case !ok || p.settings.State() == core.ResourceErrored:
			return ""
		case !s.Enabled:
			return "off"
		case s.Misconfigured():
			return "wrong"
		}
		return ""
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		var text string
		var button ui.Button
		switch state.Get() {
		case "off":
			text, button = locales.IsOff(cx), ui.Button{Text: locales.TurnOn(cx), Busy: p.routing.Busy, OnPress: p.turnOn, TestID: "turn-on"}
		case "wrong":
			text, button = locales.NeedsAttention(cx), ui.Button{Text: locales.Show(cx), OnPress: func() { p.show(tabSettings) }, TestID: "show-settings"}
		default:
			return core.Group{}
		}
		button.Variant = ui.ButtonSecondary
		return core.View{TestID: "notice", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.NoShrink, Padding: core.Symmetric(6, kit.Gutter), Background: core.ColorWarning.Faded(0.1)}, Children: []core.Node{
			core.Icon{SVGFunc: lucide.TriangleAlert, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorWarning, FlexShrink: core.NoShrink}},
			core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, button}}
	})
}

// tall is the content of a dialog that a short window has no room for, which scrolls between its title and its buttons.
func tall(children ...core.Node) []core.Node {
	return []core.Node{core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.VStack(core.Style{Gap: 16}, children...)}}}
}

// caption is a muted line under a control.
func caption(id string, text func() string) core.Node {
	return core.Text{ContentFunc: text, TestID: id, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
}

// badge is a state in a view of its own, which keeps it in the middle of its row.
func badge(id string, text func() string, variant func() ui.BadgeVariant) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: text, VariantFunc: variant, TestID: id}}}
}
