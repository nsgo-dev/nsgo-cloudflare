package main

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// window is one of the app's, with a place of its own in the account that all are signed in to. A phone and a Mac have one.
type window struct {
	*state
	// holds is what the window's console would lose by going away, which confirm asks about first. overLock asks over the lock, where confirm may wait under it.
	holds             *kit.Holds
	confirm, overLock *kit.Confirm
	// commands are what the menu has of the console's own actions.
	commands     *kit.Commands
	settingsOpen *core.Signal[bool]
	// seeking is until the finder can open for a link.
	seeking *core.Signal[bool]
	// drops are files for the page of R2, which takes them once it shows.
	drops *core.Signal[*r2.Drop]
	// spoken counts the languages chosen in the window's settings, each of which builds its console anew.
	spoken  *core.Signal[int]
	place   *core.Signal[console.Place]
	account *core.Signal[string]
	// number tells it apart from the others of this launch.
	number int
	// self is the system's window, nil on a phone.
	self *desktop.Window
	// opening says that the next console starts with the page of start rather than with the sidebar.
	opening bool
}

const windowShortcut = "mod+shift+n"

// newWindow is one that lives as long as cx, at place in account.
func (s *state) newWindow(cx *core.Scope, place console.Place, account string) *window {
	s.numbered++
	w := &window{state: s, number: s.numbered, holds: &kit.Holds{}, confirm: kit.NewConfirm(cx), overLock: kit.NewConfirm(cx), commands: kit.NewCommands(cx), settingsOpen: core.NewSignal(cx, false), seeking: core.NewSignal(cx, false), drops: core.NewSignal[*r2.Drop](cx, nil), spoken: core.NewSignal(cx, 0), place: core.NewSignal(cx, place), account: core.NewSignal(cx, account)}
	s.windows = append(s.windows, w)
	return w
}

// openFirst opens the main window where the last one was, and has then go on with it.
func (s *state) openFirst(then func(w *window)) {
	place, account := s.storedPlace.GetUntracked(), s.storedAccount.GetUntracked()
	if place.Service == "" {
		// Versions before links kept no more than the service.
		place.Service = core.NewPersisted(s.app, "console.service", "", core.PersistOptions{}).GetUntracked()
	}
	place, chosen := s.firstPage(place)
	nsgo.SetMainView(s.app, func(cx *core.Scope) core.Node {
		w := s.newWindow(cx, place, account)
		w.opening = chosen
		s.app.Post(func() { then(w) })
		return w.root(cx)
	})
}

// front is the window in front, nil while the app has none.
func (s *state) front() *window {
	if len(s.windows) == 0 {
		return nil
	}
	m := desktop.MainWindow(s.app)
	return s.windows[max(slices.IndexFunc(s.windows, func(w *window) bool { return m != nil && w.self == m }), 0)]
}

// present brings the window in front before the user, or opens one where the tray has kept the app without any, and has then go on with it.
func (s *state) present(then func(w *window)) {
	w := s.front()
	if w == nil {
		s.openFirst(then)
		return
	}
	if w.self != nil {
		w.self.Focus()
	}
	then(w)
}

// more reports whether the app can have more windows. A Mac has one menu bar for all of them, whose shortcuts must act on the window in front, and NSGo does not tell which one that is.
func (s *state) more() bool {
	env := s.app.Env()
	return env.Idiom() == core.IdiomDesktop && env.OS() != core.OSMacOS
}

// openAnother opens a window at the place of w, for both to go on from there, and beside it rather than right over it.
func (w *window) openAnother() {
	options := desktop.WindowOptions{Title: "Flaredeck"}
	core.Untracked(w.app, func() bool {
		if f, env := w.self.Frame(), w.self.Scope().Env(); f.Move && !env.Maximized() && !env.FullScreen() {
			options.Frame = desktop.WindowFrame{X: f.X + 24, Y: f.Y + 24, Move: true, Width: f.Width, Height: f.Height}
		}
		return true
	})
	place, account := w.place.GetUntracked(), w.account.GetUntracked()
	desktop.OpenWindow(w.app, options, func(cx *core.Scope) core.Node { return w.newWindow(cx, place, account).root(cx) })
}

// follow keeps up with the window that cx is in: the place it has for the next launch, its menu, and its end.
func (w *window) follow(cx *core.Scope) {
	// Losing the place to a full disk costs the user a click at the next launch, so a failed save stays quiet.
	cx.Effect(func() {
		place := w.place.Get()
		if w.demo.Get() {
			// The sample account has nothing to come back to.
			place = console.Place{Service: place.Service}
		}
		_ = w.storedPlace.Set(place)
	})
	cx.Effect(func() {
		if id := w.account.Get(); !w.demo.Get() {
			_ = w.storedAccount.Set(id)
		}
	})
	cx.Effect(func() { desktop.SetApplicationMenu(cx, w.menu()) })
	cx.Effect(func() {
		if c := w.commands.Switcher(); c != nil && w.seeking.Get() {
			w.seeking.Set(false)
			cx.Untrack(c.Find)
		}
	})
	cx.Cleanup(func() {
		w.windows = slices.DeleteFunc(w.windows, func(o *window) bool { return o == w })
		if len(w.windows) == 0 {
			return
		}
		// Reopening the app shows the main window.
		if m := desktop.MainWindow(w.app); m == nil || m == w.self {
			desktop.SetMainWindow(w.app, w.windows[len(w.windows)-1].self)
		}
	})
	w.self = desktop.CurrentWindow(cx)
	if w.self == nil {
		return
	}
	if core.Untracked(cx, w.more) {
		cx.OnKeyWith(windowShortcut, core.KeyOptions{YieldsToMenu: true, Title: func() string { return locales.NewWindow(cx) }}, func() {
			if w.session.GetUntracked() != nil && !w.lock.locked.GetUntracked() {
				w.openAnother()
			}
		})
	}
	w.self.OnClosing(cx, func(c *desktop.WindowClosing) {
		// The last one ends the app where the tray does not keep it, which quit asks about.
		if len(w.windows) == 1 && !w.tray.keeps || !w.holding() {
			return
		}
		c.Cancel()
		w.asker().Ask(locales.LeaveTitle(w.app), locales.LeaveText(w.app), locales.Close(w.app), func(context.Context) error { return nil }, w.self.Close)
	})
}

// asker is what asks where the user can see it.
func (w *window) asker() *kit.Confirm {
	if w.lock.locked.GetUntracked() {
		return w.overLock
	}
	return w.confirm
}

// holding reports whether the window would lose something by going away, and unsaved whether any would.
func (w *window) holding() bool { return core.Untracked(w.app, w.holds.Any) }

func (s *state) unsaved() bool { return slices.ContainsFunc(s.windows, (*window).holding) }

// leaveAccount has every window start with the first account of who signs in next, at the first page of its service.
func (s *state) leaveAccount() {
	for _, w := range s.windows {
		w.account.Set("")
		w.leaveItem()
	}
}

// leaveItem forgets what is open of the service, which belongs to the account.
func (w *window) leaveItem() { w.place.Set(console.Place{Service: w.place.GetUntracked().Service}) }
