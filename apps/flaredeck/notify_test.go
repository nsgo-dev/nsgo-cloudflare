package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestNotify asks for the permission as the switch turns on and not before, stays off without it, and keeps the choice.
func TestNotify(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := demo(t, nil, width)
		app.NotificationAnswer = core.NotificationsDenied
		on := func() bool { return app.Find("id:notify").Props.Checked }
		app.Press("id:settings")
		app.WaitFor("id:notify", 5*time.Second)
		if on() || app.NotificationPermission != core.NotificationsNotAsked {
			t.Fatal("notifications are on, or were asked for, before the user wants any")
		}
		app.ScrollIntoView("id:notify")
		app.Advance(time.Second)
		fits(t, app, width)
		app.Press("id:notify")
		app.WaitFor("text:/does not let Flaredeck show notifications/", 5*time.Second)
		if on() {
			t.Error("notifications are on that the system refuses")
		}
		app.NotificationPermission = core.NotificationsGranted
		app.Press("id:notify")
		app.WaitForGone("text:/does not let Flaredeck show notifications/", 5*time.Second)
		if !on() {
			t.Fatal("the switch stays off")
		}
		next := demo(t, storedBy(app), width)
		next.Press("id:settings")
		next.WaitFor("id:notify", 5*time.Second)
		if !next.Find("id:notify").Props.Checked {
			t.Error("the next launch does not know the choice")
		}
	}
}

// TestNotified shows a build's end only while the window is not in front, and goes back to it from there.
func TestNotified(t *testing.T) {
	onlyHeadless(t)
	env := core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en-US"}
	be := func(app *nsgotest.App, l core.Lifecycle) {
		env.Lifecycle = l
		app.SetEnvironment(env)
	}
	for _, front := range []bool{true, false} {
		app := nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{}, app.Secrets()) }, nsgotest.Size(1120, 720), nsgotest.Environment(env), nsgotest.Storage(map[string]string{"notify": stores("true")}))
		app.NotificationPermission = core.NotificationsGranted
		app.WaitFor("id:demo", 5*time.Second)
		app.Press("id:demo")
		app.WaitFor("id:service-workers", 5*time.Second)
		app.Press("id:service-workers")
		app.WaitFor("id:script-acme-api", 5*time.Second)
		app.Press("id:script-acme-api")
		app.WaitFor("id:tab-builds", 5*time.Second)
		app.Press("id:tab-builds")
		app.WaitFor("text:Building", 5*time.Second)
		if !front {
			be(app, core.LifecycleInactive)
		}
		app.WaitUntil(10*time.Second, func() bool {
			app.Advance(3 * time.Second)
			return !app.Exists("text:Building")
		})
		if front {
			if len(app.Notifications) != 0 {
				t.Errorf("the window in front shows %q", app.Notifications[0].Title)
			}
			continue
		}
		app.WaitUntil(5*time.Second, func() bool { return len(app.Notifications) == 1 })
		n := app.Notifications[0]
		if n.Title != "Build of acme-api finished" || n.Body != "Page orders by cursor" {
			t.Errorf("the notification says %q, %q", n.Title, n.Body)
		}
		be(app, core.LifecycleActive)
		app.Press("id:service-queues")
		app.WaitFor("id:create", 5*time.Second)
		app.PressNotification(n.ID)
		app.WaitFor("id:script-acme-api", 5*time.Second)
	}
}

// press has the user press a notification of service.
func press(app *nsgotest.App, service string) {
	id := "1/" + service + "/" + cftest.AccountID + "/x"
	app.Notifications = append(app.Notifications, core.Notification{ID: id})
	app.PressNotification(id)
}

// TestPressedOverForm leaves a window alone in which a form is open, and goes to the place once it is not.
func TestPressedOverForm(t *testing.T) {
	onlyHeadless(t)
	app, _ := windowed(t)
	app.Press("id:service-queues")
	app.WaitFor("id:create", 5*time.Second)
	app.Press("id:create")
	app.WaitFor("id:queue-name", 5*time.Second)
	app.Type("id:queue-name", "orders-late")
	press(app, "workers")
	app.Settle()
	if !app.Exists("id:queue-name") || app.Find("id:queue-name").Text != "orders-late" {
		t.Fatal("a press on a notification takes the form away")
	}
	app.Press("id:queue-form-cancel")
	app.WaitForGone("id:queue-name", 5*time.Second)
	press(app, "workers")
	app.WaitFor("id:script-acme-api", 5*time.Second)
}

// TestPressedLocked goes to the place once the user has opened the lock.
func TestPressedLocked(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricCancelled}
	app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), map[string]string{"lock": stores("5")}, 1120)
	app.WaitFor("id:unlock", 5*time.Second)
	press(app, "queues")
	app.Settle()
	if !app.Exists("id:unlock") {
		t.Fatal("a press on a notification opens the lock")
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitFor("id:create", 5*time.Second)
	app.WaitFor("id:queue", 5*time.Second)
}

// TestLookNotify saves how the switch looks in the settings, also when the system refuses, as TestLook does.
func TestLookNotify(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := demo(t, nil, width)
		app.NotificationAnswer = core.NotificationsDenied
		app.Press("id:settings")
		app.WaitFor("id:notify", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("notify-%v", width))
		app.Press("id:notify")
		app.WaitFor("text:/does not let Flaredeck show notifications/", 5*time.Second)
		app.Screenshot(fmt.Sprintf("notify-refused-%v", width))
	}
}
