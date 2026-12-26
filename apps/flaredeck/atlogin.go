package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// atLogin is whether the system opens the app as the user logs in to the computer. The system keeps it, and the user may change it there, so it is asked for whenever the settings open.
type atLogin struct {
	on *core.Signal[bool]
	// refused says that the system did not do what was last chosen.
	refused *core.Signal[bool]
}

func newAtLogin(app *core.Scope) atLogin {
	return atLogin{on: core.NewSignal(app, false), refused: core.NewSignal(app, false)}
}

func (a atLogin) read(app *core.Scope) {
	a.refused.Set(false)
	desktop.LaunchAtLogin(app, a.on.Set)
}

func (a atLogin) choose(app *core.Scope, on bool) {
	desktop.SetLaunchAtLogin(app, on)
	desktop.LaunchAtLogin(app, func(now bool) {
		a.on.Set(now)
		a.refused.Set(now != on)
	})
}

// quiet reports whether the app starts without a window: nobody asked for one at login, and the icon says that the app is there.
func (s *state) quiet() bool {
	return desktop.LaunchedAtLogin(s.app) && s.tray.on.GetUntracked() && desktop.IsAvailable(s.app)
}
