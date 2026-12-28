package main

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// phone is the app in the width of one, where the home screen has quick actions, signed in and with pins.
func phone(t *testing.T, d *doorman, p people, stored map[string]string) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	kept := map[string]string{"console.place": queues, "marks": stores(pinnedPages)}
	for k, v := range stored {
		kept[k] = v
	}
	return nsgotest.StartApp(t, func(app *core.Scope) {
		open(app, session.Config{HTTPClient: &http.Client{Transport: p}}, oneSaved())
	}, nsgotest.Size(360, 720), nsgotest.Storage(kept), nsgotest.AppShortcuts(),
		nsgotest.Environment(environmentOf(core.LifecycleActive)), func(a *nsgotest.App) {
			a.DeviceCredentialAvailable = true
			a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
		})
}

// offers waits until the quick actions are called so.
func offers(t *testing.T, app *nsgotest.App, want ...string) {
	t.Helper()
	app.WaitUntil(5*time.Second, func() bool {
		var titles []string
		for _, s := range app.Shortcuts() {
			titles = append(titles, s.Title)
		}
		return slices.Equal(titles, want)
	})
}

// TestShortcuts opens pins and the finder from the home screen, which has nothing of an account once the user has signed out.
func TestShortcuts(t *testing.T) {
	app := phone(t, &doorman{}, twoPeople(), nil)
	offers(t, app, "Go to…", "example.com · DNS", "acme-api", "example.com")
	app.OpenShortcut(app.Shortcuts()[2].ID)
	app.WaitFor("id:worker", 5*time.Second)
	app.Press("id:worker >> id:more")
	app.WaitFor("id:pin", 5*time.Second)
	app.Press("id:pin")
	offers(t, app, "Go to…", "example.com · DNS", "example.com")
	app.OpenShortcut("find")
	app.WaitFor("id:finder", 5*time.Second)
	app.Key("escape")
	app.WaitForGone("id:finder", 5*time.Second)
	fits(t, app, 360)
}

// TestShortcutsNameless leaves out a pin without a name, for which the system would refuse them all.
func TestShortcutsNameless(t *testing.T) {
	app := phone(t, &doorman{}, twoPeople(), map[string]string{"marks": stores(`{"credentials":{"` + cftest.AccountID + `":{"pinned":[{"service":"workers","item":"nameless","name":""},{"service":"workers","item":"acme-api","name":"acme-api"}]}}}`)})
	offers(t, app, "Go to…", "acme-api")
}

// TestShortcutsGone empties them with the sign-in, for the sample account and while the app locks.
func TestShortcutsGone(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := phone(t, d, twoPeople(), nil)
	all := []string{"Go to…", "example.com · DNS", "acme-api", "example.com"}
	offers(t, app, all...)
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	pick(app, "lock-after", "After 5 minutes")
	offers(t, app)
	pick(app, "lock-after", "Off")
	offers(t, app, all...)
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	offers(t, app)
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Settle()
	offers(t, app)
}

// TestShortcutsOffline leaves what the last run set while Cloudflare cannot be asked which account it is about, and asks again.
func TestShortcutsOffline(t *testing.T) {
	p, back := twoPeople(), false
	p["acme-secret"].Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		if !back {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": "Acme Labs"}})
	})
	app := phone(t, &doorman{}, p, nil)
	app.WaitFor("text:/Authentication error/", 5*time.Second)
	app.Settle()
	if all := app.Shortcuts(); len(all) != 0 {
		t.Errorf("without an answer the app set %v", all)
	}
	app.Post(func() { back = true })
	app.Advance(healthEvery)
	offers(t, app, "Go to…", "example.com · DNS", "acme-api", "example.com")
}

// TestFindLink opens the finder once somebody is signed in, over the settings too.
func TestFindLink(t *testing.T) {
	app := demo(t, nil, 1120)
	app.Press("id:settings")
	app.WaitFor("id:settings-dialog", 5*time.Second)
	app.OpenLinks(findLink)
	app.WaitFor("id:finder", 5*time.Second)
	app.WaitForGone("id:settings-dialog", 5*time.Second)
}
