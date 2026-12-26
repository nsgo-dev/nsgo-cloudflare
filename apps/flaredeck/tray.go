package main

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// tray is the app's icon in the menu bar or the system tray.
type tray struct {
	on preference[bool]
	// keeps says that the app goes on without a window, and missing that the desktop has no place for the icon, without which nobody would find the app again.
	keeps   bool
	missing *core.Signal[bool]
	// checked is when Cloudflare was last asked about an account, and health what it said.
	checked map[checkup]time.Time
	health  *core.Signal[map[checkup]health]
}

func newTray(app *core.Scope) tray {
	return tray{on: newPreference[bool](app, "tray"), missing: core.NewSignal(app, false), checked: map[checkup]time.Time{}, health: core.NewSignalFunc[map[checkup]health](app, nil, nil)}
}

// followTray has the icon there while the user wants it. The app then outlives its last window, on a Mac as apps do there, and elsewhere as long as the icon can be seen.
func (s *state) followTray() {
	app := s.app
	desktop.OnReopen(app, func() { s.present(func(*window) {}) })
	app.Effect(func() {
		if !s.tray.on.Get() || !desktop.IsAvailable(app) {
			return
		}
		icon := desktop.NewTray(app, desktop.TrayOptions{View: s.trayIcon, Menu: s.trayMenu})
		app.Cleanup(func() {
			icon.Remove()
			s.tray.keeps = false
			s.tray.missing.Set(false)
			desktop.SetShutdownMode(app, desktop.ShutdownOnLastWindowClose)
		})
		app.Effect(func() { icon.SetTooltip("Flaredeck · " + s.condition()) })
		app.Effect(func() {
			seen := icon.Visible()
			s.tray.keeps = seen || app.Env().OS() == core.OSMacOS
			s.tray.missing.Set(!seen)
			if s.tray.keeps {
				desktop.SetShutdownMode(app, desktop.ShutdownOnExplicit)
				return
			}
			desktop.SetShutdownMode(app, desktop.ShutdownOnLastWindowClose)
			if len(s.windows) == 0 {
				app.Post(func() { s.present(func(*window) {}) })
			}
		})
	})
}

// trayIcon takes the colours of the bar it is in, which are not the theme's.
func (s *state) trayIcon(cx *core.Scope) core.Node {
	return core.View{Class: "flex-1 items-center justify-center", Children: []core.Node{core.Icon{Class: "size-4 text-black dark:text-white", SVGFunc: func() *core.SVG {
		if h, ok := s.judged(); ok && h.troubled() {
			return lucide.CloudAlert()
		}
		return lucide.Cloud()
	}}}}
}

// trayMenu follows what it reads while it is open too.
func (s *state) trayMenu() []desktop.MenuItem {
	app := s.app
	open, line := s.session.Get() != nil && !s.lock.locked.Get(), desktop.MenuItem{Separator: true}
	condition := desktop.MenuItem{Label: s.condition(), Disabled: true}
	if a, ok := s.account(); open && ok && s.has("home") {
		condition.Disabled, condition.OnSelect = false, func() { s.link.Set(&link{account: a.ID, place: console.Place{Service: "home"}}) }
	}
	items := []desktop.MenuItem{condition, line}
	if pins := s.pins(); open && len(pins) > 0 {
		items = append(items, s.pinItems(pins)...)
		if purges := s.purges(pins); len(purges) > 0 {
			items = append(items, desktop.MenuItem{Label: locales.PurgeCache(app), Items: purges})
		}
		items = append(items, line)
	}
	items = append(items, desktop.MenuItem{Label: locales.OpenApp(app), OnSelect: func() { s.present(func(*window) {}) }})
	if open && s.more() {
		items = append(items, desktop.MenuItem{Label: locales.NewWindow(app), OnSelect: s.openOne})
	}
	return append(items, line, desktop.MenuItem{Label: locales.QuitApp(app), OnSelect: func() { desktop.RequestQuit(app) }})
}

// condition says in one line how the account is, or why Flaredeck does not tell.
func (s *state) condition() string {
	switch {
	case s.lock.locked.Get():
		return locales.Locked(s.app)
	case s.session.Get() == nil && !s.loading.Get():
		return locales.SignedOut(s.app)
	}
	h, ok := s.judged()
	if !ok {
		return locales.Checking(s.app)
	}
	text := h.text(s.app)
	if a, _ := s.account(); len(s.reach.Get()) > 1 {
		text = a.Name + " · " + text
	}
	return text
}

// purges offer to empty the cache of each website among pins.
func (s *state) purges(pins []console.Mark) []desktop.MenuItem {
	ses := s.session.Get()
	if ses.ReadOnly() {
		return nil
	}
	var items []desktop.MenuItem
	var ids []string
	for _, p := range pins {
		if p.Service == "zones" && !slices.Contains(ids, p.Item) {
			ids = append(ids, p.Item)
			items = append(items, desktop.MenuItem{Label: p.Name + "…", OnSelect: func() { s.purge(ses, p) }})
		}
	}
	return items
}

func (s *state) purge(ses *session.Session, website console.Mark) {
	s.present(func(w *window) {
		// Not over a lock, which would let anybody purge and see the name.
		w.confirm.Ask(locales.PurgeTitle(s.app, website.Name), locales.PurgeText(s.app), locales.PurgeEverything(s.app), func(ctx context.Context) error {
			return zones.NewClient(ses).PurgeEverything(ctx, website.Item)
		}, func() { s.notice.Set(locales.Purged(s.app, website.Name)) })
	})
}
