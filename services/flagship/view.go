package flagship

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Flagship apps with their feature flags, turns the flags on and off, and edits what they serve to whom. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the app with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the apps without one, the flags of an app, or one of its flags.
type route struct {
	flags *flags
	flag  *Flag
	// app is the one of a page that is not open yet.
	app App
}

// page is the view's state: the apps, and the dialog that names one.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	apps    *core.Resource[[]App]
	query   *core.Signal[string]
	confirm *kit.Confirm

	naming  *core.Signal[bool]
	renamed *core.Signal[App]
	name    *core.Signal[string]
	// saved receives the app of the dialog as Cloudflare then keeps it.
	saved func(App)
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), naming: core.NewSignal(cx, false), renamed: core.NewSignal(cx, App{}), name: core.NewSignal(cx, "")}
	p.apps = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]App, error) {
		return p.client.Apps(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.apps, func(a App) route { return route{app: a} }), func(r route) kit.Item {
		if r.flags != nil {
			return kit.Item{ID: r.flags.id, Name: r.flags.app.Get().Name}
		}
		return kit.Item{ID: r.app.ID, Name: r.app.Name}
	}, func(r route) { p.openApp(r.app) })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.flag != nil:
			return newDetail(r.flags, cx, *r.flag).screen(cx)
		case r.flags != nil:
			return r.flags.screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.appForm(), p.confirm}}
}

func noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.NewApp(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		p.nameApp(App{}, func(a App) { p.openApp(a) })
	}})
	body := kit.Async[[]App]{Resource: p.apps, IsEmpty: func(l []App) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Flag, Title: locales.NoApps(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []App) core.Node {
			shown := func() []App {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(a App) bool { return !kit.Matches(q, a.Name, a.ID) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterApps(cx))),
				kit.Table[App]{TestID: "app", Label: locales.Apps(cx), Rows: shown, Key: func(a App) string { return a.ID }, OnOpen: p.openApp, Empty: noMatch(cx),
					Columns: []kit.Column[App]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(a App) string { return a.Name }), Text: func(a App) string { return a.Name }},
						{Title: locales.Id(cx), Flex: 3, Wide: true, Mono: true, Text: func(a App) string { return a.ID }},
						{Title: locales.Changed(cx), Width: 120, Trailing: true, Compare: kit.ByTime(func(a App) time.Time { return a.Updated }), Text: func(a App) string { return kit.Ago(cx, a.Updated) }},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "flagship", Body: body, Actions: []core.Node{kit.Refresh(cx, p.apps.Loading, p.apps.Refetch), kit.DashboardMenu(cx, kit.DashFlagship.In(p.AccountID)), add}}.Screen(cx)
}

func (p *page) openApp(a App) { p.nav.Push(route{flags: newFlags(p, a)}) }

// nameApp opens the dialog that creates an app, or renames a when it has an ID.
func (p *page) nameApp(a App, saved func(App)) {
	p.saved = saved
	p.renamed.Set(a)
	p.name.Set(a.Name)
	p.naming.Set(true)
}

// nameField is a field of a name such as Cloudflare takes.
func nameField(cx *core.Scope, label string, value *core.Signal[string], in ui.Input) core.Node {
	in.MaxLength, in.Invalid = MaxName, func() bool { return value.Get() != "" && !ValidName(value.Get()) }
	f := kit.TextField(label, value, in)
	f.Rule = locales.BadName(cx)
	return f
}

func (p *page) appForm() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.renamed.Get()
		title, action := locales.NewApp(cx), locales.Create(cx)
		if old.ID != "" {
			title, action = locales.RenameApp(cx), locales.Rename(cx)
		}
		var result App
		return kit.Form{Open: p.naming, Title: title, Action: action, TestID: "app-form", Reload: p.apps.Refetch,
			Fields: []core.Node{nameField(cx, locales.Name(cx), p.name, ui.Input{AutoFocus: true, Placeholder: "checkout-service", TestID: "app-name"})},
			Valid:  func() bool { return ValidName(p.name.Get()) && p.name.Get() != old.Name },
			Submit: func() func(ctx context.Context) error {
				name := p.name.GetUntracked()
				return func(ctx context.Context) (err error) {
					if old.ID == "" {
						result, err = p.client.CreateApp(ctx, p.AccountID, name)
					} else {
						result, err = p.client.RenameApp(ctx, p.AccountID, old.ID, name)
					}
					return err
				}
			},
			Done: func() {
				p.apps.Refetch()
				p.saved(result)
			}}
	})
}

// flags is the page of an app and its flags.
type flags struct {
	*page
	app  *core.Signal[App]
	id   string
	list *core.Resource[[]Flag]
	find *core.Signal[string]
	task *kit.Task
	form *flagForm
}

func newFlags(p *page, a App) *flags {
	return &flags{page: p, id: a.ID, app: core.NewSignal(p.cx, a)}
}

func (f *flags) screen(cx *core.Scope) base.NavPage {
	f.find, f.task = core.NewSignal(cx, ""), kit.NewTask(cx)
	f.list = kit.NewResource(cx, f.Session, f.AccountID+"/"+f.id, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Flag, error) {
		return f.client.Flags(ctx, f.AccountID, f.id)
	})
	f.form = newFlagForm(f, cx)
	add := kit.New(ui.Button{TextFunc: func() string {
		if cx.Env().Window().Width < kit.CompactWidth {
			return locales.NewShort(cx)
		}
		return locales.NewFlag(cx)
	}, Label: locales.NewFlag(cx), Icon: lucide.Plus, TestID: "add-flag", OnPress: func() {
		f.form.open(Flag{Type: Boolean, Enabled: true, Default: "off", Variations: []Variation{{Name: "off", Value: "false"}, {Name: "on", Value: "true"}}}, f.list.Refetch, func(made Flag) { f.nav.Push(route{flags: f, flag: &made}) })
	}})
	body := kit.Async[[]Flag]{Resource: f.list, IsEmpty: func(l []Flag) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Flag, Title: locales.NoFlags(cx), TestID: "no-flags"},
		Then: func(cx *core.Scope, get func() []Flag) core.Node {
			shown := func() []Flag {
				q := f.find.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(o Flag) bool { return !kit.Matches(q, o.Key, o.Description) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, f.find, locales.FilterFlags(cx))),
				kit.Table[Flag]{TestID: "flag", Label: locales.Flags(cx), Rows: shown, Key: func(o Flag) string { return o.Key }, OnOpen: func(o Flag) { f.nav.Push(route{flags: f, flag: &o}) }, Empty: noMatch(cx),
					Acts: func(o Flag) []kit.Act {
						return []kit.Act{kit.Switching(cx, o.Enabled, func(on bool) { f.turn(o.Key, on, nil, nil) })}
					},
					Columns: []kit.Column[Flag]{
						{Title: locales.Flag(cx), Flex: 2, Compare: kit.ByText(func(o Flag) string { return o.Key }), Text: func(o Flag) string { return o.Key }},
						{Title: locales.Serves(cx), Flex: 2, Text: func(o Flag) string { return servesText(cx, o) }},
						{Title: locales.Description(cx), Flex: 3, Wide: true, Text: func(o Flag) string { return o.Description }},
						{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(o Flag) string { return kit.OnOff(cx, o.Enabled) }, Cell: func(cx *core.Scope, row func() Flag) core.Node {
							return ui.Switch{LabelFunc: func() string { return row().Key }, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, Disabled: f.task.Busy, TestID: "flag-enabled", OnChange: func(on bool) { f.turn(core.Untracked(cx, row).Key, on, nil, nil) }}
						}},
					}})
		}}
	return kit.Page{TitleFunc: func() string { return f.app.Get().Name }, Back: func() { f.nav.Pop(1) }, TestID: "flags-page", Body: core.Group{body, f.form},
		Actions: []core.Node{kit.Refresh(cx, f.list.Loading, f.list.Refetch), f.menu(cx), add}}.Screen(cx)
}

func (f *flags) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.CopyId(cx), Icon: lucide.Copy, TestID: "copy-id", OnSelect: func() {
			cx.SetClipboard(f.id)
			kit.Notify(f.page.cx, locales.Copied(f.page.cx))
		}},
		ui.MenuItem{Text: locales.RenameApp(cx), Icon: lucide.Pencil, TestID: "rename", OnSelect: func() {
			f.nameApp(f.app.GetUntracked(), func(a App) { f.app.Set(a) })
		}},
		kit.InDashboard(cx, kit.DashFlagship.In(f.AccountID)),
		ui.MenuItem{Text: locales.DeleteApp(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-app", OnSelect: func() {
			name := f.app.GetUntracked().Name
			f.confirm.AskTyped(name, locales.DeleteTitle(f.page.cx, name), locales.DeleteAppText(f.page.cx), kit.DeleteLabel(f.page.cx), func(ctx context.Context) error { return f.client.DeleteApp(ctx, f.AccountID, f.id) }, func() {
				kit.Notify(f.page.cx, locales.AppDeleted(f.page.cx))
				f.apps.Refetch()
				f.nav.Remove(func(r route) bool { return r.flags == f })
			})
		}})
}

// servesText is what a flag comes to for most.
func servesText(cx *core.Scope, f Flag) string {
	if !f.Enabled || len(f.Rules) == 0 {
		return f.Default
	}
	return locales.ServesRules(cx, len(f.Rules), f.Default)
}

// put shows now, which a change answered with, among the app's flags.
func (f *flags) put(now Flag) {
	list := core.Untracked(f.page.cx, func() []Flag { l, _ := f.list.Get(); return slices.Clone(l) })
	if i := slices.IndexFunc(list, func(o Flag) bool { return o.Key == now.Key }); i >= 0 {
		list[i] = now
		kit.Settle(f.page.cx, f.list, list)
	}
}

// turn switches a flag on or off, and shows it at once. done, when set, receives the flag as it then is, and failed runs when Cloudflare refused.
func (f *flags) turn(key string, on bool, done func(Flag), failed func()) {
	if core.Untracked(f.page.cx, f.task.Busy) {
		return
	}
	list := core.Untracked(f.page.cx, func() []Flag { l, _ := f.list.Get(); return slices.Clone(l) })
	if i := slices.IndexFunc(list, func(o Flag) bool { return o.Key == key }); i >= 0 {
		list[i].Enabled = on
		f.list.Mutate(list)
	}
	var now Flag
	f.task.Run(func(ctx context.Context) (err error) {
		if now, err = f.client.Switch(ctx, f.AccountID, f.id, key, on); err != nil {
			// What shows is what was asked for.
			f.page.cx.Post(func() {
				f.list.Refetch()
				if failed != nil {
					failed()
				}
			})
		}
		return err
	}, func() {
		f.put(now)
		if done != nil {
			done(now)
		}
	})
}

func typeText(cx *core.Scope, t Type) string {
	switch t {
	case Boolean:
		return locales.Boolean(cx)
	case String:
		return locales.Text(cx)
	case Number:
		return locales.Number(cx)
	case JSON:
		return "JSON"
	}
	return cmp.Or(string(t), "–")
}
