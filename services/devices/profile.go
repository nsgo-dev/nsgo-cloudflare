package devices

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices/locales"
)

func profileName(cx *core.Scope, o Profile) string {
	if o.Default {
		return locales.DefaultProfile(cx)
	}
	return cmp.Or(o.Name, locales.UnnamedProfile(cx))
}

func modeText(cx *core.Scope, mode string) string {
	switch mode {
	case TrafficAndDNS:
		return locales.ModeAll(cx)
	case DNSOnly:
		return locales.ModeDns(cx)
	case TrafficOnly:
		return locales.ModeTraffic(cx)
	case PostureOnly:
		return locales.ModePosture(cx)
	case Proxy:
		return locales.ModeProxy(cx)
	}
	return mode
}

func protocolText(protocol string) string {
	switch protocol {
	case MASQUE:
		return "MASQUE"
	case WireGuard:
		return "WireGuard"
	}
	return protocol
}

// profilesView is the profiles in the order a device tries them.
func (p *page) profilesView(cx *core.Scope) core.Node {
	return kit.Async[[]Profile]{Resource: p.profiles, Then: func(cx *core.Scope, get func() []Profile) core.Node {
		index := func(o Profile) int {
			return slices.IndexFunc(get(), func(x Profile) bool { return x.ID == o.ID && x.Default == o.Default })
		}
		matches := func(o Profile) string {
			if o.Default {
				return locales.EveryOther(cx)
			}
			return strings.Join(strings.Fields(o.Match), " ")
		}
		return kit.Table[Profile]{TestID: "profile", Label: locales.Profiles(cx), Rows: get, Key: func(o Profile) string { return cmp.Or(o.ID, "default") }, OnOpen: func(o Profile) { p.push(route{profile: &o}) },
			Name: func(o Profile) string { return strconv.Itoa(index(o)+1) + " " + profileName(cx, o) },
			Columns: []kit.Column[Profile]{
				{Title: locales.Profile(cx), Flex: 2, Text: func(o Profile) string { return profileName(cx, o) }, Cell: func(cx *core.Scope, row func() Profile) core.Node {
					return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
						core.Text{ContentFunc: func() string { return strconv.Itoa(index(row()) + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(14)})},
						core.Text{ContentFunc: func() string { return profileName(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
							s := ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
							if o := row(); !o.Default && !o.Enabled {
								s.Color = core.ColorTextMuted
							}
							return s
						}})
				}},
				{Title: locales.Matches(cx), Flex: 3, Text: matches},
				{Title: locales.Mode(cx), Width: 150, Wide: true, Text: func(o Profile) string { return modeText(cx, o.Mode) }},
				{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(o Profile) string { return kit.OnOff(cx, o.Default || o.Enabled) }, Cell: func(cx *core.Scope, row func() Profile) core.Node {
					// The default one is always on.
					return core.Show{When: func() bool { return !row().Default }, Then: func(cx *core.Scope) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableProfile(cx, profileName(cx, row())) }, Disabled: p.task.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "profile-enabled",
							OnChange: func(on bool) { p.enable(core.Untracked(cx, row), on) }}
					}}
				}},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Profile) core.Node {
					return core.Show{When: func() bool { return !row().Default }, Then: func(cx *core.Scope) core.Node { return p.profileMenu(cx, row, get, index) }}
				}},
			},
			Acts: func(o Profile) []kit.Act {
				if o.Default {
					return nil
				}
				acts := kit.Acts(p.profileItems(cx, func() Profile { return o }, get, index)...)
				if !p.task.Busy() {
					acts = append(acts, kit.Switching(cx, o.Enabled, func(on bool) { p.enable(o, on) }))
				}
				return acts
			}}
	}}
}

// profileItems is what the menu of row does.
func (p *page) profileItems(cx *core.Scope, row func() Profile, all func() []Profile, index func(Profile) int) []core.Node {
	profile := func() Profile { return core.Untracked(cx, row) }
	first := func() bool { return index(row()) <= 0 || p.task.Busy() }
	// The default one stays behind.
	last := func() bool { return index(row()) >= len(all())-2 || p.task.Busy() }
	// to moves the profile before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			before := core.Untracked(cx, func() string {
				list := all()
				if i := index(row()) + places; i < len(list) {
					return list[max(i, 0)].ID
				}
				return ""
			})
			p.move(profile(), before)
		}
	}
	const end = 1 << 20
	return []core.Node{
		ui.MenuItem{Text: locales.MoveTop(cx), Icon: lucide.ArrowUpToLine, Disabled: first, OnSelect: to(-end), TestID: "profile-top"},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: first, OnSelect: to(-1), TestID: "profile-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: last, OnSelect: to(2), TestID: "profile-down"},
		ui.MenuItem{Text: locales.MoveBottom(cx), Icon: lucide.ArrowDownToLine, Disabled: last, OnSelect: to(end), TestID: "profile-bottom"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { p.removeProfile(p.confirm, profile(), nil) }, TestID: "profile-delete"},
	}
}

func (p *page) profileMenu(cx *core.Scope, row func() Profile, all func() []Profile, index func(Profile) int) core.Node {
	open := core.NewSignal(cx, false)
	label := func() string { return locales.MoreFor(cx, profileName(cx, row())) }
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "profile-menu",
		Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: p.profileItems(cx, row, all, index)}
}

// current is the profiles as they show.
func (p *page) current() []Profile {
	return core.Untracked(p.cx, func() []Profile { l, _ := p.profiles.Get(); return l })
}

func same(a, b Profile) bool { return a.ID == b.ID && a.Default == b.Default }

// settle shows now, which a change answered with, among the profiles.
func (p *page) settle(now Profile) {
	list := slices.Clone(p.current())
	if i := slices.IndexFunc(list, func(o Profile) bool { return same(o, now) }); i >= 0 {
		list[i] = now
	} else {
		list = append(list, now)
	}
	kit.Settle(p.cx, p.profiles, inOrder(list))
}

// enable turns o on or off, and shows it at once.
func (p *page) enable(o Profile, on bool) {
	if core.Untracked(p.cx, p.task.Busy) {
		return
	}
	list := slices.Clone(p.current())
	if i := slices.IndexFunc(list, func(x Profile) bool { return same(x, o) }); i >= 0 {
		list[i].Enabled = on
		p.profiles.Mutate(list)
	}
	next := o
	next.Enabled = on
	inWords := p.inWords()
	var now Profile
	p.task.Run(func(ctx context.Context) (err error) {
		if now, err = p.client.UpdateProfile(ctx, p.AccountID, o, next); err != nil {
			// What shows is what was asked for.
			p.cx.Post(p.profiles.Refetch)
		}
		return inWords(err)
	}, func() { p.settle(now) })
}

func (p *page) move(o Profile, before string) {
	inWords := p.inWords()
	var list []Profile
	p.task.Run(func(ctx context.Context) (err error) {
		if list, err = p.client.MoveProfile(ctx, p.AccountID, o.ID, before); err != nil {
			// Some may have moved up to make room.
			p.cx.Post(p.profiles.Refetch)
		}
		return inWords(err)
	}, func() { kit.Settle(p.cx, p.profiles, list) })
}

// removeProfile asks through confirm, which is a page's when it asks: a question must not outlive its page.
func (p *page) removeProfile(confirm *kit.Confirm, o Profile, done func()) {
	name := profileName(p.cx, o)
	confirm.AskTyped(name, locales.DeleteTitle(p.cx, name), locales.DeleteProfileText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteProfile(ctx, p.AccountID, o.ID) }, func() {
		kit.Settle(p.cx, p.profiles, slices.DeleteFunc(slices.Clone(p.current()), func(x Profile) bool { return same(x, o) }))
		kit.Notify(p.cx, locales.Deleted(p.cx))
		if done != nil {
			done()
		}
	})
}

// addProfile starts a new one from what the default one says, as Cloudflare's dashboard does.
func (p *page) addProfile() {
	next := Profile{Enabled: true, Mode: TrafficAndDNS, Protocol: MASQUE}
	for _, o := range p.current() {
		if o.Default {
			next = Profile{Enabled: true, Mode: o.Mode, Protocol: o.Protocol, Locked: o.Locked, SwitchMode: o.SwitchMode, Leave: o.Leave, Updates: o.Updates, MicrosoftIPs: o.MicrosoftIPs, SupportURL: o.SupportURL}
			// Its port would be missing.
			if o.Mode == Proxy {
				next.Mode = TrafficAndDNS
			}
		}
	}
	p.form.edit(next, func(now Profile) { p.push(route{profile: &now}) })
}

// profilePage is a profile's page.
type profilePage struct {
	*page
	cx      *core.Scope
	key     int
	profile *core.Resource[Profile]
	split   *core.Resource[Split]
	locals  *core.Resource[[]Local]
	confirm *kit.Confirm
}

func newProfilePage(p *page, cx *core.Scope, key int, o Profile) *profilePage {
	return &profilePage{page: p, cx: cx, key: key, confirm: kit.NewConfirm(cx),
		profile: core.NewResourceWithValue(cx, o, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Profile, error) {
			return p.client.Profile(ctx, p.AccountID, o.ID)
		}),
		split: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Split, error) {
			return p.client.Split(ctx, p.AccountID, o.ID)
		}),
		locals: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Local, error) {
			return p.client.Locals(ctx, p.AccountID, o.ID)
		})}
}

func (d *profilePage) now() Profile {
	o, _ := d.profile.Get()
	return o
}

func (d *profilePage) reload() {
	d.profile.Refetch()
	d.split.Refetch()
	d.locals.Refetch()
}

func (d *profilePage) screen(cx *core.Scope) base.NavPage {
	first := core.Untracked(cx, d.now)
	actions := []core.Node{kit.Refresh(cx, func() bool { return d.profile.Loading() || d.split.Loading() || d.locals.Loading() }, d.reload)}
	if !first.Default {
		open := core.NewSignal(cx, false)
		actions = append(actions, kit.More(open, locales.MoreFor(cx, profileName(cx, first)), kit.InDashboard(cx, kit.DashProfiles.In(d.AccountID)),
			ui.MenuItem{Text: locales.DeleteProfile(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
				d.removeProfile(d.confirm, core.Untracked(d.cx, d.now), func() { d.drop(d.key) })
			}}))
	} else {
		actions = append(actions, kit.DashboardMenu(cx, kit.DashProfiles.In(d.AccountID)))
	}
	actions = append(actions, ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.form.edit(core.Untracked(d.cx, d.now), func(now Profile) { kit.Settle(d.cx, d.profile, now) })
	}})
	body := kit.Async[Profile]{Resource: d.profile, Then: func(cx *core.Scope, _ func() Profile) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return profileName(cx, d.now()) }, Body: core.Group{body, d.confirm}, Back: func() { d.drop(d.key) }, TestID: "profile-page", Actions: actions}.Screen(cx)
}

func (d *profilePage) sections(cx *core.Scope) core.Node {
	// Both lists are pages of their own, which show and change what is read here.
	lists := ui.FormSection{TestID: "lists", Children: []core.Node{
		kit.Row(ui.FormRow{Title: locales.SplitTunnels(cx), TestID: "split", Disabled: func() bool { _, ok := d.split.Get(); return !ok }, Value: func() string {
			s, ok := d.split.Get()
			switch {
			case !ok:
				return "…"
			case s.Only:
				return locales.OnlyThese(cx, len(s.Routes))
			}
			return locales.AllBut(cx, len(s.Routes))
		}, OnPress: func() { o := core.Untracked(d.cx, d.now); d.push(route{profile: &o, split: d.split}) }}),
		kit.Row(ui.FormRow{Title: locales.LocalDomains(cx), TestID: "locals", Disabled: func() bool { _, ok := d.locals.Get(); return !ok }, Value: func() string {
			l, ok := d.locals.Get()
			if !ok {
				return "…"
			}
			return locales.DomainCount(cx, len(l))
		}, OnPress: func() { o := core.Untracked(d.cx, d.now); d.push(route{profile: &o, locals: d.locals}) }}),
	}}
	trouble := kit.Trouble(cx, func() error { return cmp.Or(d.split.Err(), d.locals.Err()) }, func() {
		if core.Untracked(d.cx, d.split.Err) != nil {
			d.split.Refetch()
		}
		if core.Untracked(d.cx, d.locals.Err) != nil {
			d.locals.Refetch()
		}
	})
	what := core.Dynamic(func(cx *core.Scope) core.Node {
		o := d.now()
		var children []core.Node
		if o.Description != "" {
			children = append(children, core.Text{Content: o.Description, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		if !o.Default {
			children = append(children, kit.Field{Label: locales.Matches(cx), Control: code(o.Match, "profile-match")})
		}
		var rows []core.Node
		if !o.Default {
			rows = append(rows, ui.FormRow{Title: locales.Enabled(cx), Value: func() string { return kit.OnOff(cx, o.Enabled) }})
		}
		rows = append(rows, ui.FormRow{Title: locales.Mode(cx), Value: func() string { return modeText(cx, o.Mode) }})
		if o.Protocol != "" {
			rows = append(rows, ui.FormRow{Title: locales.Protocol(cx), Value: func() string { return protocolText(o.Protocol) }})
		}
		children = append(children, ui.FormSection{Children: rows})
		return core.VStack(core.Style{Gap: 20}, children...)
	})
	rest := core.Dynamic(func(cx *core.Scope) core.Node {
		o := d.now()
		var rows []core.Node
		for _, one := range d.form.flags(cx, o) {
			rows = append(rows, ui.FormRow{Title: one.text, Value: func() string { return kit.OnOff(cx, one.on) }})
		}
		if o.SupportURL != "" {
			rows = append(rows, ui.FormRow{Title: locales.SupportUrl(cx), Detail: o.SupportURL})
		}
		children := []core.Node{kit.Field{Label: locales.Users(cx), Control: ui.FormSection{Children: rows}}}
		if list := o.Settings(); len(list) > 0 {
			lines := make([]string, len(list))
			for i, s := range list {
				lines[i] = s.Name + ": " + s.Value
			}
			children = append(children, kit.Field{Label: locales.Kept(cx), Control: code(strings.Join(lines, "\n"), "kept")})
		}
		return core.VStack(core.Style{Gap: 20}, children...)
	})
	return kit.Scroll(what, core.VStack(core.Style{Gap: 8}, lists, trouble), rest)
}

// code is a box of code to read, selectable, which scrolls when it is long.
func code(text string, testID string) core.Node {
	return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
		Children: []core.Node{core.Scroll{Style: core.Style{MaxHeight: core.Pt(160)}, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(8, 10)}, Children: []core.Node{core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: testID}}}}}}}
}

// profileForm is the dialog that makes and edits a profile.
type profileForm struct {
	p                                     *page
	open                                  *core.Signal[bool]
	old                                   *core.Signal[Profile]
	name, description, match, mode, proto *core.Signal[string]
	support                               *core.Signal[string]
	on                                    [5]*core.Signal[bool]
	done                                  func(Profile)
}

func newProfileForm(p *page) *profileForm {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	f := &profileForm{p: p, open: core.NewSignal(p.cx, false), old: core.NewSignalFunc(p.cx, Profile{}, nil), name: text(), description: text(), match: text(), mode: text(), proto: text(), support: text()}
	for i := range f.on {
		f.on[i] = core.NewSignal(p.cx, false)
	}
	return f
}

// flag is a setting that is on or off.
type flag struct {
	text, testID string
	on           bool
}

// flags are the settings of o that are on or off, in the order of the form's switches.
func (f *profileForm) flags(cx *core.Scope, o Profile) [5]flag {
	return [5]flag{{locales.Locked(cx), "locked", o.Locked}, {locales.SwitchMode(cx), "switch-mode", o.SwitchMode}, {locales.Leave(cx), "leave", o.Leave}, {locales.Updates(cx), "updates", o.Updates}, {locales.Microsoft(cx), "microsoft", o.MicrosoftIPs}}
}

func (f *profileForm) edit(o Profile, done func(Profile)) {
	f.old.Set(o)
	f.name.Set(o.Name)
	f.description.Set(o.Description)
	f.match.Set(o.Match)
	f.mode.Set(o.Mode)
	f.proto.Set(o.Protocol)
	f.support.Set(o.SupportURL)
	for i, one := range f.flags(f.p.cx, o) {
		f.on[i].Set(one.on)
	}
	f.done = done
	f.open.Set(true)
}

// next is the profile the fields describe.
func (f *profileForm) next() Profile {
	o := f.old.Get()
	o.Description, o.Mode, o.Protocol, o.SupportURL = typed(f.description.Get(), o.Description), f.mode.Get(), f.proto.Get(), typed(f.support.Get(), o.SupportURL)
	if !o.Default {
		o.Name, o.Match = typed(f.name.Get(), o.Name), typed(f.match.Get(), o.Match)
	}
	o.Locked, o.SwitchMode, o.Leave, o.Updates, o.MicrosoftIPs = f.on[0].Get(), f.on[1].Get(), f.on[2].Get(), f.on[3].Get(), f.on[4].Get()
	return o
}

// supports reports whether text is a link the client can open.
func supports(text string) bool {
	u, err := url.Parse(text)
	return text == "" || err == nil && (u.Scheme == "https" && u.Host != "" || u.Scheme == "mailto" && u.Opaque != "")
}

func (f *profileForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		// Cloudflare reads one with an ID that it calls the default as such; a new one has neither.
		made := old.ID == "" && !old.Default
		title := locales.EditProfile(cx)
		if made {
			title = locales.AddProfile(cx)
		}
		var fields []core.Node
		if !old.Default {
			fields = append(fields, kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, TestID: "profile-name"}))
		}
		fields = append(fields, kit.TextField(locales.Description(cx), f.description, ui.Input{TestID: "profile-description"}))
		if !old.Default {
			fields = append(fields, kit.Field{Label: locales.Expression(cx), Control: ui.Input{Multiline: true, Value: f.match.Get, OnChange: f.match.Set, Label: locales.Expression(cx), Placeholder: `identity.email == "ana@example.com" and os.name == "windows"`, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone,
				Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(72), MaxHeight: core.Pt(200)}, TestID: "profile-match-field"}})
		}
		choice := func(label, testID string, value *core.Signal[string], now string, all []string, text func(string) string) core.Node {
			if now != "" && !slices.Contains(all, now) {
				all = append(all, now)
			}
			options := make([]ui.Option[string], len(all))
			for i, v := range all {
				options[i] = ui.Option[string]{Value: v, Label: text(v), TestID: testID + "-" + v}
			}
			return kit.Field{Label: label, Control: ui.Select[string]{Options: options, Value: value.Get, OnChange: value.Set, Label: label, Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(280)}, TestID: testID}}
		}
		// A proxy needs a port, which the dashboard asks for.
		fields = append(fields, choice(locales.Mode(cx), "mode", f.mode, old.Mode, []string{TrafficAndDNS, DNSOnly, TrafficOnly, PostureOnly}, func(m string) string { return modeText(cx, m) }),
			choice(locales.Protocol(cx), "protocol", f.proto, old.Protocol, []string{MASQUE, WireGuard}, protocolText))
		var switches []core.Node
		for i, one := range f.flags(cx, old) {
			switches = append(switches, ui.FormRow{Title: one.text, Control: ui.Switch{Label: one.text, Checked: f.on[i].Get, OnChange: f.on[i].Set, TestID: one.testID}})
		}
		fields = append(fields, ui.FormSection{Children: switches},
			kit.Field{Label: locales.SupportUrl(cx), Control: core.VStack(core.Style{Gap: 6},
				ui.Input{Value: f.support.Get, OnChange: f.support.Set, Label: locales.SupportUrl(cx), Placeholder: "https://support.example.com", KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "support-url"},
				core.Show{When: func() bool { return !supports(typed(f.support.Get(), old.SupportURL)) }, Then: func(cx *core.Scope) core.Node {
					return complaint(func() string { return locales.BadUrl(cx) }, "bad-url")
				}})})
		var now Profile
		return kit.Form{Open: f.open, Title: title, Fields: fields, TestID: "profile-form", Reload: f.p.profiles.Refetch,
			Valid: func() bool {
				o := f.next()
				return (o.Default || o.Name != "" && o.Match != "") && supports(o.SupportURL)
			},
			Unsaved: func() bool { return len(changes(old.values(), f.next().values())) > 0 },
			Submit: func() func(ctx context.Context) error {
				next := core.Untracked(f.p.cx, f.next)
				inWords := f.p.inWords()
				return func(ctx context.Context) (err error) {
					if made {
						now, err = f.p.client.AddProfile(ctx, f.p.AccountID, next)
						return err
					}
					now, err = f.p.client.UpdateProfile(ctx, f.p.AccountID, old, next)
					return inWords(err)
				}
			},
			Done: func() {
				kit.Notify(f.p.cx, locales.Saved(f.p.cx))
				f.p.settle(now)
				f.done(now)
			}}
	})
}
