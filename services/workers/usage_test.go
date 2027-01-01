package workers_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// usageDataset is in the query of the account's usage and in no other.
const usageDataset = "pagesFunctionsInvocationsAdaptiveGroups"

// counted answers the account's usage with today's requests and the rows of its scripts.
func counted(s *cftest.Server, workersToday, pagesToday int, scripts string) {
	s.HandleGraphQL(usageDataset, func(*cftest.Request) cftest.Response {
		sum := func(n int) []any { return []any{map[string]any{"sum": map[string]any{"requests": n}}} }
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"workers": sum(workersToday), "pages": sum(pagesToday), "scripts": json.RawMessage(scripts)}}}}})
		return cftest.Raw("application/json", body)
	})
}

func TestUsage(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	u, err := c.Usage(ctx, account)
	if err != nil || u.Today == 0 {
		t.Fatalf("Usage = %+v, %v", u, err)
	}
	m, err := c.Metrics(ctx, account, "acme-api", workers.Last24Hours)
	if err != nil || u.Scripts["acme-api"] != (workers.Traffic{Requests: int(m.Requests.Total), Errors: int(m.Errors.Total)}) {
		t.Errorf("the list has %+v for a script with %v requests and %v errors, %v", u.Scripts["acme-api"], m.Requests.Total, m.Errors.Total, err)
	}

	counted(s, 61_200, 1_300, `[{"dimensions":{"scriptName":"auth"},"sum":{"requests":7,"errors":2}}]`)
	if u, err := c.Usage(ctx, account); err != nil || u.Today != 62_500 || len(u.Scripts) != 1 || u.Scripts["auth"] != (workers.Traffic{Requests: 7, Errors: 2}) {
		t.Errorf("Usage = %+v, %v", u, err)
	}
	// An account without rows had no requests; an answer without the account says nothing.
	for body, fails := range map[string]bool{`{"data":{"viewer":{"accounts":[{"workers":[],"pages":[],"scripts":[]}]}}}`: false, `{"data":{"viewer":{"accounts":[]}}}`: true} {
		s.HandleGraphQL(usageDataset, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(body)) })
		if u, err := c.Usage(ctx, account); (err != nil) != fails || u.Today != 0 || len(u.Scripts) != 0 {
			t.Errorf("%s: %+v, %v", body, u, err)
		}
	}
	s.HandleGraphQL(usageDataset, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := c.Usage(ctx, account); session.KindOf(err) != session.KindForbidden {
		t.Errorf("a refusal: %v", err)
	}
}

// TestUsageTime asks for the day of the Free plan, which begins at midnight in UTC.
func TestUsageTime(t *testing.T) {
	s := cftest.Demo()
	var asked struct {
		Variables struct{ Midnight, From, To time.Time }
	}
	s.HandleGraphQL(usageDataset, func(r *cftest.Request) cftest.Response {
		r.Decode(&asked)
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{}]}}}`))
	})
	if _, err := workers.NewClient(s.Session()).Usage(t.Context(), account); err != nil {
		t.Fatal(err)
	}
	v := asked.Variables
	year, month, day := v.To.UTC().Date()
	if !v.Midnight.Equal(time.Date(year, month, day, 0, 0, 0, 0, time.UTC)) || v.To.Sub(v.From) > 24*time.Hour || v.To.Sub(v.From) < 23*time.Hour {
		t.Errorf("asked %+v", v)
	}
}

func TestListTraffic(t *testing.T) {
	s := cftest.Demo()
	counted(s, 61_200, 1_300, `[{"dimensions":{"scriptName":"acme-api"},"sum":{"requests":48210,"errors":12}},{"dimensions":{"scriptName":"auth"},"sum":{"requests":1000,"errors":500}}]`)
	app := start(t, s, 900)
	app.WaitFor("text:62,500 · Free plan: 100,000", wait)
	app.WaitFor("id:script-acme-api >> text:48,210", wait)
	if v := app.Find("id:free-plan"); v.Props.Label != "Requests today (UTC)" {
		t.Errorf("the bar is called %q", v.Props.Label)
	}
	for id, want := range map[string]string{"script-acme-api": "Requests, 24 h 48,210, Errors 12", "script-auth": "Errors 500", "script-webhooks": "Requests, 24 h 0, Errors 0"} {
		if !app.Exists("label:/" + want + "/") {
			t.Errorf("%s is not read with %q", id, want)
		}
	}
	counted(s, 1_250_310, 0, `[]`)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:1,250,310 · Free plan: 100,000", wait)
	app.WaitForGone("text:48,210", wait)
}

// TestTrafficPhone has the numbers with their words, as no titles are over them, and all of it within the width.
func TestTrafficPhone(t *testing.T) {
	s := cftest.Demo()
	counted(s, 61_200, 1_300, `[{"dimensions":{"scriptName":"acme-api"},"sum":{"requests":48210,"errors":12}},{"dimensions":{"scriptName":"auth"},"sum":{"requests":1,"errors":0}}]`)
	app := start(t, s, 360)
	app.WaitFor("id:script-acme-api >> text:48,210 requests", wait)
	app.WaitFor("id:script-acme-api >> text:12 errors", wait)
	app.WaitFor("id:script-auth >> text:1 request", wait)
	if !app.Exists("label:/^acme-api, .*48,210 requests, 12 errors/") {
		t.Error("the row is not read with its numbers")
	}
	for _, selector := range []string{"id:usage", "id:today", "id:script-acme-api >> text:48,210 requests", "id:script-acme-api >> text:12 errors"} {
		if f := app.Find(selector).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 || f.Size.Width == 0 {
			t.Errorf("%s spans %v of 360 points", selector, f)
		}
	}
}

// TestUsageFailure keeps the list beside why its numbers are missing.
func TestUsageFailure(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL(usageDataset, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("id:trouble", wait)
	app.WaitFor("id:script-acme-api", wait)
	if app.Exists("id:usage") {
		t.Error("a day without numbers shows")
	}
	counted(s, 5, 0, `[]`)
	app.Press("id:try-again")
	app.WaitFor("text:5 · Free plan: 100,000", wait)
	app.WaitForGone("id:trouble", wait)
}

// TestLookUsage saves how the list looks with its numbers; only a run on a platform draws.
func TestLookUsage(t *testing.T) {
	for name, width := range map[string]core.Points{"usage": 960, "phone-usage": 390} {
		s := cftest.Demo()
		rows := []string{}
		for _, r := range []struct{ name, sum string }{{"acme-api", `{"requests":41020,"errors":388}`}, {"auth", `{"requests":38090,"errors":95}`}, {"docs-search", `{"requests":3809,"errors":9}`},
			{"image-resizer", `{"requests":8790,"errors":21}`}, {"order-queue", `{"requests":1758,"errors":4}`}, {"webhooks", `{"requests":659,"errors":84}`}} {
			rows = append(rows, `{"dimensions":{"scriptName":"`+r.name+`"},"sum":`+r.sum+`}`)
		}
		counted(s, 61_200, 1_300, "["+strings.Join(rows, ",")+"]")
		app := start(t, s, width)
		app.WaitFor("id:script-acme-api >> text:/41,020/", wait)
		app.Advance(time.Second)
		app.Screenshot(name)
	}
}
