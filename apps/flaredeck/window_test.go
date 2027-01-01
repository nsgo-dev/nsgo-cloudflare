package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// windowed is the app on the sample account, where it can have more than one window, and its state.
func windowed(t *testing.T) (*nsgotest.App, *state) {
	t.Helper()
	notOnMac(t, "the app has one window on a Mac")
	t.Setenv(tokenVariable, "")
	var s *state
	app := nsgotest.StartApp(t, func(app *core.Scope) { s = open(app, session.Config{}, app.Secrets()) }, nsgotest.Size(1120, 720), nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:connect", 5*time.Second)
	if !item(t, app, "File", "New window").Disabled {
		t.Error("there is a second window before the sign-in")
	}
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	return app, s
}

// another opens a second window from the menu, once the first shows the API tokens.
func another(app *nsgotest.App) *nsgotest.Surface {
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.ChooseMenu("File", "New window")
	second := app.Surface("index:1")
	second.WaitUntil(5*time.Second, func() bool { return second.Exists("id:add") && second.Enabled("id:add") })
	return second
}

// fill leaves something unsaved in a window.
func fill(w interface {
	Press(string)
	WaitFor(string, time.Duration) *nsgotest.View
	Type(string, string)
}) {
	w.Press("id:add")
	w.WaitFor("id:form-name", 5*time.Second)
	w.Type("id:form-name", "Deploys")
}

// TestWindows opens a second window where the first is, for each to go its own way with the same sign-in.
func TestWindows(t *testing.T) {
	app, s := windowed(t)
	second := another(app)
	if c := second.Config(); c.Title != "Flaredeck" {
		t.Errorf("the second window is called %q", c.Title)
	}
	second.Press("id:service-queues")
	second.WaitUntil(5*time.Second, func() bool { return second.Exists("id:create") })
	if !app.Exists("id:add") || !item(t, app, "Go", "API tokens").Checked {
		t.Error("the first window went along")
	}
	app.Key("mod+shift+n")
	app.Settle()
	if n := len(app.Surfaces()); n != 3 {
		t.Fatalf("%d windows after the shortcut, not 3", n)
	}
	if !app.Surface("index:2").Close() || !second.Close() {
		t.Fatal("a window with nothing to lose did not close")
	}
	app.ChooseMenu("Go", "Queues")
	app.WaitFor("id:create", 5*time.Second)
	if len(s.windows) != 1 || app.Quits != 0 {
		t.Errorf("%d windows are left, and the app quit %d times", len(s.windows), app.Quits)
	}
}

// TestWindowUnsaved asks in the window that closes about what is in it alone, and before all of them lose what they show.
func TestWindowUnsaved(t *testing.T) {
	app, _ := windowed(t)
	second := another(app)
	fill(second)
	if second.Close() {
		t.Fatal("the window took its form along without a question")
	}
	second.WaitFor("id:confirm", 5*time.Second)
	if app.Exists("id:confirm") {
		t.Error("the other window asks too")
	}
	second.Press("id:confirm-cancel")
	second.WaitForGone("id:confirm", 5*time.Second)
	if !second.Exists("id:form-name") {
		t.Fatal("the form went although the user stayed")
	}
	app.RequestQuit(false)
	second.WaitFor("id:confirm", 5*time.Second)
	second.Press("id:confirm-cancel")
	second.WaitForGone("id:confirm", 5*time.Second)
	if app.Quits != 0 {
		t.Fatal("the app quit with a form open in one window")
	}
	app.Press("id:settings")
	app.WaitFor("id:sign-out", 5*time.Second)
	app.Press("id:sign-out")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)

	second.Close()
	second.WaitFor("id:confirm", 5*time.Second)
	second.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Surfaces()) == 1 })
	if app.Quits != 0 {
		t.Error("the app ended with a window open")
	}
	fill(app)
	if app.CloseWindow() {
		t.Fatal("the last window took its form along without a question")
	}
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
}

// TestWindowsQuit asks in the window that has something to lose, and not in the one opened last.
func TestWindowsQuit(t *testing.T) {
	app, _ := windowed(t)
	second := another(app)
	fill(app)
	app.RequestQuit(false)
	app.WaitFor("id:confirm", 5*time.Second)
	if second.Exists("id:confirm") || app.Quits != 0 {
		t.Fatal("the app quits, or the other window asks")
	}
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
}

// TestWindowFirstCloses leaves the second one with all that the app does.
func TestWindowFirstCloses(t *testing.T) {
	app, s := windowed(t)
	second := another(app)
	if !app.CloseWindow() {
		t.Fatal("the first window did not close")
	}
	if len(s.windows) != 1 {
		t.Fatalf("%d windows are left", len(s.windows))
	}
	second.Press("id:settings")
	second.WaitFor("id:sign-out", 5*time.Second)
	second.Press("id:sign-out")
	second.WaitFor("id:connect", 5*time.Second)
	if !second.Close() {
		t.Fatal("the last window did not close")
	}
}

// TestWindowsLocked locks and opens all windows at once.
func TestWindowsLocked(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), map[string]string{"lock": stores("5")}, 1120, core.OSWindows)
	inUse(app, "Acme Labs")
	second := another(app)
	fill(second)
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.WaitFor("id:lock", 5*time.Second)
	second.WaitFor("id:lock", 5*time.Second)
	if second.Close() {
		t.Fatal("the lock let the window go with its form")
	}
	second.WaitFor("id:confirm", 5*time.Second)
	second.Press("id:confirm-cancel")
	second.WaitForGone("id:confirm", 5*time.Second)
	app.Key("mod+shift+n")
	if n := len(app.Surfaces()); n != 2 {
		t.Errorf("a locked app opened a window: %d", n)
	}
	d.answer = core.BiometricSuccess
	second.Press("id:unlock")
	second.WaitForGone("id:lock", 5*time.Second)
	app.WaitForGone("id:lock", 5*time.Second)
	if !second.Exists("id:form-name") {
		t.Error("the form did not outlive the lock")
	}
}

// TestWindowAlone offers no second window on a phone, which shows one, and on a Mac, whose menu bar would not know which one it is for.
func TestWindowAlone(t *testing.T) {
	onlyHeadless(t)
	t.Setenv(tokenVariable, "")
	for os, idiom := range map[core.OS]core.Idiom{core.OSIOS: core.IdiomPhone, core.OSMacOS: core.IdiomDesktop} {
		app := nsgotest.StartApp(t, alone, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: os, Idiom: idiom, Locale: "en-US"}))
		app.WaitFor("id:connect", 5*time.Second)
		app.Press("id:demo")
		app.WaitFor("id:services", 5*time.Second)
		for _, m := range item(t, app, "File").Items {
			if m.Label == "New window" {
				t.Errorf("%v: the menu offers a window", os)
			}
		}
		app.Key("mod+shift+n")
		if n := len(app.Surfaces()); n != 1 {
			t.Errorf("%v has %d windows", os, n)
		}
	}
}

// TestLookWindow saves how a second window looks, as TestLook does, and its question.
func TestLookWindow(t *testing.T) {
	app, s := windowed(t)
	// The pictures may be drawn on a Mac, whose menu does not have the item.
	app.Post(s.windows[0].openAnother)
	second := app.Surface("index:1")
	second.WaitUntil(5*time.Second, func() bool { return second.Exists("id:services") })
	second.Press("id:service-tokens")
	second.WaitUntil(5*time.Second, func() bool { return second.Exists("id:add") && second.Enabled("id:add") })
	second.Screenshot("window")
	fill(second)
	second.Close()
	second.WaitFor("id:confirm", 5*time.Second)
	second.Screenshot("window-close")
}

// TestWindowMenus has each window's own menu act on it, where a window has one.
func TestWindowMenus(t *testing.T) {
	onlyHeadless(t)
	for _, os := range []core.OS{core.OSWindows, core.OSLinux} {
		app := desktopApp(t, os, 1120)
		app.WaitFor("id:connect", 5*time.Second)
		app.Press("id:demo")
		app.WaitFor("id:services", 5*time.Second)
		second := another(app)
		app.ChooseMenu("Go", "Queues")
		app.WaitFor("id:create", 5*time.Second)
		if !second.Exists("id:add") || second.Exists("id:create") {
			t.Errorf("%v: the menu of one window acts on the other", os)
		}
	}
}
