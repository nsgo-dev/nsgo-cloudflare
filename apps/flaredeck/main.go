// Command flaredeck is a Cloudflare client for desktops and phones: the console of package console behind a sign-in that keeps the credentials in the system's keychain.
package main

import (
	"context"
	"net/http"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(1120, 720)) }

// state is what the app's window and menu share.
type state struct {
	app    *core.Scope
	config session.Config
	// secrets is the system's keychain, and turn closes once what was last asked of it is done.
	secrets keychain
	turn    chan struct{}
	// logins are the saved sign-ins, opened the sessions of those used since the launch, which need the keychain no more, and asked counts what the window was asked to show.
	logins       *core.Signal[logins]
	loginsStored *core.Persisted[logins]
	opened       map[string]*session.Session
	asked        int
	// session is who is signed in, nil at the sign-in page; demo says it is the sample account's.
	session *core.Signal[*session.Session]
	demo    *core.Signal[bool]
	// loading holds the first view back until the keychain answered.
	loading *core.Signal[bool]
	// notice is what the app says once about the keychain, such as that it refused the credentials.
	notice *core.Signal[string]
	// incidents are those that Cloudflare works on, and known the IDs of those that the user closed.
	incidents *core.Signal[[]incident]
	known     *core.Signal[[]string]
	// holds is what the console would lose by going away, which confirm asks about before the user signs out.
	holds   *kit.Holds
	confirm *kit.Confirm

	// commands are what the menu has of the console's own actions.
	commands *kit.Commands
	// all are the services there are, which sidebar arranges, and opening says that the next console starts with the page of start rather than with the sidebar.
	all     []console.Service
	opening bool

	selected, account *core.Signal[string]
	// settingsOpen and category are whether the settings show, and which.
	settingsOpen *core.Signal[bool]
	category     *core.Signal[string]
	// spoken counts the languages chosen in the settings, each of which builds the console anew.
	spoken *core.Signal[int]
	// appearance is one of appearances, language one of languages, and start the ID of the service to open with: "" is the system's, and for start the last one.
	appearance, language, start preference[string]
	sidebar                     preference[arrangement]
	lock                        lock
	proxy                       *proxy
}

// App runs once as the app starts.
func App(app *core.Scope) {
	s := open(app, session.Config{}, app.Secrets())
	s.followStatus(&http.Client{Transport: s.proxy.road})
}

// keychain is what the app uses of core.Secrets.
type keychain interface {
	Get(account string) (string, bool, error)
	Set(account, value string) error
	Delete(account string) error
}

// open starts the app with sessions of config and the credentials of secrets, a fake's in tests.
func open(app *core.Scope, config session.Config, secrets keychain) *state {
	app.SetTheme(theme())
	selected := core.NewPersisted(app, "console.service", "", core.PersistOptions{})
	account := core.NewPersisted(app, "console.account", "", core.PersistOptions{})
	saved := core.NewPersisted(app, "logins", logins{}, core.PersistOptions{})
	s := &state{app: app, config: config, secrets: secrets, session: core.NewSignal[*session.Session](app, nil), demo: core.NewSignal(app, false), loading: core.NewSignal(app, true), notice: core.NewSignal(app, ""), incidents: core.NewSignalFunc[[]incident](app, nil, nil), known: core.NewSignalFunc[[]string](app, nil, nil), holds: &kit.Holds{}, confirm: kit.NewConfirm(app),
		commands: kit.NewCommands(app), all: console.Services(),
		logins: core.NewSignalFunc(app, saved.GetUntracked(), nil), loginsStored: saved, opened: map[string]*session.Session{},
		selected: core.NewSignal(app, selected.GetUntracked()), account: core.NewSignal(app, account.GetUntracked()),
		settingsOpen: core.NewSignal(app, false), spoken: core.NewSignal(app, 0), category: core.NewSignal(app, ""),
		appearance: newPreference[string](app, "appearance"), language: newPreference[string](app, "language"), start: newPreference[string](app, "start"), sidebar: newPreference[arrangement](app, "sidebar"), lock: newLock(app), proxy: newProxy(app)}
	if s.config.HTTPClient == nil {
		s.config.HTTPClient = &http.Client{Transport: s.proxy.road}
	}
	app.SetLocale(s.language.GetUntracked())
	s.choosePage()
	// Losing a preference to a full disk costs the user a click at the next launch, so a failed save stays quiet.
	app.Effect(func() { _ = selected.Set(s.selected.Get()) })
	app.Effect(func() {
		// The sample account is not one to come back to.
		if id := s.account.Get(); !s.demo.Get() {
			_ = account.Set(id)
		}
	})
	app.Effect(func() { app.SetAppearance(appearances[s.appearance.Get()]) })
	app.Effect(func() { desktop.SetApplicationMenu(app, s.menu()) })
	desktop.OnQuitRequest(app, s.quit)
	if s.lock.after.GetUntracked() > 0 {
		s.lock.close()
	} else {
		s.begin()
	}
	s.watch()
	nsgo.SetMainView(app, s.root)
	return s
}

// appearances are the choices of the View menu by the name storage keeps.
var appearances = map[string]core.Appearance{"": core.AppearanceSystem, "light": core.AppearanceLight, "dark": core.AppearanceDark}

// tokenVariable signs in without the keychain, as Cloudflare's own tools do.
const tokenVariable = "CLOUDFLARE_API_TOKEN"

func (s *state) showDemo() {
	s.show(cftest.Demo().Session(), true)
}

// leave signs out, once the user agrees to lose what is not saved.
func (s *state) leave() {
	s.ask(core.Untracked(s.app, func() string { return s.leaveLabel(s.app) }), s.signOut)
}

// ask runs work, which takes the console away, once the user agrees by action to lose what is not saved.
func (s *state) ask(action string, work func()) {
	if !core.Untracked(s.app, s.holds.Any) {
		work()
		return
	}
	s.confirm.Ask(locales.LeaveTitle(s.app), locales.LeaveText(s.app), action, func(context.Context) error { return nil }, work)
}

// quit asks before the app ends with what is not saved, by its menu or its last window. A system that ends the session does not wait for an answer.
func (s *state) quit(q *desktop.QuitRequest) {
	if q.Forced() || !core.Untracked(s.app, s.holds.Any) {
		return
	}
	q.Cancel()
	confirm := s.confirm
	if s.lock.locked.GetUntracked() {
		confirm = s.lock.confirm
	}
	confirm.Ask(locales.LeaveTitle(s.app), locales.LeaveText(s.app), locales.Quit(s.app), func(context.Context) error { return nil }, s.app.Quit)
}

// root is the main window: the sign-in page or the console.
func (s *state) root(cx *core.Scope) core.Node {
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto})
	kit.HoldsKey.Provide(cx, s.holds)
	kit.CommandsKey.Provide(cx, s.commands)
	cx.OnKeyWith(settingsShortcut, core.KeyOptions{YieldsToMenu: true, Title: func() string { return locales.Settings(cx) }}, s.openSettings)
	return core.View{Style: core.Style{FlexGrow: 1, Background: core.ColorBackground, Color: core.ColorText}, Children: []core.Node{
		core.Func(s.lockScreen),
		// A dialog that opens behind the lock, for an answer that was on its way, would stand over it: nothing shows until it opens.
		core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
			if s.lock.locked.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{
			s.confirm,
			core.Func(s.settings),
			core.Dynamic(s.view),
		}},
	}}
}

// view is what the settings and the dialogs stand over: the sign-in page or the console.
func (s *state) view(cx *core.Scope) core.Node {
	if s.loading.Get() {
		return nil
	}
	noticed, troubled := func() bool { return s.notice.Get() != "" }, func() bool { return len(s.news()) > 0 }
	bars := core.Group{core.Show{When: noticed, Then: s.noticeBar}, below(noticed, core.Show{When: troubled, Then: s.incidentBar})}
	under := func() bool { return noticed() || troubled() }
	s.spoken.Get()
	ses := s.session.Get()
	if ses == nil {
		return core.VStack(ui.FillRest, bars, below(under, console.SignIn{Name: "Flaredeck", Done: s.signedIn, Demo: s.showDemo, Below: core.VStack(core.Style{Gap: 16}, core.Func(s.savedLogins), core.HStack(core.Style{JustifyContent: core.JustifyCenter}, core.Func(s.settingsButton))), Config: s.config}))
	}
	opened := s.opening
	s.opening = false
	return core.VStack(ui.FillRest, bars,
		below(under, console.View{Session: ses, ServicesFunc: s.services, Selected: s.selected, Account: s.account, Opened: opened, TestID: "console", Footer: []core.Node{core.Func(s.settingsButton)}}))
}

// below is content under a bar that shows while shown holds, and has the top of the safe area to itself then.
func below(shown func() bool, content core.Node) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		insets := core.InsetsFunc(cx)
		core.ProvideInsets(cx, func() core.Edges {
			e := insets()
			if shown() {
				e.Top = 0
			}
			return e
		})
		return content
	})
}

// bar is the style of a line over all else.
var bar = core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 16), PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}, Background: ui.ColorInset}

func (s *state) noticeBar(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleStatus, TestID: "notice", Style: bar,
		Children: []core.Node{
			core.Text{ContentFunc: s.notice.Get, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			ui.IconButton{Icon: lucide.X, Label: locales.Close(cx), OnPress: func() { s.notice.Set("") }},
		}}
}

// visit shows the service id.
func (s *state) visit(id string) {
	if c := core.Untracked(s.app, s.commands.Switcher); c != nil {
		c.Pick(id)
	}
}

type appearanceChoice struct{ value, label string }

func (s *state) appearanceChoices(cx *core.Scope) []appearanceChoice {
	return []appearanceChoice{{"", locales.System(cx)}, {"light", locales.Light(cx)}, {"dark", locales.Dark(cx)}}
}

func (s *state) leaveLabel(cx *core.Scope) string {
	if s.demo.Get() {
		return locales.LeaveDemo(cx)
	}
	return locales.SignOut(cx)
}

// menu is the application menu, following the language, the appearance, who is signed in and what the page in front offers.
func (s *state) menu() []desktop.MenuItem {
	window := desktop.MenuItem{Label: locales.Window(s.app), Items: []desktop.MenuItem{{Role: desktop.MenuMinimize}, {Role: desktop.MenuZoom}, {Role: desktop.MenuToggleFullScreen}}}
	if s.lock.locked.Get() {
		// The sign-ins' names are nobody else's business.
		return []desktop.MenuItem{
			{Label: "Flaredeck", Items: []desktop.MenuItem{{Role: desktop.MenuAbout}, {Separator: true}, {Role: desktop.MenuHide}, {Role: desktop.MenuHideOthers}, {Role: desktop.MenuShowAll}, {Separator: true}, {Role: desktop.MenuQuit}}},
			{Label: locales.File(s.app), Items: []desktop.MenuItem{{Role: desktop.MenuClose}}},
			window,
		}
	}
	var looks []desktop.MenuItem
	for _, a := range s.appearanceChoices(s.app) {
		looks = append(looks, desktop.MenuItem{Label: a.label, Checkable: true, Checked: s.appearance.Get() == a.value, OnSelect: func() { s.appearance.Set(a.value) }})
	}
	var file []desktop.MenuItem
	if s.switchable() {
		using := s.using()
		for _, l := range s.logins.Get().All {
			file = append(file, desktop.MenuItem{Label: s.label(s.app, l.Key), Radio: true, Checked: l.Key == using, OnSelect: func() { s.use(l.Key) }})
		}
		file = append(file, desktop.MenuItem{Separator: true})
	}
	file = append(file, desktop.MenuItem{Label: locales.AddSignIn(s.app), Disabled: s.session.Get() == nil || s.demo.Get(), OnSelect: s.another},
		desktop.MenuItem{Label: s.leaveLabel(s.app), Disabled: s.session.Get() == nil, OnSelect: s.leave}, desktop.MenuItem{Separator: true}, desktop.MenuItem{Role: desktop.MenuClose})
	apple := s.app.Env().AppleKeys()
	command := func(label string, c kit.Command) desktop.MenuItem {
		return desktop.MenuItem{Label: label, Shortcut: c.Shortcut(apple), Disabled: !s.commands.Can(c), OnSelect: func() { s.commands.Run(c) }}
	}
	visitable := s.commands.Switcher() != nil
	visit := []desktop.MenuItem{command(locales.Back(s.app), kit.CommandBack), {Separator: true}}
	section := ""
	for i, v := range s.services() {
		if t := v.Section(s.app); i > 0 && t != section {
			visit = append(visit, desktop.MenuItem{Separator: true})
		}
		section = v.Section(s.app)
		visit = append(visit, desktop.MenuItem{Label: v.Title(s.app), Shortcut: console.ServiceShortcut(i), Radio: true, Checked: visitable && s.selected.Get() == v.ID, Disabled: !visitable, OnSelect: func() { s.visit(v.ID) }})
	}
	file = append([]desktop.MenuItem{command(locales.New(s.app), kit.CommandNew), {Separator: true}}, file...)
	return []desktop.MenuItem{
		{Label: "Flaredeck", Items: []desktop.MenuItem{{Role: desktop.MenuAbout}, {Separator: true}, {Label: locales.SettingsMenu(s.app), Shortcut: settingsShortcut, Disabled: s.commands.Covered(), OnSelect: s.openSettings}, {Separator: true}, {Role: desktop.MenuHide}, {Role: desktop.MenuHideOthers}, {Role: desktop.MenuShowAll}, {Separator: true}, {Role: desktop.MenuQuit}}},
		{Label: locales.File(s.app), Items: file},
		{Label: locales.Edit(s.app), Items: []desktop.MenuItem{{Role: desktop.MenuUndo}, {Role: desktop.MenuRedo}, {Separator: true}, {Role: desktop.MenuCut}, {Role: desktop.MenuCopy}, {Role: desktop.MenuPaste}, {Role: desktop.MenuSelectAll}, {Separator: true}, command(locales.Find(s.app), kit.CommandFind)}},
		{Label: locales.View(s.app), Items: []desktop.MenuItem{command(locales.Refresh(s.app), kit.CommandRefresh), {Separator: true}, {Label: locales.Appearance(s.app), Items: looks}}},
		{Label: locales.Go(s.app), Items: visit},
		window,
		s.helpMenu(),
	}
}
