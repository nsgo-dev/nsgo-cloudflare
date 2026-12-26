package workflows_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestFind(t *testing.T) {
	c, s := client()
	ctx := t.Context()
	all, _, err := c.Find(ctx, account, "order-fulfilment", workflows.Filter{}, "")
	if err != nil || len(all) != 6 {
		t.Fatalf("all are %+v, %v", all, err)
	}
	// The bounds lie between the newest and the one before, and the third and the fourth.
	f := workflows.Filter{From: all[2].Created.Add(-time.Second), To: all[1].Created.Add(time.Second).In(time.FixedZone("", 7200))}
	list, next, err := c.Find(ctx, account, "order-fulfilment", f, "")
	if err != nil || next != "" || len(list) != 2 || list[0].ID != all[1].ID || list[1].ID != all[2].ID {
		t.Fatalf("found %+v, %q, %v", list, next, err)
	}
	want := "?date_end=" + strings.ReplaceAll(f.To.UTC().Format(time.RFC3339), ":", "%3A") + "&date_start=" + strings.ReplaceAll(f.From.UTC().Format(time.RFC3339), ":", "%3A") + "&direction=desc&per_page=50"
	if sent(s, "GET /accounts/"+account+"/workflows/order-fulfilment/instances"+want) != 1 {
		t.Fatalf("asked for %v", s.Requests())
	}
	f.Status = all[1].Status
	if list, _, err = c.Find(ctx, account, "order-fulfilment", f, ""); err != nil || len(list) != 1 || list[0].ID != all[1].ID {
		t.Fatalf("found %+v, %v", list, err)
	}
	// The filter goes with the later pages.
	images, next, err := c.Find(ctx, account, "image-pipeline", workflows.Filter{}, "")
	if err != nil || next == "" {
		t.Fatal(next, err)
	}
	f = workflows.Filter{From: images[len(images)-1].Created.Add(-30 * time.Minute)}
	n := 0
	for next = ""; ; {
		if list, next, err = c.Find(ctx, account, "image-pipeline", f, next); err != nil {
			t.Fatal(err)
		}
		if n += len(list); next == "" {
			break
		}
	}
	if n != len(images)+1 {
		t.Fatalf("found %d of %d", n, len(images)+1)
	}
}

// status is what an instance's row says.
func status(app *nsgotest.App, id, want string) {
	app.WaitFor("id:instance-"+id+" >> text:"+want, wait)
}

func pick(app *nsgotest.App, ids ...string) {
	for _, id := range ids {
		app.WaitFor("id:instance-"+id, wait)
		app.Press("id:instance-" + id + " >> id:select")
	}
	app.WaitFor("id:selected", wait)
}

// act picks what to do with the selected instances.
func act(app *nsgotest.App, action string) {
	press(app, "id:selection-actions")
	press(app, "id:"+action+"-selected")
}

func says(app *nsgotest.App, at string) string {
	app.WaitFor(at, wait)
	return app.Find(at).Text
}

// today is start on the day it is, which a calendar opens at.
func today(t *testing.T, s *session.Session, width core.Points) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return workflows.View{Session: s, AccountID: account} },
		nsgotest.Size(width, 700), nsgotest.WallTime(time.Now()), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

func TestInstanceDates(t *testing.T) {
	s := cftest.Demo()
	app := today(t, s.Session(), 900)
	open(app, "order-fulfilment")
	app.WaitFor("id:instance-order-A-20398", wait)
	app.Press("id:dates")
	now := time.Now()
	cell := now.Format("label:/January 2, 2006/ >> nth=0")
	app.WaitFor(cell, wait)
	app.Press(cell)
	app.Press(cell)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	app.WaitUntil(wait, func() bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool {
			return strings.Contains(r, "date_start="+strings.ReplaceAll(midnight.UTC().Format(time.RFC3339), ":", "%3A")) && strings.Contains(r, "date_end="+strings.ReplaceAll(midnight.AddDate(0, 0, 1).UTC().Format(time.RFC3339), ":", "%3A"))
		})
	})
	app.Key("Escape")
	// The one of 26 hours ago is not of today.
	app.WaitForGone("id:instance-order-A-20398", wait)
}

// TestPauseSeveral pauses those that can be, one after another, and leaves nothing selected.
func TestPauseSeveral(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment")
	pick(app, "order-A-20418", "order-A-20417", "order-A-20398")
	if got := says(app, "id:selected"); got != "3 selected" {
		t.Fatalf("the bar says %q", got)
	}
	if !strings.Contains(app.Find("id:instance-order-A-20418 >> id:select").Props.Label, "order-A-20418") {
		t.Fatal("a checkbox does not say what it selects")
	}
	press(app, "id:selection-actions")
	if app.Enabled("id:resume-selected") {
		t.Fatal("none of these can be resumed")
	}
	press(app, "id:pause-selected")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:selected") && app.Exists("id:dates") })
	see(app, "text:2 instances paused")
	status(app, "order-A-20417", "Paused")
	if n := sent(s, "PATCH "); n != 2 {
		t.Fatalf("%d requests for two instances", n)
	}
	// The dialog of a batch without failures closes by itself.
	app.WaitForGone("id:batch", wait)
	// Selecting all takes what the list shows, and once more none.
	pick(app, "order-A-20417")
	press(app, "id:select-all")
	if got := says(app, "id:selected"); got != "6 selected" {
		t.Fatalf("the bar says %q", got)
	}
	press(app, "id:clear-selection")
	app.WaitForGone("id:selected", wait)
}

// TestTerminateSeveral asks first, and keeps those selected that Cloudflare refused, with why.
func TestTerminateSeveral(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment")
	pick(app, "order-A-20398", "order-A-20411", "order-A-20417", "order-A-20418")
	act(app, "terminate")
	see(app, "text:Terminate 3 instances?")
	see(app, "text:/1 other selected instance stays as it is/")
	press(app, "id:confirm-cancel")
	if n := sent(s, "PATCH "); n != 0 {
		t.Fatalf("%d requests before the answer", n)
	}
	act(app, "terminate")
	app.WaitFor("id:confirm-action", wait)
	// It ends while the question is open.
	if _, err := workflows.NewClient(s.Session()).Terminate(t.Context(), account, "order-fulfilment", "order-A-20417", false); err != nil {
		t.Fatal(err)
	}
	press(app, "id:confirm-action")
	app.WaitFor("id:batch-close", wait)
	see(app, "text:2 instances terminated")
	if got := says(app, "id:batch-count"); got != "3 of 3 · 1 failed" {
		t.Fatalf("the dialog says %q", got)
	}
	see(app, "id:batch-failures >> text:order-A-20417")
	see(app, "id:batch-failures >> text:/finite state/")
	if app.Exists("id:batch-left") {
		t.Fatal("all were tried")
	}
	press(app, "id:batch-close")
	app.WaitForGone("id:batch-failures", wait)
	if got := says(app, "id:selected"); got != "1 selected" {
		t.Fatalf("the bar says %q", got)
	}
	status(app, "order-A-20418", "Terminated")
}

// TestStopBatch lets the request that is out end, and sends no other.
func TestStopBatch(t *testing.T) {
	s := late.New(cftest.Demo())
	app := today(t, s.Session(), 900)
	open(app, "order-fulfilment")
	pick(app, "order-A-20398", "order-A-20405", "order-A-20409")
	first := s.Hold(http.MethodPatch, "/status")
	act(app, "restart")
	press(app, "id:confirm-action")
	see(app, "text:Restarting 3 instances")
	first.Given()
	if got := says(app, "id:batch-count"); got != "0 of 3" {
		t.Fatalf("the dialog says %q", got)
	}
	app.Key("Escape")
	press(app, "id:batch-stop")
	first.Arrive()
	app.WaitFor("id:batch-close", wait)
	if got := says(app, "id:batch-left"); got != "2 instances were not tried" {
		t.Fatalf("the dialog says %q", got)
	}
	press(app, "id:batch-close")
	if got := says(app, "id:selected"); got != "2 selected" {
		t.Fatalf("the bar says %q", got)
	}
	if n := sent(s.Server, "PATCH "); n != 1 {
		t.Fatalf("%d requests after a stop", n)
	}
}

// TestBatchRefused does not try the others with a token that may not.
func TestBatchRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 360)
	open(app, "order-fulfilment")
	pick(app, "order-A-20417", "order-A-20418")
	for _, id := range []string{"select-all", "selected", "clear-selection", "selection-actions"} {
		inside(t, app, id)
	}
	act(app, "pause")
	app.WaitFor("id:batch-close", wait)
	if got := says(app, "id:batch-left"); got != "1 instance was not tried" {
		t.Fatalf("the dialog says %q", got)
	}
	see(app, "id:batch-failures >> text:/Authentication error/")
	for _, id := range []string{"batch-progress", "batch-failures", "batch-close"} {
		inside(t, app, id)
	}
	if n := sent(s, "PATCH "); n != 1 {
		t.Fatalf("%d requests", n)
	}
}

// inside checks that a view is within a window of 360 points.
func inside(t *testing.T, app *nsgotest.App, id string) {
	t.Helper()
	if b := app.Find("id:" + id).Bounds(); b.Size.Width <= 0 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
		t.Errorf("%s is at %+v", id, b)
	}
}

func TestInstancesNarrow(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(app, "order-fulfilment")
	app.WaitFor("id:instance-order-A-20417", wait)
	for _, id := range []string{"search", "status", "dates", "instance-order-A-20417 >> id:select"} {
		inside(t, app, id)
	}
}

func TestLookSeveral(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 360} {
		s := cftest.Demo()
		app := today(t, s.Session(), width)
		open(app, "order-fulfilment")
		app.WaitFor("text:/Kept/", wait)
		app.Press("id:dates")
		app.Advance(time.Second)
		app.Screenshot(prefix + "dates")
		app.Key("Escape")
		app.Advance(time.Second)
		pick(app, "order-A-20411", "order-A-20417", "order-A-20418")
		app.Advance(time.Second)
		app.Screenshot(prefix + "selection")
		act(app, "terminate")
		app.WaitFor("id:confirm-action", wait)
		if _, err := workflows.NewClient(s.Session()).Terminate(t.Context(), account, "order-fulfilment", "order-A-20417", false); err != nil {
			t.Fatal(err)
		}
		press(app, "id:confirm-action")
		app.WaitFor("id:batch-close", wait)
		app.Advance(time.Second)
		app.Screenshot(prefix + "batch")
	}
}
