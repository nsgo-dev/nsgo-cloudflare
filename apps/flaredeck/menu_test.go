package main

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// item is the entry of the application menu at path.
func item(t *testing.T, app *nsgotest.App, path ...string) nsgotest.MenuItem {
	t.Helper()
	app.Settle()
	items := app.Menu
	var found nsgotest.MenuItem
	for _, label := range path {
		i := slices.IndexFunc(items, func(m nsgotest.MenuItem) bool { return m.Label == label })
		if i < 0 {
			t.Fatalf("no menu item %q", path)
		}
		found = items[i]
		items = found.Items
	}
	return found
}

func desktopApp(t *testing.T, os core.OS, width core.Points) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	return nsgotest.StartApp(t, alone, nsgotest.Size(width, 720), nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestMenu runs the console's actions from the application menu, and offers there only what the page in front can do.
func TestMenu(t *testing.T) {
	app := desktopApp(t, core.OSMacOS, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	for _, path := range [][]string{{"File", "New…"}, {"Edit", "Find…"}, {"View", "Refresh"}, {"Go", "Back"}, {"Go", "Queues"}} {
		if !item(t, app, path...).Disabled {
			t.Errorf("%q does something at the sign-in page", path)
		}
	}
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.ChooseMenu("Go", "Queues")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:create") && app.Enabled("id:refresh") })
	if m := item(t, app, "Go", "Queues"); !m.Checked || item(t, app, "Go", "Websites").Checked {
		t.Error("the menu does not check the service that shows")
	}
	if item(t, app, "View", "Refresh").Disabled || !item(t, app, "Go", "Back").Disabled {
		t.Error("a service's first page has nothing to refresh, or somewhere to go back to")
	}
	app.ChooseMenu("View", "Refresh")
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.ChooseMenu("Edit", "Find…")
	if !app.Find("id:search").Focused {
		t.Error("the filter has no focus")
	}
	app.ChooseMenu("File", "New…")
	app.WaitFor("id:queue-form", 5*time.Second)
	for _, path := range [][]string{{"File", "New…"}, {"View", "Refresh"}, {"Go", "Queues"}, {"Flaredeck", "Settings…"}} {
		if !item(t, app, path...).Disabled {
			t.Errorf("%q is there under a dialog", path)
		}
	}
	app.Press("id:queue-form-cancel")
	app.WaitForGone("id:queue-form", 5*time.Second)
	app.ChooseMenu("Go", "Websites")
	app.WaitFor("text:example.com", 5*time.Second)
	app.Press("text:example.com")
	app.WaitUntil(5*time.Second, func() bool { return !item(t, app, "Go", "Back").Disabled })
	app.ChooseMenu("Go", "Back")
	app.WaitFor("id:add", 5*time.Second)
	app.ChooseMenu("Flaredeck", "Settings…")
	app.WaitFor("id:sign-out", 5*time.Second)
	if !item(t, app, "View", "Refresh").Disabled || !item(t, app, "Go", "Queues").Disabled {
		t.Error("the menu works on the page under the settings")
	}
}

// TestMenuKeys has each shortcut of the menu do one thing once, on Apple's keys and on others'.
func TestMenuKeys(t *testing.T) {
	for _, os := range []core.OS{core.OSMacOS, core.OSLinux} {
		app := desktopApp(t, os, 1120)
		app.WaitFor("id:connect", 5*time.Second)
		app.Press("id:demo")
		app.WaitFor("id:services", 5*time.Second)
		for i := range 9 {
			app.Key(console.ServiceShortcut(i))
			app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:refresh") && app.Enabled("id:refresh") })
			services := slices.DeleteFunc(slices.Clone(item(t, app, "Go").Items), func(m nsgotest.MenuItem) bool { return !m.Radio })
			if at := slices.IndexFunc(services, func(m nsgotest.MenuItem) bool { return m.Checked }); at != i {
				t.Errorf("%v: key %d shows service %d", os, i+1, at+1)
			}
		}
		app.Press("id:service-queues")
		app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:create") && app.Enabled("id:create") })
		app.Key("mod+n")
		app.WaitFor("id:queue-form", 5*time.Second)
		app.Press("id:queue-form-cancel")
		app.WaitForGone("id:queue-form", 5*time.Second)
		app.Key("mod+,")
		app.WaitFor("id:sign-out", 5*time.Second)
	}
}

// TestSettingsNarrow opens the settings by their key from the sign-in page and from a service of a narrow window, where the sidebar that has them is a page away.
func TestSettingsNarrow(t *testing.T) {
	app := desktopApp(t, core.OSLinux, 360)
	app.WaitFor("id:connect", 5*time.Second)
	app.Key("mod+,")
	app.WaitFor("id:settings-page", 5*time.Second)
	if app.Exists("id:sign-out") {
		t.Error("there is a way out without being in")
	}
	app.Press("role:button Back")
	app.WaitForGone("id:settings-page", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:service-queues", 5*time.Second)
	if !item(t, app, "View", "Refresh").Disabled {
		t.Error("the menu refreshes a page that does not show")
	}
	app.Press("id:service-queues")
	app.WaitFor("id:leave", 5*time.Second)
	app.Advance(time.Second)
	app.Key("mod+,")
	app.WaitFor("id:sign-out", 5*time.Second)
}
