// Command flaredeck is a Cloudflare client for desktops and phones: the console of package console behind a sign-in that keeps the credentials in the system's keychain.
package main

import (
	"context"
	"net/http"
	"slices"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(1120, 720)) }

// state is what the app's windows and menu share.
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
	// reach are the accounts that the session gets at, none while Cloudflare has not told.
	reach *core.Signal[[]session.Account]
	// loading holds the first view back until the keychain answered.
	loading *core.Signal[bool]
	// link is the one to follow once it can be.
	link *core.Signal[*link]
	// notice is what the app says once, such as that the keychain refused the credentials.
	notice *core.Signal[string]
	// shared are the files from other apps that wait for the user to say where to.
	shared *core.Signal[[]core.File]
	// incidents are those that Cloudflare works on, and known the IDs of those that the user closed.
	incidents *core.Signal[[]incident]
	known     *core.Signal[[]string]
	windows   []*window
	// storedPlace and storedAccount are where the next launch opens.
	storedPlace   *core.Persisted[console.Place]
	storedAccount *core.Persisted[string]
	marks         *marks
	// all are the services there are, which sidebar arranges, and category is the part of the settings that shows.
	all      []console.Service
	category *core.Signal[string]
	// appearance is one of appearances, language one of languages, and start the ID of the service to open with: "" is the system's, and for start the last one.
	appearance, language, start preference[string]
	sidebar                     preference[arrangement]
	lock                        lock
	proxy                       *proxy
	notices                     notices
	journal                     *journal
	// crashes are what earlier launches left as they crashed, and toldCrash the time of the last one the user was told of, in milliseconds.
	crashes   *core.Signal[[]core.CrashReport]
	toldCrash preference[int64]
	// numbered is how many windows there were, each of which has its number.
	numbered int
	tray     tray
	atLogin  atLogin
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
	saved := core.NewPersisted(app, "logins", logins{}, core.PersistOptions{})
	s := &state{app: app, config: config, secrets: secrets, session: core.NewSignal[*session.Session](app, nil), demo: core.NewSignal(app, false), loading: core.NewSignal(app, true), notice: core.NewSignal(app, ""), incidents: core.NewSignalFunc[[]incident](app, nil, nil), known: core.NewSignalFunc[[]string](app, nil, nil), all: console.Services(), link: core.NewSignal[*link](app, nil), storedPlace: core.NewPersisted(app, "console.place", console.Place{}, core.PersistOptions{}), storedAccount: core.NewPersisted(app, "console.account", "", core.PersistOptions{}),
		logins: core.NewSignalFunc(app, saved.GetUntracked(), nil), loginsStored: saved, opened: map[string]*session.Session{},
		category:   core.NewSignal(app, ""),
		appearance: newPreference[string](app, "appearance"), language: newPreference[string](app, "language"), start: newPreference[string](app, "start"), sidebar: newPreference[arrangement](app, "sidebar"), lock: newLock(app), proxy: newProxy(app), notices: newNotices(app), journal: newJournal(app), crashes: core.NewSignalFunc[[]core.CrashReport](app, nil, nil), toldCrash: newPreference[int64](app, "crash"), reach: core.NewSignalFunc[[]session.Account](app, nil, nil), tray: newTray(app), atLogin: newAtLogin(app), shared: core.NewSignalFunc[[]core.File](app, nil, nil)}
	s.marks = newMarks(app, s)
	if s.config.HTTPClient == nil {
		s.config.HTTPClient = &http.Client{Transport: s.proxy.road}
	}
	if s.config.Pace == nil {
		// A folder of a thousand files is as many requests, and one too many has Cloudflare refuse all of the user's for five minutes.
		s.config.Pace = &session.Pace{}
	}
	if s.config.OnRequest == nil {
		s.config.OnRequest = s.journal.hear
	}
	s.findCrashes()
	app.SetLocale(s.language.GetUntracked())
	app.Effect(func() { app.SetAppearance(appearances[s.appearance.Get()]) })
	desktop.OnQuitRequest(app, s.quit)
	if s.lock.after.GetUntracked() > 0 {
		s.lock.close()
	} else {
		s.begin()
	}
	s.watch()
	s.followLinks()
	app.OnNotificationPress(s.pressed)
	s.followHealth()
	s.followTray()
	s.followDock()
	s.followShortcuts()
	s.followShares()
	s.followWidget()
	if !s.quiet() {
		s.openFirst(func(*window) {})
	}
	return s
}

// appearances are the choices of the View menu by the name storage keeps.
var appearances = map[string]core.Appearance{"": core.AppearanceSystem, "light": core.AppearanceLight, "dark": core.AppearanceDark}

// tokenVariable signs in without the keychain, as Cloudflare's own tools do.
const tokenVariable = "CLOUDFLARE_API_TOKEN"

func (s *state) showDemo() {
	ses := cftest.Demo().Session()
	s.show(ses, true)
	s.learn("", ses)
}

// leave signs out, once the user agrees to lose what is not saved.
func (w *window) leave() {
	w.ask(core.Untracked(w.app, func() string { return w.leaveLabel(w.app) }), w.signOut)
}

// ask runs work, which takes the consoles of all windows away, once the user agrees by action to lose what is not saved.
func (w *window) ask(action string, work func()) {
	if !w.unsaved() {
		work()
		return
	}
	w.confirm.Ask(locales.LeaveTitle(w.app), locales.LeaveText(w.app), action, func(context.Context) error { return nil }, work)
}

// quit asks before the app ends with what is not saved, by its menu or its last window. A system that ends the session does not wait for an answer.
func (s *state) quit(q *desktop.QuitRequest) {
	i := slices.IndexFunc(s.windows, (*window).holding)
	if q.Forced() || i < 0 {
		return
	}
	q.Cancel()
	// The question is about what this one shows, which may be behind the window that the user quits from.
	w := s.windows[i]
	w.self.Focus()
	w.asker().Ask(locales.LeaveTitle(s.app), locales.LeaveText(s.app), locales.Quit(s.app), func(context.Context) error { return nil }, s.app.Quit)
}

// root is what the window shows: the sign-in page or the console.
func (w *window) root(cx *core.Scope) core.Node {
	w.follow(cx)
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto})
	kit.HoldsKey.Provide(cx, w.holds)
	kit.CommandsKey.Provide(cx, w.commands)
	r2.DropKey.Provide(cx, w.drops)
	cx.OnKeyWith(settingsShortcut, core.KeyOptions{YieldsToMenu: true, Title: func() string { return locales.Settings(cx) }}, w.openSettings)
	return core.View{Style: core.Style{FlexGrow: 1, Background: core.ColorBackground, Color: core.ColorText}, Children: []core.Node{
		core.Func(w.lockScreen),
		// A dialog that opens behind the lock, for an answer that was on its way, would stand over it: nothing shows until it opens.
		core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
			if w.lock.locked.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{
			w.confirm,
			core.Func(w.settings),
			core.Func(w.sharing),
			core.Dynamic(w.view),
		}},
	}}
}

// view is what the settings and the dialogs stand over: the sign-in page or the console.
func (w *window) view(cx *core.Scope) core.Node {
	if w.loading.Get() {
		return nil
	}
	noticed, troubled := func() bool { return w.notice.Get() != "" }, func() bool { return len(w.news()) > 0 }
	over := func() bool { return noticed() || w.crashed() }
	bars := core.Group{core.Show{When: noticed, Then: w.noticeBar}, below(noticed, core.Show{When: w.crashed, Then: w.crashBar}), below(over, core.Show{When: troubled, Then: w.incidentBar})}
	under := func() bool { return over() || troubled() }
	w.spoken.Get()
	ses := w.session.Get()
	if ses == nil {
		return core.VStack(ui.FillRest, bars, below(under, console.SignIn{Name: "Flaredeck", Done: w.signedIn, Demo: w.showDemo, Below: core.VStack(core.Style{Gap: 16}, core.Func(w.savedLogins), core.HStack(core.Style{JustifyContent: core.JustifyCenter}, core.Func(w.settingsButton))), Config: w.config}))
	}
	opened := w.opening
	w.opening = false
	return core.VStack(ui.FillRest, bars,
		below(under, console.View{Session: ses, ServicesFunc: w.services, Place: w.place, Link: linkTo, Marks: w.marks, Account: w.account, Opened: opened, OnEnded: func(e console.Ended) { w.ended(cx, e) }, Watching: w.notices.on.Get, TestID: "console", Footer: []core.Node{core.Func(w.settingsButton)}}))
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
func (w *window) visit(id string) {
	if c := core.Untracked(w.app, w.commands.Switcher); c != nil {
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
func (w *window) menu() []desktop.MenuItem {
	arrange := desktop.MenuItem{Label: locales.Window(w.app), Items: []desktop.MenuItem{{Role: desktop.MenuMinimize}, {Role: desktop.MenuZoom}, {Role: desktop.MenuToggleFullScreen}}}
	if w.lock.locked.Get() {
		// The sign-ins' names are nobody else's business.
		return []desktop.MenuItem{
			{Label: "Flaredeck", Items: []desktop.MenuItem{{Role: desktop.MenuAbout}, {Separator: true}, {Role: desktop.MenuHide}, {Role: desktop.MenuHideOthers}, {Role: desktop.MenuShowAll}, {Separator: true}, {Role: desktop.MenuQuit}}},
			{Label: locales.File(w.app), Items: []desktop.MenuItem{{Role: desktop.MenuClose}}},
			arrange,
		}
	}
	var looks []desktop.MenuItem
	for _, a := range w.appearanceChoices(w.app) {
		looks = append(looks, desktop.MenuItem{Label: a.label, Checkable: true, Checked: w.appearance.Get() == a.value, OnSelect: func() { w.appearance.Set(a.value) }})
	}
	var file []desktop.MenuItem
	if w.switchable() {
		using := w.using()
		for _, l := range w.logins.Get().All {
			file = append(file, desktop.MenuItem{Label: w.label(w.app, l.Key), Radio: true, Checked: l.Key == using, OnSelect: func() { w.use(l.Key) }})
		}
		file = append(file, desktop.MenuItem{Separator: true})
	}
	file = append(file, desktop.MenuItem{Label: locales.AddSignIn(w.app), Disabled: w.session.Get() == nil || w.demo.Get(), OnSelect: w.another},
		desktop.MenuItem{Label: w.leaveLabel(w.app), Disabled: w.session.Get() == nil, OnSelect: w.leave}, desktop.MenuItem{Separator: true}, desktop.MenuItem{Role: desktop.MenuClose})
	apple := w.app.Env().AppleKeys()
	command := func(label string, c kit.Command) desktop.MenuItem {
		return desktop.MenuItem{Label: label, Shortcut: c.Shortcut(apple), Disabled: !w.commands.Can(c), OnSelect: func() { w.commands.Run(c) }}
	}
	visitable := w.commands.Switcher() != nil
	visit := []desktop.MenuItem{command(locales.Back(w.app), kit.CommandBack), {Label: locales.GoTo(w.app), Shortcut: "mod+k", Disabled: !visitable, OnSelect: w.find}, {Separator: true}}
	section := ""
	for i, v := range w.services() {
		if t := v.Section(w.app); i > 0 && t != section {
			visit = append(visit, desktop.MenuItem{Separator: true})
		}
		section = v.Section(w.app)
		visit = append(visit, desktop.MenuItem{Label: v.Title(w.app), Shortcut: console.ServiceShortcut(i), Radio: true, Checked: visitable && w.place.Get().Service == v.ID, Disabled: !visitable, OnSelect: func() { w.visit(v.ID) }})
	}
	visit = append(visit, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: locales.CopyLink(w.app), Disabled: !visitable, OnSelect: w.copyLink},
		desktop.MenuItem{Label: locales.PasteLink(w.app), Disabled: !visitable, OnSelect: w.pasteLink})
	add := []desktop.MenuItem{command(locales.New(w.app), kit.CommandNew)}
	if w.more() {
		add = append(add, desktop.MenuItem{Label: locales.NewWindow(w.app), Shortcut: windowShortcut, Disabled: w.session.Get() == nil, OnSelect: w.openAnother})
	}
	file = slices.Concat(add, []desktop.MenuItem{{Separator: true}}, file)
	return []desktop.MenuItem{
		{Label: "Flaredeck", Items: []desktop.MenuItem{{Role: desktop.MenuAbout}, {Separator: true}, {Label: locales.SettingsMenu(w.app), Shortcut: settingsShortcut, Disabled: w.commands.Covered(), OnSelect: w.openSettings}, {Separator: true}, {Role: desktop.MenuHide}, {Role: desktop.MenuHideOthers}, {Role: desktop.MenuShowAll}, {Separator: true}, {Role: desktop.MenuQuit}}},
		{Label: locales.File(w.app), Items: file},
		{Label: locales.Edit(w.app), Items: []desktop.MenuItem{{Role: desktop.MenuUndo}, {Role: desktop.MenuRedo}, {Separator: true}, {Role: desktop.MenuCut}, {Role: desktop.MenuCopy}, {Role: desktop.MenuPaste}, {Role: desktop.MenuSelectAll}, {Separator: true}, command(locales.Find(w.app), kit.CommandFind)}},
		{Label: locales.View(w.app), Items: []desktop.MenuItem{command(locales.Refresh(w.app), kit.CommandRefresh), {Separator: true}, {Label: locales.Appearance(w.app), Items: looks}}},
		{Label: locales.Go(w.app), Items: visit},
		arrange,
		w.helpMenu(),
	}
}

// find opens the console's dialog that finds anything of the account.
func (w *window) find() {
	if c := core.Untracked(w.app, w.commands.Switcher); c != nil {
		c.Find()
	}
}
