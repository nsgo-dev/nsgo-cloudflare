package main

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// quickActions is how many of them a home screen has room for.
const quickActions = 4

// followShortcuts keeps the quick actions of the app's icon on a home screen: the way to anything, and the first pins. The system shows them to whoever has the phone in hand, so there are none where the app locks.
func (s *state) followShortcuts() {
	app := s.app
	var last []core.Shortcut
	set := false
	app.Effect(func() {
		if !app.Env().CanSetShortcuts() || s.loading.Get() || s.wondering() {
			return
		}
		if _, known := s.account(); !known && !set && s.lasting() {
			// Without a network, those of the last run are still right.
			return
		}
		now := s.shortcuts()
		// What the user opens changes the marks too, and is no news to the home screen.
		if set && slices.Equal(now, last) {
			return
		}
		if core.SetShortcuts(now...) == nil {
			last, set = now, true
		}
	})
}

func (s *state) shortcuts() []core.Shortcut {
	if !s.lasting() {
		return nil
	}
	// The names are SF Symbols. Android looks for drawables of the app, and shows its icon without one.
	magnifier, pin := "", ""
	if s.app.Env().OS() == core.OSIOS {
		magnifier, pin = "magnifyingglass", "pin"
	}
	all := []core.Shortcut{{ID: "find", Title: locales.GoTo(s.app), Icon: magnifier, Link: findLink}}
	a, _ := s.account()
	// One without a name would have the system refuse them all, and keep those of before.
	pins := slices.DeleteFunc(console.Titled(s.app, s.all, s.pins()), func(m console.Mark) bool { return strings.TrimSpace(m.Name) == "" })
	for _, m := range pins[:min(len(pins), quickActions-1)] {
		address := linkTo(a.ID, m.Place)
		all = append(all, core.Shortcut{ID: address, Title: m.Name, Icon: pin, Link: address})
	}
	return all
}
