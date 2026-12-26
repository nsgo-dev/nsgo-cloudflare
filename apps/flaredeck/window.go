package main

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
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
	// spoken counts the languages chosen in the window's settings, each of which builds its console anew.
	spoken            *core.Signal[int]
	selected, account *core.Signal[string]
	// self is the system's window, nil on a phone.
	self *desktop.Window
	// opening says that the next console starts with the page of start rather than with the sidebar.
	opening bool
}

const windowShortcut = "mod+shift+n"

// newWindow is one that lives as long as cx, at the page of service in account.
func (s *state) newWindow(cx *core.Scope, service, account string) *window {
	w := &window{state: s, holds: &kit.Holds{}, confirm: kit.NewConfirm(cx), overLock: kit.NewConfirm(cx), commands: kit.NewCommands(cx), settingsOpen: core.NewSignal(cx, false), spoken: core.NewSignal(cx, 0), selected: core.NewSignal(cx, service), account: core.NewSignal(cx, account)}
	s.windows = append(s.windows, w)
	return w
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
	service, account := w.selected.GetUntracked(), w.account.GetUntracked()
	desktop.OpenWindow(w.app, options, func(cx *core.Scope) core.Node { return w.newWindow(cx, service, account).root(cx) })
}

// follow keeps up with the window that cx is in: the place it has for the next launch, its menu, and its end.
func (w *window) follow(cx *core.Scope) {
	// Losing the place to a full disk costs the user a click at the next launch, so a failed save stays quiet.
	cx.Effect(func() { _ = w.storedService.Set(w.selected.Get()) })
	cx.Effect(func() {
		// The sample account is not one to come back to.
		if id := w.account.Get(); !w.demo.Get() {
			_ = w.storedAccount.Set(id)
		}
	})
	cx.Effect(func() { desktop.SetApplicationMenu(cx, w.menu()) })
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
	if !core.Untracked(cx, w.more) {
		return
	}
	cx.OnKeyWith(windowShortcut, core.KeyOptions{YieldsToMenu: true, Title: func() string { return locales.NewWindow(cx) }}, func() {
		if w.session.GetUntracked() != nil && !w.lock.locked.GetUntracked() {
			w.openAnother()
		}
	})
	w.self.OnClosing(cx, func(c *desktop.WindowClosing) {
		// The last one ends the app, which quit asks about.
		if len(w.windows) == 1 || !w.holding() {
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

// leaveAccount has every window start with the first account of who signs in next.
func (s *state) leaveAccount() {
	for _, w := range s.windows {
		w.account.Set("")
	}
}
