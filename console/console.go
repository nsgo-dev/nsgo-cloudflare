// Package console is a whole Cloudflare client as one view: an account's services in a sidebar beside the one selected. SignIn asks for the credentials it needs. An app that needs only some of them lists those in View.Services, or shows a service's own View and links nothing else.
package console

import (
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Service is a destination of the console's sidebar. An app adds its own beside this package's.
type Service struct {
	// ID names it in View.Selected and Place.
	ID string
	// Section and Title are its group's and its own words, read again as the language changes. Neighbours with the same section share its heading, and services without one have none.
	Section, Title func(cx *core.Scope) string
	// Icon stands before the title, nothing when nil.
	Icon func() *core.SVG
	// Permissions are those an API token needs for all it does, as far as Cloudflare's token form can be asked for them. TokenURL and SignIn ask for them.
	Permissions []Permission
	// View shows it for an account, filling the page; it and Title are required. An app's own starts with a Page, or with a title bar of its own that shows Back's way out: in a narrow window nothing else leads to the sidebar.
	View func(s *session.Session, account session.Account) core.Node

	// items lists what the service has in an account, for the finder, and pages are what each of it opens, where they are places of their own.
	items func(ctx context.Context, s *session.Session, account string) ([]kit.Item, error)
	pages []zones.Page
}

// View is the console. It fills what holds it, and shows one column at a time in a narrow window. With a session that is read-only it leaves out the buttons that add something, and its forms only show what they hold.
type View struct {
	Session *session.Session
	// Services are the sidebar's: Services() when nil, and none when empty. ServicesFunc replaces them and may change while the console shows, as when the user orders them: the page in front stays while its service is among them.
	Services     []Service
	ServicesFunc func() []Service
	// Selected and Account are the service's and the account's IDs, kept by the app when set, as to open where the user left; the console keeps its own otherwise.
	Selected, Account *core.Signal[string]
	// Place is where the user is, more exactly than Selected, which follows it. An app that sets it leads there, to another account by setting Account in the same Batch; it asks with a Leaver of its own before that when something may be lost.
	Place *core.Signal[Place]
	// Link, when set, is the address that brings the app's users back to a place in an account, for the menus of the pages to copy. It is in the app's own URL scheme.
	Link func(account string, place Place) string
	// Marks, when set, keeps what the user pins and had open lately, which the sidebar and the finder then show.
	Marks Keeper
	// OnEnded, when set, hears as something ends that takes long, for the app to tell a user who is elsewhere. It hears only of what the console shows or does: a deployment, a build or a tunnel of a page the user left is no longer followed.
	OnEnded func(Ended)
	// Watching reports whether OnEnded is wanted now, always when nil. While it is and the window is not in front, the tunnels that show are asked for once a minute, which nothing else does.
	Watching func() bool
	// Opened has a narrow window start with the selected service, and not with the sidebar.
	Opened bool
	// Footer stands under the sidebar's items, such as the app's settings, and under what shows instead while the accounts load or cannot be read.
	Footer []core.Node
	// Back, when set, leads out of the console, by a button before the account and by the system's back where nothing inside takes it. The console asks first when something would be lost.
	Back   func()
	TestID string

	// detail reports whether a narrow window shows the service rather than the sidebar.
	detail *core.Signal[bool]
	// first is the place as the console was built. Another one by the time it shows was asked for meanwhile.
	first Place
}

// Place is somewhere in the console.
type Place struct {
	// Service is a Service's ID.
	Service string `json:"service,omitempty"`
	// Item is what is open of the service, as its view's Item takes it, empty for the service's first page.
	Item string `json:"item,omitempty"`
	// Page is the page open of an item that has places of its own, a website's, by its ID.
	Page string `json:"page,omitempty"`
}

// Hold says that a service's view, whose scope is cx, loses something by going away while lost holds, such as text not saved. The console then asks before it shows another service or account.
func Hold(cx *core.Scope, lost func() bool) { kit.Hold(cx, lost) }

// Ended is something the user waited for that came to its end, or that stopped working: a deployment, a build, an upload, an import, an export or a tunnel.
type Ended struct {
	// Service and Account are the IDs of where it is, for Selected and Account to open.
	Service, Account string
	// ID is the thing's, the same however often its end is told, as for the notification of one to replace the other.
	ID string
	// Title and Detail say what ended and how, in the user's language.
	Title, Detail string
	Failed        bool
}

// watch has the service tell OnEnded.
func (v View) watch(cx *core.Scope, service, account string) {
	if v.OnEnded == nil {
		return
	}
	kit.ProvideWatch(cx, &kit.Watch{
		Tell: func(e kit.Ended) {
			v.OnEnded(Ended{Service: service, Account: account, ID: e.ID, Title: e.Title, Detail: e.Detail, Failed: e.Failed})
		},
		Away: func() bool {
			return cx.Env().Lifecycle() != core.LifecycleActive && (v.Watching == nil || v.Watching())
		},
	})
}

// ServiceShortcut is the key that shows the service i of View.Services, counted from zero, empty after the ninth: for the menu of an app that shows them there too, which then gets the key.
func ServiceShortcut(i int) string {
	if i < 0 || i > 8 {
		return ""
	}
	return "mod+" + strconv.Itoa(i+1)
}

// compactWidth is the window's width below which the sidebar and the service show one at a time.
const compactWidth core.Points = 720

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node {
	if v.Session.ReadOnly() {
		kit.ReadOnlyKey.Provide(cx, true)
	}
	if v.ServicesFunc == nil {
		services := v.Services
		if services == nil {
			services = Services()
		}
		v.ServicesFunc = func() []Service { return services }
	}
	if v.Place == nil {
		v.Place = core.NewSignal(cx, Place{})
	}
	if at, selected := v.Place, v.Selected; selected != nil {
		if at.GetUntracked().Service == "" {
			at.Set(Place{Service: selected.GetUntracked()})
		}
		cx.Effect(func() { selected.Set(at.Get().Service) })
		cx.Effect(func() {
			if id := selected.Get(); id != at.GetUntracked().Service {
				at.Set(Place{Service: id})
			}
		})
	}
	if v.Account == nil {
		v.Account = core.NewSignal(cx, "")
	}
	v.detail = core.NewSignal(cx, v.Opened)
	kit.ProvideMemory(cx)
	return kit.Root(cx, v.build)
}

func (v View) build(cx *core.Scope) core.Node {
	v.first = v.Place.GetUntracked()
	accounts := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]session.Account, error) {
		return v.Session.Accounts(ctx)
	})
	found := func() bool {
		l, ok := accounts.Get()
		return ok && len(l) > 0 && accounts.State() != core.ResourceErrored
	}
	leaver := NewLeaver(cx)
	back := v.Back
	if back != nil {
		v.Back = func() { leaver.Ask(back) }
		cx.OnBackPress(func() bool {
			v.Back()
			return true
		})
	}
	return core.VStack(ui.FillRest, leaver,
		// Without accounts there is no sidebar to have the way out.
		core.Show{When: func() bool { return v.Back != nil && !found() }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Padding: core.All(12), PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}}, kit.BackButton(cx, v.Back, "back"))
		}},
		kit.Async[[]session.Account]{Resource: accounts, IsEmpty: func(l []session.Account) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.UserX, Title: locales.NoAccount(cx), TestID: "no-account"},
			Then: func(cx *core.Scope, accounts func() []session.Account) core.Node {
				// This may come again, as for another language, and by then its last place is no longer one that was asked for meanwhile.
				cx.Cleanup(func() { v.first = v.Place.GetUntracked() })
				return v.split(cx, accounts, leaver.Ask)
			}},
		// The footer has the way to other credentials, which matters most when these reach nothing.
		core.Show{When: func() bool { return !found() }, Then: func(*core.Scope) core.Node { return v.footer() }})
}

func (v View) footer() core.Node {
	if len(v.Footer) == 0 {
		return nil
	}
	return core.HStack(core.Style{Padding: core.All(12), PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}, Gap: 4}, v.Footer...)
}

func (v View) split(cx *core.Scope, accounts func() []session.Account, leave func(func())) core.Node {
	account := core.NewMemo(cx, func() session.Account {
		all, want := accounts(), v.Account.Get()
		for _, a := range all {
			if a.ID == want {
				return a
			}
		}
		return all[0]
	})
	selected := core.NewMemo(cx, func() string {
		services, want := v.ServicesFunc(), v.Place.Get().Service
		for _, s := range services {
			if s.ID == want {
				return s.ID
			}
		}
		if len(services) == 0 {
			return ""
		}
		return services[0].ID
	})
	compact := core.NewMemo(cx, func() bool { return cx.Env().Window().Width < compactWidth })
	// In a narrow window the sidebar is the first page, and a service the one after it.
	detail := v.detail
	denied := newRefusals(cx, v.Session)
	kit.ProvideLeave(cx, &kit.Leave{When: func() bool { return compact.Get() && detail.Get() && !base.SplitViewNative(cx) }, Go: func() { detail.Set(false) }})
	// told is where the view in front is, or was led; the console leads to any other place. led counts those.
	told := v.Place.GetUntracked()
	// known is the place that needs no window made to show it: the one from before, and what the view in front told. The view of another service may be there by the time a new place is looked at, and told with it.
	known := told
	// of is the account whose service shows.
	var of string
	led := core.NewSignal(cx, 0)
	if told != v.first {
		detail.Set(true)
	}
	cx.Effect(func() {
		at := v.Place.Get()
		if at == known {
			return
		}
		known = at
		if at != told {
			led.Set(led.GetUntracked() + 1)
		}
		detail.Set(true)
	})
	pick := func(id string) {
		if id == selected.GetUntracked() {
			detail.Set(true)
			return
		}
		leave(func() {
			v.Place.Set(Place{Service: id})
			detail.Set(true)
		})
	}
	lead := func(id string, place Place) {
		if id == account.GetUntracked().ID && place == v.Place.GetUntracked() {
			detail.Set(true)
			return
		}
		leave(func() {
			cx.Batch(func() {
				v.Account.Set(id)
				v.Place.Set(place)
				detail.Set(true)
			})
		})
	}
	marks := &marker{cx: cx, keeper: v.Marks, account: func() string { return account.Get().ID }, place: v.Place.Get}
	if v.Marks != nil {
		kit.PinKey.Provide(cx, marks.pin())
	}
	kit.LeadKey.Provide(cx, &kit.Lead{To: func(service, item string) { lead(account.GetUntracked().ID, Place{Service: service, Item: item}) },
		Has: func(service string) bool {
			return slices.ContainsFunc(v.ServicesFunc(), func(s Service) bool { return s.ID == service })
		}})
	find := newFinder(cx, v, accounts, account.Get, lead, marks)
	var link func() string
	if v.Link != nil {
		link = func() string {
			at := v.Place.Get()
			if id := selected.Get(); at.Service != id {
				at = Place{Service: id}
			}
			return v.Link(account.Get().ID, at)
		}
		kit.LinkKey.Provide(cx, link)
	}
	kit.ProvideSwitcher(cx, &kit.Switcher{Pick: pick, Find: find.show, Link: link, ShowSidebar: func() { detail.Set(false) },
		Covers: func() bool { return compact.Get() && !detail.Get() && !base.SplitViewNative(cx) }})
	cx.Effect(func() {
		services := v.ServicesFunc()
		for i, s := range services[:min(len(services), 9)] {
			cx.OnKeyWith(ServiceShortcut(i), core.KeyOptions{YieldsToMenu: true, Title: func() string { return s.Title(cx) }}, func() { pick(s.ID) })
		}
	})
	return core.Group{find, ui.SplitView{TestID: v.TestID, HandleLabel: locales.ResizeSidebar(cx), CompactWidth: compactWidth, SidebarWidth: base.SplitColumnWidth{Min: 180, Ideal: 220, Max: 320},
		Visibility: func() base.ColumnVisibility {
			if compact.Get() && detail.Get() {
				return base.DetailOnly
			}
			return base.AllColumns
		},
		OnVisibilityChange: func(c base.ColumnVisibility) { detail.Set(c == base.DetailOnly) },
		Sidebar: v.sidebar(find.show, marks, accounts, account.Get, selected.Get, func(service string) bool { return denied.has(account.Get().ID, service) }, func(id string) {
			if place, ok := marks.placeOf(id); ok {
				lead(account.GetUntracked().ID, place)
				return
			}
			pick(id)
		}, func(id string) {
			if id != account.GetUntracked().ID {
				leave(func() {
					cx.Batch(func() {
						v.Account.Set(id)
						known = Place{Service: v.Place.GetUntracked().Service}
						v.Place.Set(known)
					})
				})
			}
		}),
		Detail: core.Dynamic(func(cx *core.Scope) core.Node {
			a, id := account.Get(), selected.Get()
			led.Get()
			return core.Untracked(cx, func() core.Node {
				at := v.Place.Get()
				if at.Service != id {
					at = Place{Service: id}
				}
				// With another account alone, what was open belongs to the one before, though this one may have something of the same name.
				quiet := of != "" && at == told && a.ID != of
				of, told = a.ID, at
				kit.VisitKey.Provide(cx, &kit.Visit{Item: at.Item, Page: at.Page, Quiet: quiet, Lists: func(items []kit.Item) { find.hear(a.ID, id, items) }, Gone: func() { marks.lose(at) }, Shows: func(i kit.Item) {
					now := Place{Service: id, Item: i.ID, Page: i.Page}
					if i.ID == "" && v.Place.GetUntracked().Service != id {
						// The service shows for want of one that was asked for.
						now = v.Place.GetUntracked()
					}
					told, known = now, now
					v.Place.Set(now)
					if i.ID != "" {
						marks.visit(Mark{now, i.Name})
					}
				}})
				for _, s := range v.ServicesFunc() {
					if s.ID == id {
						kit.ProvideGrant(cx, denied.grant(a.ID, s))
						v.watch(cx, s.ID, a.ID)
						return s.View(v.Session, a)
					}
				}
				return nil
			})
		}),
	}}
}

func (v View) sidebar(find func(), marks *marker, accounts func() []session.Account, account func() session.Account, selected func() string, refused func(service string) bool, pick, move func(string)) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		sections := func() []ui.SidebarSection {
			var sections []ui.SidebarSection
			for _, s := range v.ServicesFunc() {
				title := ""
				if s.Section != nil {
					title = s.Section(cx)
				}
				if len(sections) == 0 || sections[len(sections)-1].Title != title {
					sections = append(sections, ui.SidebarSection{Title: title})
				}
				last := &sections[len(sections)-1]
				last.Items = append(last.Items, ui.SidebarItem{ID: s.ID, Text: s.Title(cx), Icon: s.Icon, TestID: "service-" + s.ID, Trailing: refusedMark(cx, s, refused)})
			}
			if all := marks.sections(cx, v.ServicesFunc()); len(all) > 0 {
				at := 0
				if len(sections) > 0 && sections[0].Title == "" {
					at = 1
				}
				sections = slices.Insert(sections, at, all...)
			}
			return sections
		}
		top := core.Edges{Top: 12, Right: 12, Bottom: 12, Left: 12}
		var back core.Node
		if v.Back != nil {
			back = kit.BackButton(cx, v.Back, "back")
		}
		children := []core.Node{
			core.HStack(core.Style{Padding: top, PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}, Gap: 4, AlignItems: core.AlignCenter}, back,
				ui.Select[string]{Label: locales.Account(cx), TestID: "account", Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Value: func() string { return account().ID }, OnChange: move,
					OptionsFunc: func() []ui.Option[string] {
						all := accounts()
						options := make([]ui.Option[string], len(all))
						for i, a := range all {
							options[i] = ui.Option[string]{Value: a.ID, Label: a.Name}
						}
						return options
					}},
				ui.IconButton{Icon: lucide.Search, Label: locales.Find(cx), Shortcut: findShortcut, TestID: "find-anything", OnPress: find},
				accountInfo{session: v.Session, account: account}),
			core.View{Style: ui.FillRest, Children: []core.Node{ui.Sidebar{TestID: "services", SectionsFunc: sections, Selected: selected, OnSelect: pick}}},
		}
		return core.VStack(ui.FillRest, append(children, v.footer())...)
	})
}
