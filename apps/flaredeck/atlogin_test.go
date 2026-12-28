package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestAtLogin has the system open the app at login and shows what the system says, which the user may have changed there.
func TestAtLogin(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := guarded(t, &doorman{}, &counted{people: twoPeople()}, oneSaved(), nil, width, core.OSMacOS)
		inUse(app, "Acme Labs")
		on := func(want bool) {
			t.Helper()
			app.WaitUntil(5*time.Second, func() bool { return app.Find("id:at-login").Props.Checked == want })
		}
		app.LaunchAtLogin = true
		app.Press("id:settings")
		app.WaitFor("id:at-login", 5*time.Second)
		on(true)
		app.Press("id:at-login")
		on(false)
		if app.LaunchAtLogin {
			t.Error("the system still opens the app")
		}
		app.RefuseLaunchAtLogin = true
		app.Press("id:at-login")
		app.WaitFor("text:/did not allow/", 5*time.Second)
		on(false)
		app.RefuseLaunchAtLogin = false
		app.Press("id:at-login")
		app.WaitForGone("text:/did not allow/", 5*time.Second)
		on(true)
		fits(t, app, width)
	}
}

// TestAtLoginQuiet opens no window at login while the icon is there to open one.
func TestAtLoginQuiet(t *testing.T) {
	onlyHeadless(t)
	start := func(stored map[string]string, atLogin bool) *nsgotest.App {
		t.Setenv(tokenVariable, "")
		return nsgotest.StartApp(t, func(app *core.Scope) {
			open(app, session.Config{HTTPClient: &http.Client{Transport: twoPeople()}}, oneSaved())
		}, nsgotest.Size(1120, 720), nsgotest.Storage(stored),
			nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en-US", LaunchedAtLogin: atLogin}))
	}
	icon := map[string]string{"tray": stores("true")}
	app := start(icon, true)
	says(t, app, troubles)
	if n := len(windowsOf(app)); n != 0 {
		t.Fatalf("%d windows opened at login", n)
	}
	chooseTray(app, "Open Flaredeck")
	if n := len(windowsOf(app)); n != 1 {
		t.Fatalf("%d windows are open after asking for one", n)
	}
	inUse(app, "Acme Labs")
	for name, app := range map[string]*nsgotest.App{"at a launch by the user": start(icon, false), "at login without the icon": start(nil, true)} {
		if n := len(windowsOf(app)); n != 1 {
			t.Errorf("%d windows opened %s", n, name)
		}
	}
	// The icon turns out to have no place.
	app = start(icon, true)
	app.SetTrayVisible("index:0", false)
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
}
