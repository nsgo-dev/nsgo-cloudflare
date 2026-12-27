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

// appForm is the page that adds and edits a self-hosted application.
type appForm struct {
	form
	old   App
	saved func(App)

	name, session *core.Signal[string]
	hosts         *kit.Tags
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
	f := &appForm{form: form{page: p, cx: cx, title: locales.AddApp(cx), testID: "app-form", reload: p.apps.Refetch}, old: a, saved: saved, name: core.NewSignal(cx, a.Name), session: core.NewSignal(cx, a.Session), hosts: kit.NewTags(cx, publicHosts(a), func(tags, before []string) []string { return cleaned(tags, before, cleanAddress) }),
		anyMethod: core.NewSignal(cx, len(a.LoginMethods) == 0), chosen: list(a.LoginMethods), redirect: core.NewSignal(cx, a.AutoRedirect), launcher: core.NewSignal(cx, a.Launcher), policies: core.NewSignalFunc(cx, a.Policies, nil)}
	if a.ID != "" {
		f.title = locales.EditApp(cx)
	}
	f.changed = func() bool { return !sameApp(f.next(), f.old) }
	f.valid = func() bool {
		next := f.next()
		return next.Name != "" && len(next.Destinations) > 0 && f.bad(f.hosts.Get()) == "" && (f.anyMethod.Get() || len(f.chosen.Get()) > 0)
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

// next is the application the fields describe.
func (f *appForm) next() App {
	a := f.old
	a.Name, a.Session, a.Launcher, a.Policies = typed(f.name.Get(), a.Name), f.session.Get(), f.launcher.Get(), f.policies.Get()
	if hosts := f.hosts.Get(); !slices.Equal(hosts, publicHosts(a)) {
		a.Destinations = withHosts(a.Destinations, hosts)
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
		slices.Equal(publicHosts(a), publicHosts(b)) && slices.Equal(policyIDs(a.Policies), policyIDs(b.Policies))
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
	return set(&now.Name, old.Name, next.Name) && set(&now.Session, old.Session, next.Session) && set(&now.Launcher, old.Launcher, next.Launcher) && set(&now.AutoRedirect, old.AutoRedirect, next.AutoRedirect) &&
		lists(now.LoginMethods, old.LoginMethods, next.LoginMethods, func() { now.LoginMethods = next.LoginMethods }) &&
		lists(publicHosts(*now), publicHosts(old), publicHosts(next), func() { now.Destinations = withHosts(now.Destinations, publicHosts(next)) }) &&
		lists(policyIDs(now.Policies), policyIDs(old.Policies), policyIDs(next.Policies), func() { now.Policies = next.Policies })
}

func (f *appForm) request() (func(ctx context.Context) error, func()) {
	next, changed := core.Untracked(f.cx, f.next), locales.Changed(f.cx)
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
			f.saved(kept)
		}
}

func (f *appForm) screen(cx *core.Scope) base.NavPage {
	var others []string
	for _, d := range f.old.Destinations {
		if d.Type != Public {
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
	return f.form.screen(cx,
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "app-name"}),
		kit.Field{Label: locales.Hosts(cx), Control: core.VStack(core.Style{Gap: 6}, hosts...)},
		kit.Field{Label: locales.Session(cx), Control: ui.Select[string]{Options: durations(cx, sessions, f.old.Session), Value: f.session.Get, OnChange: f.session.Set, Label: locales.Session(cx), Placeholder: locales.Standard(cx), Style: selectStyle, TestID: "app-session"}},
		f.methodsField(cx),
		toggle(f.launcher, locales.Launcher(cx), "app-launcher"),
		f.policiesField(cx),
	)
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

// policiesField orders the application's reusable policies, adds and removes them.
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
				return core.VStack(core.Style{Gap: 8},
					core.Text{Content: locales.OwnPolicies(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "own-policies"},
					kit.DashboardButton(cx, kit.DashApps.In(f.page.AccountID)))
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
					return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 0)}, Children: []core.Node{
						core.Each(f.policies.Get, func(o Policy) string { return o.ID }, f.policyRow)}}
				}, Else: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.NobodyIn(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "nobody"}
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

func (f *appForm) policyRow(cx *core.Scope, item func() Policy, index func() int) core.Node {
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
	return core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 10, Right: 6}, MinHeight: core.Pt(40)},
		core.Text{ContentFunc: func() string { return strconv.Itoa(index() + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(18)})},
		core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "attached"},
		actionBadge(cx, func() string { return item().Action }),
		ui.IconButton{Icon: lucide.ArrowUp, LabelFunc: func() string { return locales.MoveUp(cx, name()) }, Disabled: func() bool { return index() == 0 }, OnPress: move(-1), TestID: "attached-up"},
		ui.IconButton{Icon: lucide.ArrowDown, LabelFunc: func() string { return locales.MoveDown(cx, name()) }, Disabled: func() bool { return index() >= len(f.policies.Get())-1 }, OnPress: move(1), TestID: "attached-down"},
		ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name()) }, TestID: "attached-remove", OnPress: func() {
			f.policies.Set(slices.Delete(slices.Clone(f.policies.GetUntracked()), core.Untracked(cx, index), core.Untracked(cx, index)+1))
		}},
	)
}
