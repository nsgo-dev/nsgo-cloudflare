package r2_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// queueID is the ID of a queue of the demo's.
func queueID(t *testing.T, s *cftest.Server, name string) string {
	t.Helper()
	list, err := queues.NewClient(s.Session()).List(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(q queues.Queue) bool { return q.Name == name })
	return list[i].ID
}

// TestNotifications adds and removes one at a time, and leaves the others of the same queue.
func TestNotifications(t *testing.T) {
	s := cftest.Demo()
	c, ctx, to := r2.NewClient(s.Session()), t.Context(), queueID(t, s, "image-uploads")
	first, err := c.Notifications(ctx, account, assets)
	if err != nil || len(first) != 1 || first[0].QueueName != "image-uploads" || first[0].Prefix != "images/" || first[0].Created.IsZero() || !slices.Equal(first[0].Actions, r2.CreateActions) {
		t.Fatalf("Notifications = %+v, %v", first, err)
	}
	if err := c.AddNotification(ctx, account, assets, r2.Notification{QueueID: to, Actions: []string{"PutObject"}, Prefix: "images/products/"}); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Fatalf("one that overlaps: %v", err)
	}
	if err := c.AddNotification(ctx, account, assets, r2.Notification{QueueID: to, Actions: r2.DeleteActions, Prefix: "images/"}); err != nil {
		t.Fatal(err)
	}
	both, err := c.Notifications(ctx, account, assets)
	if err != nil || len(both) != 2 {
		t.Fatalf("Notifications = %+v, %v", both, err)
	}
	if err := c.RemoveNotification(ctx, account, assets, r2.Notification{QueueID: to}); !errors.Is(err, r2.ErrNotification) {
		t.Fatalf("one without an ID: %v", err)
	}
	for range 2 {
		if err := c.RemoveNotification(ctx, account, assets, first[0]); err != nil {
			t.Fatal(err)
		}
	}
	left, err := c.Notifications(ctx, account, assets)
	if err != nil || len(left) != 1 || !slices.Equal(left[0].Actions, r2.DeleteActions) {
		t.Fatalf("Notifications = %+v, %v", left, err)
	}
	if _, err := c.Notifications(ctx, account, r2.Ref{Name: "nowhere"}); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("those of a bucket that is not there: %v", err)
	}
}

// TestNotificationSettings sends a bucket's events to a queue from its settings, on a phone's width.
func TestNotificationSettings(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:settings")
	app.WaitFor("id:notification-image-uploads >> text:/^Object created or overwritten · images\\/….jpg · Thumbnails/", 5*time.Second)
	app.ScrollIntoView("id:add-notification")
	app.Press("id:add-notification")
	app.WaitFor("id:notification-form", 5*time.Second)
	if app.Enabled("id:notification-form-submit") {
		t.Fatal("it can be added without a queue")
	}
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:notify-queue") })
	app.Press("id:notify-queue")
	app.Press("role:option >> text:/^orders$/")
	app.Press("id:notification-form-submit")
	app.WaitFor("text:/overlaps an existing/", 5*time.Second)
	app.Press("id:notify-stored")
	if app.Enabled("id:notification-form-submit") {
		t.Fatal("it can be added without an event")
	}
	app.Press("id:notify-deleted")
	app.Press("id:notification-form-submit")
	app.WaitFor("id:notification-orders >> text:Object deleted or expired · every object", 5*time.Second)
	remove := "id:notification-orders >> id:notification-remove"
	if got := app.Find(remove).Props.Label; got != "Remove the notification to orders, every object" {
		t.Fatalf("the button is called %q", got)
	}
	app.Press(remove)
	app.WaitFor("text:Stop telling orders?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:notification-orders", 5*time.Second)
	if !app.Exists("id:notification-image-uploads") {
		t.Fatal("another went too")
	}
}

// TestNotificationWithoutQueues takes the queue's ID where the token may not list queues, in Chinese.
func TestNotificationWithoutQueues(t *testing.T) {
	s := cftest.Demo()
	id := queueID(t, s, "newsletter")
	s.Handle("GET /accounts/{account}/queues", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 360, func(e *core.Environment) { e.Locale = "zh-Hans" })
	app.WaitFor("id:bucket-staging", 5*time.Second)
	app.Press("id:bucket-staging")
	app.WaitFor("id:empty", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("text:没有通知", 5*time.Second)
	app.ScrollIntoView("id:add-notification")
	app.Press("id:add-notification")
	app.WaitFor("id:no-queues", 5*time.Second)
	app.Type("id:notify-queue", id)
	app.Press("id:notification-form-submit")
	app.WaitFor("id:notification-newsletter >> text:对象被创建或覆盖 · 所有对象", 5*time.Second)
}

// TestNotificationsFail says why they do not load.
func TestNotificationsFail(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/event_notifications/r2/{bucket}/configuration", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10001, "Not now.")
	})
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("id:notifications >> id:row-failure", 5*time.Second)
}
