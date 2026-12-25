// Command flaredeck is a Cloudflare client for desktops and phones: the console of package console behind a sign-in that keeps the credentials in the system's keychain.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/base"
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

// secretAccount names the credentials in the keychain.
const secretAccount = "credentials"

// state is what the app's window and menu share.
type state struct {
	app    *core.Scope
	config session.Config
	// secrets is the system's keychain, and written closes once the last change to it asked for is done.
	secrets keychain
	written chan struct{}
	// session is who is signed in, nil at the sign-in page; demo says it is the sample account's.
	session *core.Signal[*session.Session]
	demo    *core.Signal[bool]
	// loading holds the first view back until the keychain answered.
	loading *core.Signal[bool]
	// notice is what the app says once about the keychain, such as that it refused the credentials.
	notice *core.Signal[string]
	// holds is what the console would lose by going away, which confirm asks about before the user signs out.
	holds   *kit.Holds
	confirm *kit.Confirm

	selected, account *core.Signal[string]
	appearance        *core.Signal[string]
	appearanceStored  *core.Persisted[string]
}

// App runs once as the app starts.
func App(app *core.Scope) { open(app, session.Config{}, app.Secrets()) }

// keychain is what the app uses of core.Secrets.
type keychain interface {
	Get(account string) (string, bool, error)
	Set(account, value string) error
	Delete(account string) error
}

// open starts the app with sessions of config and the credentials of secrets, a fake's in tests.
func open(app *core.Scope, config session.Config, secrets keychain) {
	app.SetTheme(theme())
	selected := core.NewPersisted(app, "console.service", "", core.PersistOptions{})
	account := core.NewPersisted(app, "console.account", "", core.PersistOptions{})
	appearance := core.NewPersisted(app, "appearance", "", core.PersistOptions{})
	s := &state{app: app, config: config, secrets: secrets, session: core.NewSignal[*session.Session](app, nil), demo: core.NewSignal(app, false), loading: core.NewSignal(app, true), notice: core.NewSignal(app, ""), holds: &kit.Holds{}, confirm: kit.NewConfirm(app),
		selected: core.NewSignal(app, selected.GetUntracked()), account: core.NewSignal(app, account.GetUntracked()),
		appearance: core.NewSignal(app, appearance.GetUntracked()), appearanceStored: appearance}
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
	s.restore()
	nsgo.SetMainView(app, s.root)
}

// appearances are the choices of the View menu by the name storage keeps.
var appearances = map[string]core.Appearance{"": core.AppearanceSystem, "light": core.AppearanceLight, "dark": core.AppearanceDark}

// tokenVariable signs in without the keychain, as Cloudflare's own tools do.
const tokenVariable = "CLOUDFLARE_API_TOKEN"

// restore signs in with what the keychain keeps. Reading it may wait for the user's permission, so it runs on a goroutine.
func (s *state) restore() {
	go func() {
		c := session.Credentials{}
		text, ok, unread := s.secrets.Get(secretAccount)
		if unread == nil && ok {
			_ = json.Unmarshal([]byte(text), &c)
		}
		if !c.Valid() {
			c = session.Credentials{Token: os.Getenv(tokenVariable)}
		}
		s.app.Post(func() {
			if c.Valid() {
				s.session.Set(session.New(c, s.config))
			} else if unread != nil && !errors.Is(unread, core.ErrSecretsUnavailable) {
				s.notice.Set(locales.NotRead(s.app, session.Message(unread)))
			}
			s.loading.Set(false)
		})
	}()
}

// signedIn shows the console as ses and keeps c for the next launch.
func (s *state) signedIn(ses *session.Session, c session.Credentials) {
	s.session.Set(ses)
	s.notice.Set("")
	s.write(func() error {
		data, err := json.Marshal(c)
		if err != nil {
			return err
		}
		return s.secrets.Set(secretAccount, string(data))
	}, func(err error) {
		if s.session.GetUntracked() == ses {
			s.notice.Set(locales.KeptOnlyNow(s.app, session.Message(err)))
		}
	})
}

// write changes the keychain on a goroutine, since it may wait for the user, after the changes asked for before: what the user did last is what it holds. failed runs on the engine's goroutine.
func (s *state) write(change func() error, failed func(error)) {
	before, done := s.written, make(chan struct{})
	s.written = done
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		if err := change(); err != nil {
			s.app.Post(func() { failed(err) })
		}
	}()
}

func (s *state) showDemo() {
	s.demo.Set(true)
	s.session.Set(cftest.Demo().Session())
}

// leave signs out, once the user agrees to lose what is not saved.
func (s *state) leave() {
	if !core.Untracked(s.app, s.holds.Any) {
		s.signOut()
		return
	}
	s.confirm.Ask(locales.LeaveTitle(s.app), locales.LeaveText(s.app), core.Untracked(s.app, func() string { return s.leaveLabel(s.app) }), func(context.Context) error { return nil }, s.signOut)
}

// quit asks before the app ends with what is not saved, by its menu or its last window. A system that ends the session does not wait for an answer.
func (s *state) quit(q *desktop.QuitRequest) {
	if q.Forced() || !core.Untracked(s.app, s.holds.Any) {
		return
	}
	q.Cancel()
	s.confirm.Ask(locales.LeaveTitle(s.app), locales.LeaveText(s.app), locales.Quit(s.app), func(context.Context) error { return nil }, s.app.Quit)
}

func (s *state) signOut() {
	demo := s.demo.GetUntracked()
	s.session.Set(nil)
	s.notice.Set("")
	s.account.Set("")
	s.demo.Set(false)
	if demo {
		return
	}
	s.write(func() error {
		// A system without a keychain kept nothing.
		if err := s.secrets.Delete(secretAccount); !errors.Is(err, core.ErrSecretsUnavailable) {
			return err
		}
		return nil
	}, func(err error) {
		if s.session.GetUntracked() == nil {
			s.notice.Set(locales.StillKept(s.app, session.Message(err)))
		}
	})
}

func (s *state) setAppearance(a string) {
	s.appearance.Set(a)
	_ = s.appearanceStored.Set(a)
}

// root is the main window: the sign-in page or the console.
func (s *state) root(cx *core.Scope) core.Node {
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto})
	kit.HoldsKey.Provide(cx, s.holds)
	return core.View{Style: core.Style{FlexGrow: 1, Background: core.ColorBackground, Color: core.ColorText}, Children: []core.Node{
		s.confirm,
		core.Dynamic(func(cx *core.Scope) core.Node {
			if s.loading.Get() {
				return nil
			}
			notice := core.Show{When: func() bool { return s.notice.Get() != "" }, Then: s.noticeBar}
			ses := s.session.Get()
			if ses == nil {
				return core.VStack(ui.FillRest, notice, console.SignIn{Name: "Flaredeck", Done: s.signedIn, Demo: s.showDemo, Config: s.config})
			}
			return core.VStack(ui.FillRest, notice,
				console.View{Session: ses, Selected: s.selected, Account: s.account, TestID: "console", Footer: []core.Node{s.settings(cx)}})
		}),
	}}
}

func (s *state) noticeBar(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleStatus, TestID: "notice", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 16), PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}, Background: ui.ColorInset},
		Children: []core.Node{
			core.Text{ContentFunc: s.notice.Get, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			ui.IconButton{Icon: lucide.X, Label: locales.Close(cx), OnPress: func() { s.notice.Set("") }},
		}}
}

// settings is the menu under the sidebar, which phones and Linux desktops without a menu bar have alone.
func (s *state) settings(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	items := []core.Node{}
	for _, a := range s.appearanceChoices(cx) {
		items = append(items, ui.MenuItem{Text: a.label, Checked: func() bool { return s.appearance.Get() == a.value }, OnSelect: func() { s.setAppearance(a.value) }})
	}
	items = append(items, ui.MenuSeparator{}, ui.MenuItem{TextFunc: func() string { return s.leaveLabel(cx) }, Icon: lucide.LogOut, OnSelect: s.leave, TestID: "sign-out"})
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.Settings(cx), TestID: "settings", Placement: core.PlaceTop, Align: core.AlignStart,
		Trigger: ui.Button{Icon: lucide.Settings, Label: locales.Settings(cx), Variant: ui.ButtonGhost}, Children: items}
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

// menu is the application menu, following the language, the appearance and who is signed in.
func (s *state) menu() []desktop.MenuItem {
	var looks []desktop.MenuItem
	for _, a := range s.appearanceChoices(s.app) {
		looks = append(looks, desktop.MenuItem{Label: a.label, Checkable: true, Checked: s.appearance.Get() == a.value, OnSelect: func() { s.setAppearance(a.value) }})
	}
	return []desktop.MenuItem{
		{Label: "Flaredeck", Items: []desktop.MenuItem{{Role: desktop.MenuAbout}, {Separator: true}, {Role: desktop.MenuHide}, {Role: desktop.MenuHideOthers}, {Role: desktop.MenuShowAll}, {Separator: true}, {Role: desktop.MenuQuit}}},
		{Label: locales.File(s.app), Items: []desktop.MenuItem{{Label: s.leaveLabel(s.app), Disabled: s.session.Get() == nil, OnSelect: s.leave}, {Separator: true}, {Role: desktop.MenuClose}}},
		{Label: locales.Edit(s.app), Items: []desktop.MenuItem{{Role: desktop.MenuUndo}, {Role: desktop.MenuRedo}, {Separator: true}, {Role: desktop.MenuCut}, {Role: desktop.MenuCopy}, {Role: desktop.MenuPaste}, {Role: desktop.MenuSelectAll}}},
		{Label: locales.View(s.app), Items: []desktop.MenuItem{{Label: locales.Appearance(s.app), Items: looks}}},
		{Label: locales.Window(s.app), Items: []desktop.MenuItem{{Role: desktop.MenuMinimize}, {Role: desktop.MenuZoom}, {Role: desktop.MenuToggleFullScreen}}},
	}
}
