package workflows_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const day = 24 * time.Hour

func TestSetRetention(t *testing.T) {
	c, _ := client()
	ctx := t.Context()
	was := workflows.Retention{Success: 3 * day, Error: 30 * day}
	if _, err := c.SetRetention(ctx, account, "order-fulfilment", was, workflows.Retention{Success: 7 * day}); err != nil {
		t.Fatal(err)
	}
	versions, err := c.Versions(ctx, account, "order-fulfilment")
	if err != nil || len(versions) != 4 || versions[0].Retention != (workflows.Retention{Success: 7 * day}) {
		t.Fatalf("the versions are %+v, %v", versions, err)
	}
	if v := versions[0]; v.Concurrency != 50 || v.Steps != 2000 || v.Class != "OrderFulfilment" {
		t.Fatalf("the limits are gone: %+v", v)
	}
	if _, err := c.SetRetention(ctx, account, "order-fulfilment", was, workflows.Retention{}); !errors.Is(err, workflows.ErrChanged) {
		t.Fatalf("over what somebody else set: %v", err)
	}
	if _, err := c.SetRetention(ctx, account, "order-fulfilment", versions[0].Retention, workflows.Retention{Error: 31 * day}); session.KindOf(err) != session.KindOther || errors.Is(err, workflows.ErrChanged) {
		t.Fatalf("longer than any plan: %v", err)
	}
	// What the user did not change is not theirs to change back.
	if got, err := c.SetRetention(ctx, account, "order-fulfilment", was, workflows.Retention{Success: was.Success, Error: day}); !errors.Is(err, workflows.ErrChanged) || got != versions[0].Retention {
		t.Fatalf("over another error retention: %+v, %v", got, err)
	}
	seen := workflows.Retention{Success: 7 * day, Error: 30 * day}
	if got, err := c.SetRetention(ctx, account, "order-fulfilment", seen, workflows.Retention{Success: day, Error: 30 * day}); err != nil || got != (workflows.Retention{Success: day}) {
		t.Fatalf("beside another error retention: %+v, %v", got, err)
	}
	// The schedules are the workflow's own, and stay.
	before, err := c.Get(ctx, account, "weekly-digest")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetRetention(ctx, account, "weekly-digest", workflows.Retention{}, workflows.Retention{Success: time.Hour, Error: day}); err != nil {
		t.Fatal(err)
	}
	if after, err := c.Get(ctx, account, "weekly-digest"); err != nil || !slices.Equal(after.Schedules, before.Schedules) {
		t.Fatalf("the schedules are %+v, %v", after.Schedules, err)
	}
	if _, err := c.SetRetention(ctx, account, "legacy-import", workflows.Retention{}, was); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("of a Worker that is gone: %v", err)
	}
	if _, err := c.SetRetention(ctx, account, "nothing", workflows.Retention{}, was); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("of no workflow: %v", err)
	}
}

// TestSetRetentionKeeps sends back what a newer Cloudflare says of the limits, and nothing for what is null.
func TestSetRetentionKeeps(t *testing.T) {
	s := cftest.New()
	version := `{"id":"v","class_name":"W","created_on":"2026-12-01T09:30:00.000Z","modified_on":"2026-12-01T09:30:00.000Z","language":"javascript","concurrency":{"limit":5,"per_key":"user"},"limits":null,"default_retention":{"success_retention":3600000,"error_retention":null,"step_retention":60000}}`
	answer := func(result string) func(*cftest.Request) cftest.Response {
		return func(*cftest.Request) cftest.Response {
			return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":`+result+`,"result_info":{"page":1,"per_page":100,"total_pages":1,"count":1,"total_count":1}}`))
		}
	}
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions", answer("["+version+"]"))
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions/{version}", answer(version))
	s.Handle("GET /accounts/{account}/workflows/{workflow}", answer(`{"class_name":"W","script_name":"s","schedules":null}`))
	var got map[string]any
	s.Handle("PUT /accounts/{account}/workflows/{workflow}", func(r *cftest.Request) cftest.Response {
		r.Decode(&got)
		return cftest.Result(nil)
	})
	c := workflows.NewClient(s.Session())
	if _, err := c.SetRetention(t.Context(), account, "w", workflows.Retention{Success: time.Hour}, workflows.Retention{Error: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	const want = `{"class_name":"W","concurrency":{"limit":5,"per_key":"user"},"default_retention":{"error_retention":7200000,"step_retention":60000},"script_name":"s"}`
	if text, _ := json.Marshal(got); string(text) != want {
		t.Fatalf("sent %s", text)
	}
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions", answer("null"))
	if _, err := c.SetRetention(t.Context(), account, "w", workflows.Retention{}, workflows.Retention{Error: day}); !errors.Is(err, workflows.ErrChanged) {
		t.Fatalf("without a version: %v", err)
	}
}

func TestEditRetention(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 360)
	open(app, "order-fulfilment")
	press(app, "id:tab-details")
	press(app, "role:button Complete or terminated")
	app.WaitFor("id:retention-form-submit", wait)
	if app.Enabled("id:retention-form-submit") {
		t.Fatal("nothing is changed yet")
	}
	for _, id := range []string{"retention-success", "retention-error", "retention-form-submit"} {
		inside(t, app, id)
	}
	press(app, "id:retention-success")
	press(app, "id:retention-success-336")
	// Somebody else changes it meanwhile.
	c := workflows.NewClient(s.Session())
	if _, err := c.SetRetention(t.Context(), account, "order-fulfilment", workflows.Retention{Success: 3 * day, Error: 30 * day}, workflows.Retention{Success: day, Error: 7 * day}); err != nil {
		t.Fatal(err)
	}
	press(app, "id:retention-form-submit")
	app.WaitFor("id:retention-form-error", wait)
	see(app, "text:/changed elsewhere meanwhile/")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:retention-form-submit") })
	press(app, "id:retention-form-submit")
	app.WaitForGone("id:retention-form-submit", wait)
	see(app, "text:Retention saved")
	app.WaitUntil(wait, func() bool { return app.Exists("id:kept-success >> text:14 days") })
	if v, err := c.Versions(t.Context(), account, "order-fulfilment"); err != nil || v[0].Retention != (workflows.Retention{Success: 14 * day, Error: 7 * day}) || v[0].Concurrency != 50 {
		t.Fatalf("the versions are %+v, %v", v, err)
	}
}

func TestEditRetentionRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /accounts/{account}/workflows/{workflow}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10001, "workflows.api.error.retention_exceeds_plan")
	})
	app := start(t, s, 900)
	open(app, "image-pipeline")
	press(app, "id:tab-details")
	press(app, "id:kept-error")
	press(app, "id:retention-error")
	press(app, "id:retention-error-720")
	press(app, "id:retention-form-submit")
	app.WaitFor("id:retention-form-error", wait)
	see(app, "text:/retention_exceeds_plan/")
}

// TestRetentionStays has nothing to edit where the Worker is gone.
func TestRetentionStays(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "legacy-import")
	press(app, "id:tab-details")
	app.WaitFor("id:kept-success", wait)
	if app.Exists("role:button Complete or terminated") {
		t.Fatal("the retention can be changed")
	}
}

func TestLookRetention(t *testing.T) {
	for name, width := range map[string]core.Points{"retention": 900, "phone-retention": 360} {
		app := start(t, cftest.Demo(), width)
		open(app, "order-fulfilment")
		press(app, "id:tab-details")
		press(app, "id:kept-success")
		app.WaitFor("id:retention-form-submit", wait)
		app.Screenshot(name)
	}
}
