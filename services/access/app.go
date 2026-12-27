package access

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// appPage is an application's page.
type appPage struct {
	*page
	cx  *core.Scope
	id  string
	app *core.Resource[App]
}

func newAppPage(p *page, cx *core.Scope, a App) *appPage {
	d := &appPage{page: p, cx: cx, id: a.ID}
	p.want(tabPolicies)
	p.wantRules()
	if a.Type == SaaS {
		// What its service has to know names the team's domain.
		p.want(tabSettings)
	}
	d.app = core.NewResourceWithValue(cx, a, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (App, error) {
		return p.client.App(ctx, p.AccountID, a.ID)
	})
	p.opened = d.app
	cx.Cleanup(func() {
		if p.opened == d.app {
			p.opened = nil
		}
	})
	return d
}

func (d *appPage) now() App {
	a, _ := d.app.Get()
	return a
}

func (d *appPage) screen(cx *core.Scope) base.NavPage {
	refresh := func() {
		d.app.Refetch()
		// Their list tells the reusable ones from the application's own.
		d.policies.Refetch()
	}
	actions := []core.Node{kit.Refresh(cx, d.app.Loading, refresh), d.menu(cx)}
	if core.Untracked(cx, d.now).Editable() {
		actions = append(actions, ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
			a := core.Untracked(cx, d.now)
			d.nav.Push(route{form: &a, saved: func(a App) {
				d.app.Mutate(a)
				// A load that still runs would bring back what was there before.
				d.app.Refetch()
			}})
		}})
	}
	body := kit.Async[App]{Resource: d.app, Then: func(cx *core.Scope, _ func() App) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return d.now().Label() }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "app-page", Actions: actions}.Screen(cx)
}

func (d *appPage) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Revoke(cx), Icon: lucide.LogOut, TestID: "revoke", OnSelect: func() {
			name := core.Untracked(cx, d.now).Label()
			d.confirm.Ask(locales.RevokeTitle(d.page.cx, name), locales.RevokeText(d.page.cx), locales.RevokeShort(d.page.cx),
				func(ctx context.Context) error { return d.client.RevokeSessions(ctx, d.AccountID, d.id) }, func() { kit.Notify(d.page.cx, locales.Revoked(d.page.cx)) })
		}},
		kit.InDashboard(cx, kit.DashApps.In(d.AccountID)),
		ui.MenuItem{Text: locales.DeleteApp(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			a := core.Untracked(cx, d.now)
			text := locales.DeleteAppText(d.page.cx)
			switch a.Type {
			case SelfHosted:
				text = locales.DeleteHostedText(d.page.cx)
			case SaaS:
				text = locales.DeleteSaasText(d.page.cx)
			}
			d.confirm.AskTyped(a.Label(), locales.DeleteTitle(d.page.cx, a.Label()), text, kit.DeleteLabel(d.page.cx),
				func(ctx context.Context) error { return d.client.DeleteApp(ctx, d.AccountID, d.id) }, func() {
					kit.Notify(d.page.cx, locales.AppDeleted(d.page.cx))
					d.apps.Refetch()
					d.policies.Refetch()
					d.nav.Remove(func(r route) bool { return r.app != nil && r.app.ID == d.id || r.form != nil && r.form.ID == d.id })
				})
		}},
	)
}

func (d *appPage) sections(cx *core.Scope) core.Node {
	row := func(title string, value func() string) core.Node {
		return core.Show{When: func() bool { return value() != "" }, Then: func(*core.Scope) core.Node { return ui.FormRow{Title: title, Value: value} }}
	}
	yes := func(on bool) string {
		if on {
			return locales.Yes(cx)
		}
		return locales.No(cx)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		a := d.now()
		overview := []core.Node{
			row(locales.Type(cx), func() string { return typeText(cx, a.Type) }),
			row(locales.Session(cx), func() string { return durationText(cx, a.Session) }),
		}
		if a.Type != Bookmark && a.Type != "infrastructure" {
			overview = append(overview, ui.FormRow{Title: locales.Methods(cx), DetailFunc: func() string { return d.methodsText(cx, a.LoginMethods) }})
			if a.Editable() {
				overview = append(overview, row(locales.SkipChoice(cx), func() string { return yes(a.AutoRedirect) }))
			}
		}
		if a.Editable() {
			overview = append(overview, row(locales.Launcher(cx), func() string { return yes(a.Launcher) }))
		}
		if a.Logo != "" {
			overview = append(overview, ui.FormRow{Title: locales.LogoUrl(cx), Detail: a.Logo, TestID: "logo"})
		}
		if a.Audience != "" {
			overview = append(overview, long(cx, locales.Audience(cx), a.Audience))
		}
		overview = append(overview, row(locales.Updated(cx), func() string { return kit.Time(cx, a.Updated) }))
		sections := []core.Node{ui.FormSection{Children: overview}}
		if !a.Editable() {
			sections = append([]core.Node{core.Text{Content: locales.ReadOnly(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "read-only"}, kit.DashboardButton(cx, kit.DashApps.In(d.AccountID))}, sections...)
		}

		var places []core.Node
		if len(a.Destinations) == 0 && a.Domain != "" {
			places = append(places, place(cx, locales.Address(cx), a.Domain))
		}
		for _, to := range a.Destinations {
			kind := destinationText(cx, to.Type)
			if to.Protocol != "" {
				kind += " (" + strings.ToUpper(to.Protocol) + ")"
			}
			places = append(places, place(cx, kind, to.Label()))
		}
		if len(places) > 0 {
			sections = append(sections, ui.FormSection{Title: locales.Destinations(cx), Children: places, TestID: "destinations"})
		}
		if a.Type == SaaS && a.Editable() {
			sections = append(sections, d.signOn(cx, a.SignOn))
		}
		sections = append(sections, d.policyList(cx, a))
		if list := a.Settings(); len(list) > 0 {
			sections = append(sections, keptCard(cx, list))
		}
		return kit.Scroll(sections...)
	})
}

// place is the row of an address an application guards, or of a kind that has none.
func place(cx *core.Scope, kind, address string) core.Node {
	if address == "" {
		return ui.FormRow{Title: kind}
	}
	return ui.FormRow{Title: address, Detail: kind, Control: kit.Shared(cx, address, func() string { return address })}
}

// long is the row of a value that has no room beside its title on a phone.
func long(cx *core.Scope, title, value string) core.Node {
	return ui.FormRow{Title: title, Detail: value, DetailStyle: core.Style{FontFamily: ui.Mono}, Control: kit.CopyButton(cx, title, func() string { return value })}
}

// kept is a form's box of the settings that show but are edited elsewhere.
func kept(cx *core.Scope, list []Setting) core.Node {
	return kit.Field{Label: locales.Kept(cx), Control: core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(8, 10)}, Children: []core.Node{keptText(list)}}}
}

// keptCard is kept on a page, whose other sections are cards.
func keptCard(cx *core.Scope, list []Setting) core.Node {
	return ui.FormSection{Title: locales.Kept(cx), Children: []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(10, 12)}, Children: []core.Node{keptText(list)}}}}
}

func keptText(list []Setting) core.Node {
	lines := make([]string, len(list))
	for i, s := range list {
		lines[i] = s.Name + ": " + s.Value
	}
	return core.Text{Content: strings.Join(lines, "\n"), Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "kept"}
}

// policyList is the application's policies in the order they are tried, each with its rules. They open, but for those of an application whose own cannot be edited here.
func (d *appPage) policyList(cx *core.Scope, a App) core.Node {
	if len(a.Policies) == 0 {
		return ui.FormSection{Title: locales.Policies(cx), Children: []core.Node{ui.FormRow{Title: noPolicies(cx, a.Type), TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "nobody"}}}
	}
	rows := make([]core.Node, len(a.Policies))
	for i, o := range a.Policies {
		rows[i] = d.policyRow(cx, i, o, a.Editable())
	}
	return ui.FormSection{Title: locales.Policies(cx), Children: rows, TestID: "policies"}
}

// noPolicies is what an application of the type kind without policies does.
func noPolicies(cx *core.Scope, kind string) string {
	if kind == Bookmark {
		return locales.EveryoneSees(cx)
	}
	return locales.NobodyIn(cx)
}

func (d *appPage) policyRow(cx *core.Scope, i int, o Policy, editable bool) core.Node {
	name := cmp.Or(o.Name, o.ID)
	// The reusable policy as the account's list has it, which is what its form edits.
	reusable := func() (Policy, bool) {
		list, _ := d.policies.Get()
		for _, r := range list {
			if r.ID == o.ID {
				return r, true
			}
		}
		return Policy{}, false
	}
	line := func(label string, rules []Rule) core.Node {
		if len(rules) == 0 {
			return core.Group{}
		}
		return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
			core.Text{Content: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Width: core.Pt(56), FlexShrink: core.NoShrink})},
			core.Text{ContentFunc: func() string { return d.rulesText(cx, rules) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
	}
	// ofApp reports whether the policy is known to belong to the application alone.
	ofApp := func() bool {
		_, known := d.policies.Get()
		_, ok := reusable()
		return known && !ok
	}
	v := core.View{TestID: "app-policy", Style: core.Style{Padding: core.Symmetric(10, 12), Gap: 4}, Children: []core.Node{
		core.HStack(core.Style{Gap: 8},
			core.Text{Content: strconv.Itoa(i + 1), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, MinWidth: core.Pt(14)})},
			core.Text{Content: name, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			actionBadge(cx, func() string { return o.Action })),
		core.VStack(core.Style{Gap: 2, Padding: core.Edges{Left: 22}},
			line(locales.Include(cx), o.Include), line(locales.Require(cx), o.Require), line(locales.Exclude(cx), o.Exclude),
			core.Show{When: ofApp, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.OwnPolicy(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "own-policy"}
			}}),
	}}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		to := route{}
		if r, ok := reusable(); ok {
			to.policy = &r
		} else if ofApp() && editable {
			to.policy, to.of = &o, d.id
		} else {
			return v
		}
		pressed := v
		pressed.Role, pressed.LabelFunc = core.RoleButton, func() string {
			said := []string{strconv.Itoa(i+1) + " " + name, actionText(cx, o.Action)}
			for _, part := range []struct {
				label string
				rules []Rule
			}{{locales.Include(cx), o.Include}, {locales.Require(cx), o.Require}, {locales.Exclude(cx), o.Exclude}} {
				if len(part.rules) > 0 {
					said = append(said, part.label+" "+d.rulesText(cx, part.rules))
				}
			}
			if ofApp() {
				said = append(said, locales.OwnPolicy(cx))
			}
			return strings.Join(said, ", ")
		}
		pressed.OnPress = func(core.PressEvent) { d.nav.Push(to) }
		pressed.Style.Active = &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}
		pressed.Style.FocusVisible = &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}
		return pressed
	})
}
