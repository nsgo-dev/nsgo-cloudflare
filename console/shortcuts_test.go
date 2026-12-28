package console_test

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// bound reports whether a key does something now with Control.
func bound(app *nsgotest.App, key string) bool {
	return slices.ContainsFunc(app.KeyCommands(), func(c nsgotest.KeyCommand) bool { return c.Key == "mod+"+key || c.Key == "ctrl+"+key })
}

// TestShortcuts shows the first nine services by their keys, and refreshes, filters and adds on each service's first page.
func TestShortcuts(t *testing.T) {
	noNew := []string{"home", "registrar", "durableobjects", "workflows", "containers", "pages", "workersai", "devices", "securitycenter", "account", "audit", "billing", "analyticsengine"}
	noFind := []string{"home", "aigateway", "account", "audit", "billing"}
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		app := start(t, width, console.View{Session: s.Session(), Services: console.Services()})
		app.WaitFor("id:services", 5*time.Second)
		for i, service := range console.Services() {
			if key := console.ServiceShortcut(i); key != "" {
				app.Key(key)
			} else {
				if width < 720 {
					app.Press("id:leave")
					app.Advance(time.Second)
				}
				app.WaitFor("id:service-"+service.ID, 5*time.Second)
				app.Press("id:service-" + service.ID)
			}
			app.Advance(time.Second)
			app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:refresh") && app.Enabled("id:refresh") })
			before := len(s.Requests())
			app.Key("mod+r")
			app.WaitUntil(5*time.Second, func() bool { return len(s.Requests()) > before })
			app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
			if got, want := bound(app, "n"), !slices.Contains(noNew, service.ID); got != want {
				t.Errorf("%s at %v: a key for something new: %v", service.ID, width, got)
			}
			if slices.Contains(noFind, service.ID) {
				continue
			}
			app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:search") })
			app.Key("mod+f")
			if !app.Find("id:search").Focused {
				t.Errorf("%s at %v: the filter has no focus", service.ID, width)
			}
		}
	}
}

// TestShortcutsUnsaved asks before a key takes away what a service holds, and leaves the keys alone while it asks.
func TestShortcutsUnsaved(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: slices.DeleteFunc(console.Services(), func(s console.Service) bool { return s.ID != "tokens" && s.ID != "zones" })})
	app.WaitFor("id:services", 5*time.Second)
	app.Key("mod+2")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Key("mod+n")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	app.Key("mod+1")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Key("mod+1")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:form-name") {
		t.Fatal("the form went although the user stayed")
	}
	back := "alt+left"
	if nsgotest.Target() == "macos" {
		// In a field of macOS that moves the caret by a word.
		back = "mod+["
	}
	app.Key(back)
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:add", 5*time.Second)
}

// TestShortcutBack leads from a service to the sidebar in a narrow window.
func TestShortcutBack(t *testing.T) {
	app := start(t, 360, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
	app.WaitFor("id:service-queues", 5*time.Second)
	app.Press("id:service-queues")
	app.WaitFor("id:leave", 5*time.Second)
	app.Advance(time.Second)
	app.Key("alt+left")
	app.Advance(time.Second)
	app.WaitFor("id:service-queues", 5*time.Second)
	if app.Exists("id:leave") {
		t.Fatal("the service still shows")
	}
}
