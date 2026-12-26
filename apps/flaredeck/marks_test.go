package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// pinWorker pins the demo account's Worker from its page.
func pinWorker(app *nsgotest.App) {
	for _, step := range []string{"id:service-workers", "id:script-acme-api", "id:worker >> id:more", "id:pin"} {
		app.WaitFor(step, 5*time.Second)
		app.Press(step)
	}
	app.WaitFor("id:pinned-0", 5*time.Second)
}

// TestMarks keeps what is pinned for the next launch, apart from another sign-in's, and forgets it with the sign-in.
func TestMarks(t *testing.T) {
	keys := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	first := launch(t, twoPeople(), keys, nil, 1120)
	pinWorker(first)
	first.Settle()
	if stored := storedBy(first)["marks"]; !strings.Contains(stored, "acme-api") || strings.Contains(stored, "acme-secret") {
		t.Errorf("the storage has %s", stored)
	}

	app := launch(t, twoPeople(), keys, storedBy(first), 1120)
	app.WaitFor("id:pinned-0", 5*time.Second)
	choose(app, "id:add-sign-in")
	signInWith(app, "side-secret")
	inUse(app, "Side Projects")
	if app.Exists("id:pinned-0") {
		t.Error("another sign-in has the pins")
	}
	choose(app, "id:use-"+secretAccount)
	inUse(app, "Acme Labs")
	app.WaitFor("id:pinned-0", 5*time.Second)
	choose(app, "id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	app.Settle()
	if stored := storedBy(app)["marks"]; strings.Contains(stored, "acme-api") {
		t.Errorf("after signing out the storage has %s", stored)
	}
}

// TestMarksRolled gives the pins of a sign-in to the one that takes its place.
func TestMarksRolled(t *testing.T) {
	keys := &memory{kept: map[string]string{secretAccount: `{"token":"side-secret"}`}}
	first := launch(t, twoPeople(), keys, nil, 1120)
	inUse(first, "Side Projects")
	pinWorker(first)
	choose(first, "id:add-sign-in")
	signInWith(first, "side-rolled")
	first.WaitFor("id:pinned-0", 5*time.Second)
}

// TestMarksPassing stores nothing of the demo or of a sign-in that lasts until the app quits.
func TestMarksPassing(t *testing.T) {
	demo := desktopApp(t, core.OSLinux, 1120)
	demo.WaitFor("id:connect", 5*time.Second)
	demo.Press("id:demo")
	pinWorker(demo)
	passing := launchWith(t, "acme-secret", twoPeople(), &memory{kept: map[string]string{}}, nil, 1120)
	pinWorker(passing)
	for _, app := range []*nsgotest.App{demo, passing} {
		app.Settle()
		if stored := storedBy(app)["marks"]; strings.Contains(stored, "acme-api") {
			t.Errorf("the storage has %s", stored)
		}
	}
}
