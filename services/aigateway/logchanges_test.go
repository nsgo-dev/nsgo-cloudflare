package aigateway_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
)

const deletion = "DELETE " + gateways + "/{id}/logs"

// all are the logs q finds, on every page.
func all(t *testing.T, c *aigateway.Client, q aigateway.LogQuery) []aigateway.Log {
	t.Helper()
	var logs []aigateway.Log
	for q.Page = 1; q.Page > 0; {
		page, err := c.Logs(t.Context(), "production", q)
		if err != nil {
			t.Fatal(err)
		}
		logs, q.Page = append(logs, page.Logs...), page.Next
	}
	return logs
}

func TestDeleteLogs(t *testing.T) {
	yes, no := true, false
	s := cftest.Demo()
	newest := all(t, aigateway.NewClient(s.Session(), cftest.AccountID), aigateway.LogQuery{})[0].Time
	for name, q := range map[string]aigateway.LogQuery{
		"provider": {Provider: "anthropic"}, "model": {Model: "gpt-5-mini"}, "failed": {Success: &no}, "cached": {Cached: &yes}, "since": {Since: newest.Add(-time.Hour)},
		"several": {Provider: "openai", Success: &yes, Cached: &no, Since: newest.Add(-5 * time.Hour)}, "all": {},
	} {
		t.Run(name, func(t *testing.T) {
			c := aigateway.NewClient(cftest.Demo().Session(), cftest.AccountID)
			before, found := len(all(t, c, aigateway.LogQuery{})), len(all(t, c, q))
			if found == 0 || name != "all" && found == before {
				t.Fatalf("%d of %d logs match", found, before)
			}
			if err := c.DeleteLogs(t.Context(), "production", q); err != nil {
				t.Fatal(err)
			}
			if left, of := len(all(t, c, q)), len(all(t, c, aigateway.LogQuery{})); left != 0 || of != before-found {
				t.Errorf("%d logs that match are left, and %d of %d in all", left, of, before)
			}
		})
	}
}

// TestDeleteLogsUnlike deletes nothing where Cloudflare passes over the filters, or finds nothing by them.
func TestDeleteLogsUnlike(t *testing.T) {
	for name, total := range map[string]any{"passed over": 130, "none": 0, "not said": nil} {
		s := cftest.Demo()
		s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response {
			found := any(20)
			if r.URL.Query().Has("filters.key") {
				found = total
			}
			info := ""
			if found != nil {
				info = fmt.Sprintf(`"total_count":%v,`, found)
			}
			return cftest.Raw("application/json", fmt.Appendf(nil, `{"success":true,"errors":[],"result":[{"id":"a"}],"result_info":{%s"page":1}}`, info))
		})
		s.Handle(deletion, func(*cftest.Request) cftest.Response {
			t.Errorf("%s: logs are deleted", name)
			return cftest.Raw("application/json", []byte(`{"success":true}`))
		})
		c := aigateway.NewClient(s.Session(), cftest.AccountID)
		if err := c.DeleteLogs(t.Context(), "production", aigateway.LogQuery{Provider: "openai"}); err == nil || errors.Is(err, aigateway.ErrNoFilter) != (total != nil) {
			t.Errorf("%s: DeleteLogs = %v", name, err)
		}
		if err := c.DeleteLogs(t.Context(), "production", aigateway.LogQuery{Search: "checkout"}); err == nil {
			t.Error("logs are deleted by a search")
		}
	}
}

// TestDeleteLogsUntil has the filters end where the listing does, which knows no part of a second.
func TestDeleteLogsUntil(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 5e8, time.UTC)
	s := cftest.Demo()
	s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response {
		q, found := r.URL.Query(), 1
		if end, err := time.Parse(time.RFC3339, q.Get("end_date")+q.Get("filters.value")); err != nil || at.After(end) {
			found = 0
		}
		return cftest.Raw("application/json", fmt.Appendf(nil, `{"success":true,"errors":[],"result":[],"result_info":{"total_count":%d}}`, found))
	})
	if err := aigateway.NewClient(s.Session(), cftest.AccountID).DeleteLogs(t.Context(), "production", aigateway.LogQuery{Until: at.Add(4e8)}); err != nil {
		t.Errorf("DeleteLogs = %v", err)
	}
}

// TestDeleteManyLogs asks again for more than go at once, and never for more than there are.
func TestDeleteManyLogs(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"result":[],"result_info":{"total_count":20500}}`))
	})
	var limits []string
	s.Handle(deletion, func(r *cftest.Request) cftest.Response {
		limits = append(limits, r.URL.Query().Get("limit"))
		return cftest.Raw("application/json", []byte(`{"success":true}`))
	})
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	if err := c.DeleteLogs(t.Context(), "production", aigateway.LogQuery{Model: "gpt-5-mini"}); err != nil || strings.Join(limits, " ") != "10000 10000 500" {
		t.Errorf("DeleteLogs = %v, with the limits %q", err, limits)
	}
}

func TestDeleteLogsView(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	app := open(t, s, 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	before := len(all(t, c, aigateway.LogQuery{}))

	// A search has no filter a deletion could go by.
	app.Type("id:log-search", "checkout")
	app.Submit("id:log-search")
	app.WaitUntil(wait, func() bool { return len(app.Query("id:log >> text:gpt-5-mini")) == 1 })
	app.Press("id:more")
	app.WaitFor("id:delete-logs", wait)
	if app.Enabled("id:delete-logs") {
		t.Error("logs can be deleted by a search")
	}
	app.Key("escape")
	app.WaitForGone("id:delete-logs", wait)
	app.Clear("id:log-search")

	choose(app, "provider-filter", "Anthropic")
	choose(app, "status-filter", "Failed")
	app.Press("id:more")
	app.WaitFor("id:delete-logs", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:delete-logs") })
	app.Press("id:delete-logs")
	app.WaitFor("text:/Anthropic · Failed/", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("logs go without the gateway's name")
	}
	failed := false
	matching := len(all(t, c, aigateway.LogQuery{Provider: "anthropic", Success: &failed}))
	app.Type("id:confirm-name", "production")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-match", wait)
	if left := len(all(t, c, aigateway.LogQuery{})); matching == 0 || left != before-matching {
		t.Errorf("%d logs of %d are left, of which %d matched", left, before, matching)
	}
}

func TestDeleteLogsRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle(deletion, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := open(t, s, 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:more")
	app.WaitFor("id:delete-logs", wait)
	app.Press("id:delete-logs")
	app.WaitFor("text:Delete all logs of this gateway?", wait)
	app.Type("id:confirm-name", "production")
	app.Press("id:confirm-action")
	app.WaitFor("text:/lacks the permission/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-cancel", wait)

	// Workers Logs keeps its own time.
	app = open(t, inWorkersLogs(), 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:more")
	app.WaitFor("id:delete", wait)
	if app.Exists("id:delete-logs") {
		t.Error("logs in Workers Logs can be deleted")
	}
}

func TestRate(t *testing.T) {
	c, ctx := aigateway.NewClient(cftest.Demo().Session(), cftest.AccountID), t.Context()
	l := all(t, c, aigateway.LogQuery{})[1]
	for _, r := range []aigateway.Rating{aigateway.Unrated, aigateway.Good, aigateway.Bad, aigateway.Unrated} {
		if err := c.Rate(ctx, "production", l.ID, r); err != nil {
			t.Fatal(err)
		}
		if got, err := c.Rating(ctx, "production", l); err != nil || got != r {
			t.Errorf("Rating = %v, %v; want %v", got, err, r)
		}
	}
}

func TestRateView(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	app := open(t, s, 900, "production")
	read := func() {
		app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
		app.Press("id:log >> text:gpt-5-mini >> nth=0")
		app.WaitFor("id:rate-good", wait)
		app.WaitUntil(wait, func() bool { return app.Enabled("id:rate-good") })
	}
	rated := func(want aigateway.Rating) {
		t.Helper()
		app.WaitUntil(wait, func() bool { return app.Enabled("id:rate-good") })
		for id, r := range map[string]aigateway.Rating{"rate-good": aigateway.Good, "rate-bad": aigateway.Bad} {
			if got := app.Find("id:" + id).Props.Selected; got != (r == want) {
				t.Errorf("%s is selected: %v, with the rating %v", id, got, want)
			}
		}
		if got, err := c.Rating(t.Context(), "production", all(t, c, aigateway.LogQuery{})[0]); err != nil || got != want {
			t.Errorf("Rating = %v, %v; want %v", got, err, want)
		}
	}
	read()
	rated(aigateway.Unrated)
	app.Press("id:rate-good")
	rated(aigateway.Good)
	app.Press("id:rate-bad")
	rated(aigateway.Bad)
	app.Press("label:Back")
	app.WaitForGone("id:log-page", wait)
	read()
	rated(aigateway.Bad)
	app.Press("id:rate-bad")
	rated(aigateway.Unrated)
	s.Handle("PATCH "+gateways+"/{id}/logs/{log}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:rate-good")
	app.WaitFor("text:/lacks the permission/", wait)
	rated(aigateway.Unrated)

	app = open(t, inWorkersLogs(), 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("id:event", wait)
	if app.Exists("id:rating") {
		t.Error("a log in Workers Logs can be rated")
	}
}

func TestRatePhone(t *testing.T) {
	app := open(t, cftest.Demo(), 360, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("id:rate-good", wait)
	within(t, app, 360, "rate-good", "rate-bad")
}

// TestLookLogChanges saves how deleting and rating look; only a run on a platform draws.
func TestLookLogChanges(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		app := open(t, cftest.Demo(), width, "production")
		app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
		app.Press("id:log >> text:gpt-5-mini >> nth=0")
		app.WaitFor("text:/out for delivery today/", wait)
		app.WaitUntil(wait, func() bool { return app.Enabled("id:rate-good") })
		app.Press("id:rate-good")
		app.WaitUntil(wait, func() bool { return app.Find("id:rate-good").Props.Selected })
		app.ScrollIntoView("id:rating")
		app.Advance(time.Second)
		app.Screenshot("log-rated" + name)
		app.Press("label:Back")
		app.WaitForGone("id:log-page", wait)
		choose(app, "status-filter", "Failed")
		app.WaitUntil(wait, func() bool { return !app.Exists("id:log >> text:Success") })
		app.Press("id:more")
		app.WaitFor("id:delete-logs", wait)
		app.Advance(time.Second)
		app.Screenshot("logs-menu" + name)
		app.Press("id:delete-logs")
		app.WaitFor("id:confirm-name", wait)
		app.Advance(time.Second)
		app.Screenshot("logs-delete" + name)
	}
}
