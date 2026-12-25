package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

func TestWalk(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, App)
	at := time.Now()
	step := func(name string) { time.Sleep(1200 * time.Millisecond); app.Advance(300 * time.Millisecond); t.Logf("%s %v", name, time.Since(at).Round(time.Millisecond)); app.Screenshot(name) }
	app.WaitFor("id:connect", 5*time.Second)
	step("01-connect")
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	step("02-services")
	app.Press("id:service-zones")
	step("03-zones")
	app.Press("id:zone-" + cftest.ZoneID)
	step("04-zone")
	app.Press("id:page-dns")
	step("05-dns")
	app.Back()
	step("06-back")
	app.Back()
	step("07-back")
	if !app.Exists("id:services") {
		app.Back()
		step("08-back")
	}
	for _, s := range console.Services() {
		app.ScrollIntoView("id:service-" + s.ID)
		app.Press("id:service-" + s.ID)
		step("s-" + s.ID)
		if app.Exists("id:failure") {
			t.Errorf("%s fails to load", s.ID)
		}
		if !app.Exists("id:services") {
			app.Back()
		}
		app.WaitFor("id:services", 5*time.Second)
		time.Sleep(time.Second)
	}
}
