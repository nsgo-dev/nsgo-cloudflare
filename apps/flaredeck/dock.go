package main

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// followDock keeps the menu of the app's icon in the Dock or the taskbar.
func (s *state) followDock() {
	app := s.app
	// set says that a menu was there before what was just chosen. Windows starts the app for an item of the last run's menu, and what starts it opens a window anyway.
	set := false
	app.Effect(func() {
		if !desktop.IsAvailable(app) || s.loading.Get() || s.wondering() {
			// Windows may have started the app for a pin, which the first menu there is has to have.
			return
		}
		var items []desktop.MenuItem
		if s.session.Get() != nil && !s.lock.locked.Get() {
			if s.more() {
				items = append(items, desktop.MenuItem{Label: locales.NewWindow(app), OnSelect: func() {
					if set {
						s.openOne()
					}
				}})
			}
			if app.Env().OS() != core.OSWindows || s.lasting() {
				items = append(items, s.pinItems(s.pins())...)
			}
		}
		desktop.SetDockMenu(app, items)
		app.Post(func() { set = set || len(items) > 0 })
	})
}

// openOne opens another window, or the first where there is none.
func (s *state) openOne() {
	if w := s.front(); w != nil && w.self != nil {
		w.openAnother()
		return
	}
	s.present(func(*window) {})
}

// account is the one that the user chose last, or the first that the session reaches, as the console has it.
func (s *state) account() (session.Account, bool) {
	reach, last := s.reach.Get(), s.storedAccount.Get()
	if len(reach) == 0 {
		return session.Account{}, false
	}
	return reach[max(slices.IndexFunc(reach, func(a session.Account) bool { return a.ID == last }), 0)], true
}

// wondering is while Cloudflare has not answered which accounts the session reaches, nor failed to.
func (s *state) wondering() bool {
	_, known := s.account()
	_, asked := s.judged()
	return s.session.Get() != nil && !known && !asked
}

// pins are what the user pinned in the account, of the services in the sidebar.
func (s *state) pins() []console.Mark {
	a, ok := s.account()
	if !ok {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(s.marks.Marks(a.ID).Pinned), func(m console.Mark) bool { return !s.has(m.Service) })
}

// lasting reports whether the pins may be in a list that the system shows while the app does not run: not those of a sign-in that ends with the app, and not where a lock is to keep their names from others.
func (s *state) lasting() bool { return s.staying() && s.lock.after.Get() == 0 }

// staying reports whether the sign-in in use is there at the next launch.
func (s *state) staying() bool {
	l := s.logins.Get()
	i := l.index(s.using())
	return i >= 0 && !l.All[i].passing
}

// pinItems open pins, in the window in front.
func (s *state) pinItems(pins []console.Mark) []desktop.MenuItem {
	a, _ := s.account()
	var items []desktop.MenuItem
	for _, m := range console.Titled(s.app, s.all, pins) {
		items = append(items, desktop.MenuItem{Label: m.Name, OnSelect: func() { s.link.Set(&link{account: a.ID, place: m.Place}) }})
	}
	return items
}
