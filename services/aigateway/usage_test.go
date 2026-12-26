package aigateway_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
)

const usage = "aiGatewayRequestsAdaptiveGroups"

func TestUsage(t *testing.T) {
	c := aigateway.NewClient(cftest.Demo().Session(), cftest.AccountID)
	for period, want := range map[aigateway.Period]int{aigateway.Last24Hours: 24, aigateway.Last7Days: 7, aigateway.Last30Days: 30} {
		u, err := c.Usage(t.Context(), "production", period)
		if err != nil || len(u.Times) != want || len(u.Each) != want || len(u.Models) != 5 || u.Total.Requests == 0 || u.Total.Errors == 0 || u.Total.Cost == 0 {
			t.Fatalf("Usage over period %d = %+v, %v", period, u, err)
		}
		if r := u.Total.CacheRate(); r < .1 || r > .3 {
			t.Errorf("the cache rate is %v", r)
		}
		var each, models, providers float64
		for _, c := range u.Each {
			each += c.Tokens()
		}
		for _, m := range u.Models {
			models += m.Tokens()
		}
		list := u.Providers()
		for _, p := range list {
			if p.Model != "" {
				t.Errorf("a provider has the model %q", p.Model)
			}
			providers += p.Tokens()
		}
		if each != u.Total.Tokens() || models != each || providers != each {
			t.Errorf("tokens: %v over time, %v in all, %v by model, %v by provider", each, u.Total.Tokens(), models, providers)
		}
		if len(list) != 4 || list[0].Provider != "openai" || !slices.IsSortedFunc(list, func(a, b aigateway.ModelCounts) int { return int(b.Requests - a.Requests) }) {
			t.Errorf("Providers = %+v", list)
		}
	}
	if u, err := c.Usage(t.Context(), "experiments", aigateway.Last7Days); err != nil || u.Total != (aigateway.Counts{}) || len(u.Times) != 7 {
		t.Errorf("Usage of an idle gateway = %+v, %v", u, err)
	}

	s := cftest.Demo()
	c = aigateway.NewClient(s.Session(), cftest.AccountID)
	for name, answer := range map[string]string{"no accounts": `{"data":{"viewer":{"accounts":[]}}}`, "null": `{"data":null}`, "a time it cannot read": `{"data":{"viewer":{"accounts":[{"groups":[{"count":1,"dimensions":{"time":"soon"}}]}]}}}`, "an error": `{"data":null,"errors":[{"message":"unknown field \"tokensIn\""}]}`} {
		s.HandleGraphQL(usage, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(answer)) })
		if u, err := c.Usage(t.Context(), "production", aigateway.Last24Hours); err == nil {
			t.Errorf("%s: %+v", name, u)
		}
	}
	// What a group leaves out is none, and one of another time is left out.
	s.HandleGraphQL(usage, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{"groups":[{"count":3,"dimensions":{"time":"`+time.Now().UTC().Truncate(time.Hour).Format(time.RFC3339)+`"}},{"count":9,"sum":null,"dimensions":{"time":"2020-01-01T00:00:00Z"}}],"models":null}]}}}`))
	})
	if u, err := c.Usage(t.Context(), "production", aigateway.Last24Hours); err != nil || u.Total != (aigateway.Counts{Requests: 3}) || u.Each[23].Requests != 3 || len(u.Models) != 0 {
		t.Errorf("Usage = %+v, %v", u, err)
	}
}

func TestAnalytics(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "production")
	if len(requested(s, "POST /graphql")) > 0 {
		t.Fatal("the numbers load before they show")
	}
	app.Press("id:tab-analytics")
	app.WaitFor("id:chart", wait)
	for id, begins := range map[string]string{"metric-requests": "Requests, ", "metric-tokens": "Tokens, ", "metric-cost": "Cost, $", "metric-errors": "Errors, ", "metric-cache-rate": "Cache rate, 1"} {
		if got := app.Find("id:" + id).Props.Label; !strings.HasPrefix(got, begins) || strings.Contains(got, "—") {
			t.Errorf("%s is read as %q", id, got)
		}
	}
	if !strings.HasSuffix(app.Find("id:metric-cache-rate").Props.Label, "%") {
		t.Errorf("the cache rate is %q", app.Find("id:metric-cache-rate").Props.Label)
	}
	app.WaitFor("id:rank-1 >> text:OpenAI", wait)
	if app.Exists("id:rank-5") {
		t.Error("a provider is there twice")
	}
	app.Press("id:by-model")
	app.WaitFor("id:rank-5 >> text:text-embedding-3-small", wait)
	app.WaitFor("id:rank-2 >> text:/Anthropic · .* tokens · \\$/", wait)
	app.Press("id:metric-errors")
	app.WaitFor("id:chart", wait)
	if label := app.Find("id:chart").Props.Label; !strings.Contains(label, "Errors") {
		t.Errorf("the chart is of %q", label)
	}
	app.Press("id:period-month")
	app.WaitUntil(wait, func() bool { return len(requested(s, "POST /graphql")) == 2 })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(wait, func() bool { return len(requested(s, "POST /graphql")) == 3 })

	idle := open(t, cftest.Demo(), 900, "experiments")
	idle.Press("id:tab-analytics")
	idle.WaitFor("id:no-data", wait)
	if idle.Exists("id:count-by") {
		t.Error("an idle gateway has providers")
	}
}

func TestAnalyticsRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL(usage, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := open(t, s, 900, "production")
	app.Press("id:tab-analytics")
	app.WaitFor("id:failure", wait)
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": nil, "models": nil}}}}})
	s.HandleGraphQL(usage, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", body) })
	app.Press("id:retry")
	app.WaitFor("id:no-data", wait)
}

func TestAnalyticsPhone(t *testing.T) {
	app := open(t, cftest.Demo(), 360, "production")
	app.Press("id:tab-analytics")
	app.WaitFor("id:rank-1", wait)
	app.Press("id:by-model")
	app.WaitFor("id:rank-5", wait)
	within(t, app, 360, "metric-requests", "metric-tokens", "metric-cost", "metric-errors", "metric-cache-rate", "chart")
	for _, id := range []string{"rank-1", "rank-3"} {
		if f := app.Find("id:" + id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s spans %v of 360 points", id, f)
		}
	}
}

// TestLookAnalytics saves how the numbers look; only a run on a platform draws.
func TestLookAnalytics(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		app := open(t, cftest.Demo(), width, "production")
		app.Press("id:tab-analytics")
		app.WaitFor("id:rank-1", wait)
		app.Advance(time.Second)
		app.Screenshot("analytics" + name)
		app.Press("id:metric-cost")
		app.Press("id:by-model")
		app.Press("id:period-month")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
		app.Advance(time.Second)
		app.Screenshot("analytics-models" + name)
	}
}
