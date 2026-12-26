package access

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// form is a page that edits something: its title, a button that saves, and what leaving asks.
type form struct {
	*page
	cx      *core.Scope
	title   string
	changed func() bool
	valid   func() bool
	// save reads the fields and returns the request to make, and what to do once it succeeded and the page is gone.
	save func() (work func(ctx context.Context) error, done func())
	// remove, when set, asks to delete what the form edits.
	remove func()
	// reload loads the list of what the form edits.
	reload func()
	saving *kit.Task
	testID string
	// gone is set once the page is.
	gone bool
}

func (f *form) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.nav.Pop(1)
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, func() {
		// A save that was under way may have closed the page while the question stood.
		if f.gone {
			return
		}
		unsure := f.saving.Unsure()
		f.nav.Pop(1)
		if unsure {
			f.reload()
		}
	})
}

func (f *form) submit() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	work, done := f.save()
	f.saving.RunQuiet(work, func() {
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.nav.Pop(1)
		done()
	})
}

func (f *form) screen(cx *core.Scope, fields ...core.Node) base.NavPage {
	f.saving = kit.NewTask(cx)
	cx.Cleanup(func() { f.gone = true })
	var actions []core.Node
	if f.remove != nil {
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: f.remove, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.submit, TestID: "form-save"})
	fields = append([]core.Node{core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
	}}}, fields...)
	return kit.Page{Title: f.title, Body: kit.Scroll(fields...), Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: f.testID}.Screen(cx)
}

// typed is text without the spaces around it, or was when nobody touched it.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// toggle is a switch with its words before it.
func toggle(on *core.Signal[bool], text, testID string) core.Node {
	return core.HStack(core.Style{Gap: 12}, ui.Switch{Label: text, Checked: on.Get, OnChange: on.Set, TestID: testID}, core.Text{Content: text, Style: ui.TypeBody})
}

// selectStyle is the width of a choice on a page.
var selectStyle = core.Style{Width: core.Pct(100), MaxWidth: core.Pt(280)}

// appForm is the page that adds and edits an application.
type appForm struct {
	form
	old   App
	saved func(App)

	kind, name, session *core.Signal[string]
	hosts               *kit.Tags
	privates            *privateHosts
	// address and logo are a bookmark's.
	address, logo *core.Signal[string]
	signOn        *signOnFields
	// anyMethod is whether every login method of the account will do; chosen are the ones when not.
	anyMethod          *core.Signal[bool]
	chosen             *core.Signal[[]string]
	redirect, launcher *core.Signal[bool]
	policies           *core.Signal[[]Policy]
}

func publicHosts(a App) []string {
	var list []string
	for _, d := range a.Destinations {
		if d.Type == Public {
			list = append(list, d.Address)
		}
	}
	return list
}

func newAppForm(p *page, cx *core.Scope, a App, saved func(App)) *appForm {
	p.want(tabPolicies, tabGroups, tabTokens, tabMethods)
	list := func(of []string) *core.Signal[[]string] { return core.NewSignalFunc(cx, of, slices.Equal[[]string]) }
	if a.ID == "" {
		a.SignOn = SignOn{Protocol: OIDC, Scopes: scopes, NameID: "email"}
	}
	f := &appForm{form: form{page: p, cx: cx, title: locales.AddApp(cx), testID: "app-form", reload: p.apps.Refetch}, old: a, saved: saved, kind: core.NewSignal(cx, a.Type), name: core.NewSignal(cx, a.Name), session: core.NewSignal(cx, a.Session), address: core.NewSignal(cx, a.Domain), logo: core.NewSignal(cx, a.Logo), privates: newPrivateHosts(cx, a), signOn: newSignOnFields(cx, a), hosts: kit.NewTags(cx, publicHosts(a), func(tags, before []string) []string { return cleaned(tags, before, cleanAddress) }),
		anyMethod: core.NewSignal(cx, len(a.LoginMethods) == 0), chosen: list(a.LoginMethods), redirect: core.NewSignal(cx, a.AutoRedirect), launcher: core.NewSignal(cx, a.Launcher), policies: core.NewSignalFunc(cx, a.Policies, nil)}
	if a.ID != "" {
		f.title = locales.EditApp(cx)
	}
	f.changed = func() bool { return !sameApp(f.next(), f.old) }
	f.valid = func() bool {
		next := f.next()
		if next.Name == "" {
			return false
		}
		switch next.Type {
		case Bookmark:
			return next.Domain != "" && !f.badAddress() && !f.badLogo()
		case SaaS:
			if !f.signOn.valid(next) {
				return false
			}
		default:
			if len(next.Destinations) == 0 || f.bad(f.hosts.Get()) != "" || !f.privates.valid() {
				return false
			}
		}
		return f.anyMethod.Get() || len(f.chosen.Get()) > 0
	}
	f.save = f.request
	return f
}

// cleanAddress is a hostname and path as typed or pasted, without what a URL has around them.
func cleanAddress(text string) string {
	text = strings.TrimSpace(text)
	if _, rest, ok := strings.Cut(text, "://"); ok {
		text = rest
	}
	host, path, _ := strings.Cut(text, "/")
	return strings.TrimSuffix(strings.ToLower(strings.TrimSuffix(input.ASCII(input.Narrow(host)), "."))+"/"+path, "/")
}

// cleaned is tags with clean applied to those that were not there before: rewriting one that was would make it another item, without its settings.
func cleaned(tags, before []string, clean func(string) string) []string {
	var list []string
	for _, t := range tags {
		if !slices.Contains(before, t) {
			t = clean(t)
		}
		if t != "" && !slices.Contains(list, t) {
			list = append(list, t)
		}
	}
	return list
}

func validAddress(text string) bool {
	host, path, _ := strings.Cut(text, "/")
	return isDomain(strings.ReplaceAll(host, "*", "x")) && !strings.ContainsAny(path, " \t?#")
}

// bad is the first of hosts Access would refuse, but for those the application already has.
func (f *appForm) bad(hosts []string) string {
	was := publicHosts(f.old)
	for _, h := range hosts {
		if !validAddress(h) && !slices.Contains(was, h) {
			return h
		}
	}
	return ""
}

// badAddress reports whether a bookmark's address is one nobody can open.
func (f *appForm) badAddress() bool {
	v := typed(f.address.Get(), f.old.Domain)
	return v != "" && v != f.old.Domain && !isURL(v) && !validAddress(v)
}

func (f *appForm) badLogo() bool {
	v := typed(f.logo.Get(), f.old.Logo)
	// Cloudflare shows none that comes over plain HTTP.
	return v != "" && v != f.old.Logo && !(isURL(v) && strings.HasPrefix(strings.ToLower(v), "https:"))
}

// next is the application the fields describe.
func (f *appForm) next() App {
	a := f.old
	a.Type, a.Name, a.Launcher, a.Policies = f.kind.Get(), typed(f.name.Get(), a.Name), f.launcher.Get(), f.policies.Get()
	switch a.Type {
	case Bookmark:
		a.Domain, a.Logo = typed(f.address.Get(), a.Domain), typed(f.logo.Get(), a.Logo)
		return a
	case SaaS:
		a.SignOn = f.signOn.next()
	default:
		a.Session = f.session.Get()
		if hosts := f.hosts.Get(); !slices.Equal(hosts, publicHosts(a)) {
			a.Destinations = withHosts(a.Destinations, hosts)
		}
		if privates := f.privates.next(); !sameSet(keys(privates), keys(privateHostsOf(a))) {
			a.Destinations = withPrivates(a.Destinations, privates)
		}
	}
	a.LoginMethods = nil
	if !f.anyMethod.Get() {
		a.LoginMethods = f.chosen.Get()
	}
	a.AutoRedirect = f.redirect.Get() && len(a.LoginMethods) == 1
	return a
}

// withHosts is list with these public destinations in place of its own. One that stays keeps its settings, and so do the other types.
func withHosts(list []Destination, hosts []string) []Destination {
	var out []Destination
	for _, h := range hosts {
		i := slices.IndexFunc(list, func(d Destination) bool { return d.Type == Public && d.Address == h })
		if i < 0 {
			out = append(out, Destination{Type: Public, Address: h})
			continue
		}
		out = append(out, list[i])
	}
	for _, d := range list {
		if d.Type != Public {
			out = append(out, d)
		}
	}
	return out
}

func sameApp(a, b App) bool {
	return a.Name == b.Name && a.Session == b.Session && a.Launcher == b.Launcher && a.AutoRedirect == b.AutoRedirect && slices.Equal(a.LoginMethods, b.LoginMethods) &&
		a.Domain == b.Domain && a.Logo == b.Logo && a.SignOn.same(b.SignOn) && slices.Equal(publicHosts(a), publicHosts(b)) && sameSet(keys(privateHostsOf(a)), keys(privateHostsOf(b))) && slices.Equal(policyIDs(a.Policies), policyIDs(b.Policies))
}

// mergeApp puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func mergeApp(now *App, old, next App) bool {
	lists := func(now, old, next []string, take func()) bool {
		if slices.Equal(next, old) || slices.Equal(next, now) {
			return true
		}
		if !slices.Equal(now, old) {
			return false
		}
		take()
		return true
	}
	private := func() bool {
		is, was, wanted := privateHostsOf(*now), privateHostsOf(old), privateHostsOf(next)
		if sameSet(keys(wanted), keys(was)) || sameSet(keys(wanted), keys(is)) {
			return true
		}
		if !sameSet(keys(is), keys(was)) {
			return false
		}
		now.Destinations = withPrivates(now.Destinations, wanted)
		return true
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.Domain, old.Domain, next.Domain) && set(&now.Logo, old.Logo, next.Logo) && now.SignOn.merge(old.SignOn, next.SignOn) && private() && set(&now.Session, old.Session, next.Session) && set(&now.Launcher, old.Launcher, next.Launcher) && set(&now.AutoRedirect, old.AutoRedirect, next.AutoRedirect) &&
		lists(now.LoginMethods, old.LoginMethods, next.LoginMethods, func() { now.LoginMethods = next.LoginMethods }) &&
		lists(publicHosts(*now), publicHosts(old), publicHosts(next), func() { now.Destinations = withHosts(now.Destinations, publicHosts(next)) }) &&
		lists(policyIDs(now.Policies), policyIDs(old.Policies), policyIDs(next.Policies), func() {
			// Those of the application's own go back whole, so as they are now.
			list := slices.Clone(next.Policies)
			for i, p := range list {
				if at := slices.IndexFunc(now.Policies, func(o Policy) bool { return o.ID == p.ID }); at >= 0 {
					list[i] = now.Policies[at]
				}
			}
			now.Policies = list
		})
}

func (f *appForm) request() (func(ctx context.Context) error, func()) {
	next, changed := core.Untracked(f.cx, f.next), locales.Changed(f.cx)
	if f.old.ID == "" && next.Type != SelfHosted {
		// Only the form of a self-hosted one shows how long a sign-in lasts.
		next.Session = ""
	}
	var kept App
	return func(ctx context.Context) (err error) {
			if f.old.ID == "" {
				kept, err = f.client.CreateApp(ctx, f.AccountID, next)
				return err
			}
			kept, err = f.client.UpdateApp(ctx, f.AccountID, f.old.ID, func(now *App) error {
				if !mergeApp(now, f.old, next) {
					return errors.New(changed)
				}
				return nil
			})
			return err
		}, func() {
			kit.Put(f.page.cx, f.apps, kept, func(a App) string { return a.ID })
			f.apps.Refetch()
			// They say how many applications use them.
			f.page.policies.Refetch()
			secret := kept.SignOn.Secret
			kept.SignOn.Secret = ""
			f.saved(kept)
			if secret != "" {
				f.service.reveal(Secret{ServiceToken{Name: kept.Name, ClientID: kept.SignOn.ClientID}, secret})
			}
		}
}

func (f *appForm) screen(cx *core.Scope) base.NavPage {
	name := kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "app-name"})
	fields := []core.Node{name}
	if f.old.ID == "" {
		var types []ui.Option[string]
		for _, kind := range []string{SelfHosted, SaaS, Bookmark} {
			types = append(types, ui.Option[string]{Value: kind, Label: typeText(cx, kind), TestID: "type-" + kind})
		}
		fields = []core.Node{kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: types, Value: f.kind.Get, OnChange: f.kind.Set, Label: locales.Type(cx), Style: selectStyle, TestID: "app-type"}}, name}
	}
	fields = append(fields,
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.kind.Get() {
			case Bookmark:
				return f.bookmark(cx)
			case SaaS:
				return core.VStack(core.Style{Gap: 20}, f.signOn.fields(cx), f.methodsField(cx))
			}
			return f.hosted(cx)
		}),
		toggle(f.launcher, locales.Launcher(cx), "app-launcher"),
		core.Show{When: func() bool {
			return f.kind.Get() == SaaS && f.signOn.protocol.Get() == OIDC && (f.launcher.Get() || f.signOn.badLaunch())
		}, Then: f.signOn.launchField},
		f.policiesField(cx))
	return f.form.screen(cx, fields...)
}

// bookmark are the fields of a tile that leads elsewhere.
func (f *appForm) bookmark(cx *core.Scope) core.Node {
	address := kit.TextField(locales.Address(cx), f.address, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "https://wiki.example.com", TestID: "app-address", Invalid: f.badAddress})
	address.Rule = locales.BadUrl(cx)
	logo := kit.TextField(locales.LogoUrl(cx), f.logo, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "https://example.com/logo.png", TestID: "app-logo", Invalid: f.badLogo})
	logo.Rule = locales.BadUrl(cx)
	return core.VStack(core.Style{Gap: 20}, address, logo)
}

// hosted are the fields of a site or host with Access in front.
func (f *appForm) hosted(cx *core.Scope) core.Node {
	var others []string
	for _, d := range f.old.Destinations {
		if d.Type != Public && d.Type != Private {
			others = append(others, strings.TrimSpace(destinationText(cx, d.Type)+" "+d.Address))
		}
	}
	hosts := []core.Node{f.hosts.Input(ui.TagInput{Placeholder: "app.example.com/admin", Label: locales.Hosts(cx), TestID: "app-hosts", Style: core.Style{Width: core.Pct(100)}, RemoveLabel: func(h string) string { return locales.Remove(cx, h) }}),
		core.Show{When: func() bool { return f.bad(f.hosts.Entered()) != "" }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string { return locales.BadHost(cx, f.bad(f.hosts.Entered())) }, "bad-host")
		}}}
	if len(others) > 0 {
		hosts = append(hosts, core.Text{Content: locales.AlsoGuards(cx, strings.Join(others, ", ")), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "other-destinations"})
	}
	return core.VStack(core.Style{Gap: 20},
		kit.Field{Label: locales.Hosts(cx), Control: core.VStack(core.Style{Gap: 6}, hosts...)},
		f.privates,
		kit.Field{Label: locales.Session(cx), Control: ui.Select[string]{Options: durations(cx, sessions, f.old.Session), Value: f.session.Get, OnChange: f.session.Set, Label: locales.Session(cx), Placeholder: locales.Standard(cx), Style: selectStyle, TestID: "app-session"}},
		f.methodsField(cx))
}

func complaint(text func() string, testID string) core.Node {
	return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: testID}
}

// methodsField chooses who may vouch for the visitor: every login method of the account, or some.
func (f *appForm) methodsField(cx *core.Scope) core.Node {
	all := ui.Checkbox{Text: locales.AllMethods(cx), Checked: f.anyMethod.Get, OnChange: f.anyMethod.Set, TestID: "method-all"}
	some := core.Show{When: func() bool { return !f.anyMethod.Get() }, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 8, Padding: core.Edges{Left: 24}},
			kit.Async[[]LoginMethod]{Resource: f.page.methods, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, get func() []LoginMethod) core.Node {
				// A method that was deleted since stays a choice, to untick.
				ids := func() []string {
					var list []string
					for _, m := range get() {
						list = append(list, m.ID)
					}
					for _, id := range f.old.LoginMethods {
						if !slices.Contains(list, id) {
							list = append(list, id)
						}
					}
					return list
				}
				return core.VStack(core.Style{Gap: 8}, core.Each(ids, func(id string) string { return id }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
					id := core.Untracked(cx, item)
					return ui.Checkbox{TextFunc: func() string { return f.nameOf(cx, LoggedInWith, id) }, Checked: func() bool { return slices.Contains(f.chosen.Get(), id) }, TestID: "method",
						OnChange: func(on bool) {
							list := slices.DeleteFunc(slices.Clone(f.chosen.GetUntracked()), func(o string) bool { return o == id })
							if on {
								list = append(list, id)
							}
							f.chosen.Set(list)
						}}
				}))
			}},
			core.Show{When: func() bool { return len(f.chosen.Get()) == 1 }, Then: func(cx *core.Scope) core.Node {
				return toggle(f.redirect, locales.SkipChoice(cx), "app-redirect")
			}})
	}}
	return kit.Field{Label: locales.Methods(cx), Control: core.VStack(core.Style{Gap: 8}, all, some)}
}

// policiesField orders the application's policies, and adds and removes reusable ones.
func (f *appForm) policiesField(cx *core.Scope) core.Node {
	content := kit.Async[[]Policy]{Resource: f.page.policies, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, get func() []Policy) core.Node {
		// Policies of the application's own cannot stand beside reusable ones, and are not in the account's list.
		own := core.NewMemo(cx, func() bool {
			return slices.ContainsFunc(f.old.Policies, func(o Policy) bool {
				return !slices.ContainsFunc(get(), func(r Policy) bool { return r.ID == o.ID })
			})
		})
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if own.Get() {
				return core.VStack(core.Style{Gap: 8}, f.policyRows(false),
					core.Text{Content: locales.OwnPolicies(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "own-policies"})
			}
			options := func() []ui.Option[string] {
				var list []ui.Option[string]
				for _, o := range get() {
					if !slices.ContainsFunc(f.policies.Get(), func(p Policy) bool { return p.ID == o.ID }) {
						list = append(list, ui.Option[string]{Value: o.ID, Label: o.Name})
					}
				}
				return list
			}
			return core.VStack(core.Style{Gap: 8},
				core.Show{When: func() bool { return len(f.policies.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
					return f.policyRows(true)
				}, Else: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return noPolicies(cx, f.kind.Get()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "nobody"}
				}},
				core.Show{When: func() bool { return len(options()) > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.Select[string]{OptionsFunc: options, Value: func() string { return "" }, Placeholder: locales.AttachPolicy(cx), Label: locales.AttachPolicy(cx), Style: selectStyle, TestID: "attach",
						OnChange: func(id string) {
							list := core.Untracked(f.cx, get)
							if i := slices.IndexFunc(list, func(o Policy) bool { return o.ID == id }); i >= 0 {
								f.policies.Set(append(slices.Clone(f.policies.GetUntracked()), list[i]))
							}
						}}
				}})
		})
	}}
	return kit.Field{Label: locales.Policies(cx), Control: content}
}

// policyRows are the application's policies in their order, which reusable ones can leave.
func (f *appForm) policyRows(reusable bool) core.Node {
	return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 0)}, Children: []core.Node{
		core.Each(f.policies.Get, func(o Policy) string { return o.ID }, func(cx *core.Scope, item func() Policy, index func() int) core.Node {
			return f.policyRow(cx, item, index, reusable)
		})}}
}

func (f *appForm) policyRow(cx *core.Scope, item func() Policy, index func() int, reusable bool) core.Node {
	name := func() string { return cmp.Or(item().Name, item().ID) }
	move := func(by int) func() {
		return func() {
			list, i := slices.Clone(f.policies.GetUntracked()), core.Untracked(cx, index)
			if j := i + by; j >= 0 && j < len(list) {
				list[i], list[j] = list[j], list[i]
				f.policies.Set(list)
			}
		}
	}
	row := []core.Node{
		core.Text{ContentFunc: func() string { return strconv.Itoa(index() + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(18)})},
		core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "attached"},
		actionBadge(cx, func() string { return item().Action }),
		ui.IconButton{Icon: lucide.ArrowUp, LabelFunc: func() string { return locales.MoveUp(cx, name()) }, Disabled: func() bool { return index() == 0 }, OnPress: move(-1), TestID: "attached-up"},
		ui.IconButton{Icon: lucide.ArrowDown, LabelFunc: func() string { return locales.MoveDown(cx, name()) }, Disabled: func() bool { return index() >= len(f.policies.Get())-1 }, OnPress: move(1), TestID: "attached-down"},
	}
	if reusable {
		row = append(row, ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name()) }, TestID: "attached-remove", OnPress: func() {
			f.policies.Set(slices.Delete(slices.Clone(f.policies.GetUntracked()), core.Untracked(cx, index), core.Untracked(cx, index)+1))
		}})
	}
	return core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 10, Right: 6}, MinHeight: core.Pt(40)}, row...)
}
