package aigateway_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
)

// rawGateway is the gateway called id as Cloudflare has it.
func rawGateway(t *testing.T, s *cftest.Server, id string) map[string]any {
	t.Helper()
	raw := map[string]any{}
	if err := s.Session().JSON(t.Context(), http.MethodGet, "accounts/"+cftest.AccountID+"/ai-gateway/gateways/"+id, nil, nil, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHandling(t *testing.T) {
	s := cftest.Demo()
	c, ctx := aigateway.NewClient(s.Session(), cftest.AccountID), t.Context()
	g, err := c.Gateway(ctx, "production")
	want := aigateway.Handling{RetryAttempts: 3, RetryDelay: 500 * time.Millisecond, RetryBackoff: aigateway.Exponential, LogLimit: 1_000_000, DeleteOldest: true}
	want.Guardrails.Prompts[aigateway.PromptInjection], want.Guardrails.Prompts[aigateway.Privacy], want.Guardrails.Prompts[aigateway.IndiscriminateWeapons] = aigateway.Block, aigateway.Flag, aigateway.Block
	want.Guardrails.Answers[aigateway.Privacy], want.Guardrails.Answers[aigateway.IndiscriminateWeapons] = aigateway.Flag, aigateway.Block
	if err != nil || g.Handling != want {
		t.Fatalf("Handling = %+v, %v; want %+v", g.Handling, err, want)
	}
	if len(g.DLP) != 1 || !g.DLP[0].Enabled || !g.DLP[0].Prompts || g.DLP[0].Answers || g.DLP[0].Action != aigateway.Block || len(g.DLP[0].Profiles) != 1 {
		t.Errorf("DLP = %+v", g.DLP)
	}
	if len(g.SpendLimits) != 1 || g.SpendLimits[0].Limit != 50 || g.SpendLimits[0].Window != 24*time.Hour || !slices.Equal(g.SpendLimits[0].For, []string{"Anthropic"}) {
		t.Errorf("SpendLimits = %+v", g.SpendLimits)
	}
	if len(g.Exports) != 1 || g.Exports[0] != (aigateway.Export{Address: "https://otel.example.com/v1/traces", Protobuf: true}) {
		t.Errorf("Exports = %+v", g.Exports)
	}

	before := rawGateway(t, s, "production")
	h := g.Handling
	h.RetryAttempts, h.Guardrails.Prompts[aigateway.Privacy], h.Guardrails.Answers[aigateway.Hate] = 0, aigateway.Ignore, aigateway.Block
	if changed, err := c.SetHandling(ctx, "production", h); err != nil || changed.RetryAttempts != 0 || changed.Guardrails != h.Guardrails || changed.LogLimit != 1_000_000 || changed.Settings != g.Settings {
		t.Fatalf("SetHandling = %+v, %v", changed, err)
	}
	after := rawGateway(t, s, "production")
	if fmt.Sprint(after["guardrails"]) != "map[prompt:map[P1:BLOCK S9:BLOCK] response:map[S10:BLOCK S7:FLAG S9:BLOCK]]" {
		t.Errorf("the guardrails are %v", after["guardrails"])
	}
	for _, name := range []string{"dlp", "spend_limits", "otel", "log_management", "log_management_strategy", "cache_ttl"} {
		if fmt.Sprint(after[name]) != fmt.Sprint(before[name]) || after[name] == nil {
			t.Errorf("%s was %v and is %v", name, before[name], after[name])
		}
	}
	if none, err := c.SetHandling(ctx, "production", aigateway.Handling{}); err != nil || none.Handling != (aigateway.Handling{}) || len(none.DLP) != 1 {
		t.Errorf("SetHandling to nothing = %+v, %v", none, err)
	}
	if _, err := c.SetHandling(ctx, "production", aigateway.Handling{LogLimit: 5}); err == nil {
		t.Error("a limit of five logs is taken")
	}
}

// TestUnknownHandling keeps what it does not know of a gateway while it changes something else, and shows the gateway whatever form that has.
func TestUnknownHandling(t *testing.T) {
	s := cftest.New()
	now := map[string]any{}
	s.Handle("GET "+gateways+"/{id}", func(*cftest.Request) cftest.Response { return cftest.Result(now) })
	s.Handle("PUT "+gateways+"/{id}", func(r *cftest.Request) cftest.Response {
		now = map[string]any{}
		r.Decode(&now)
		return cftest.Result(now)
	})
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	// Turned off, a setting is null rather than left out, which might keep it.
	now = map[string]any{"id": "a", "retry_max_attempts": 3, "retry_delay": 500, "retry_backoff": "linear", "log_management": 20_000, "guardrails": map[string]any{"prompt": map[string]any{"S1": "FLAG"}, "response": map[string]any{}}}
	if _, err := c.SetHandling(t.Context(), "a", aigateway.Handling{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"retry_max_attempts", "retry_delay", "retry_backoff", "log_management"} {
		if v, sent := now[name]; !sent || v != nil {
			t.Errorf("%s went out as %v, %v", name, v, sent)
		}
	}
	if _, sent := now["guardrails"]; sent {
		t.Errorf("the guardrails went out as %v", now["guardrails"])
	}
	now = map[string]any{"id": "a", "collect_logs": true, "guardrails": json.RawMessage(`{"prompt":{"S15":"BLOCK","S1":"REDACT"},"response":{},"strict":true}`), "dlp": map[string]any{"enabled": false, "action": "FLAG", "profiles": []string{"p"}}}
	g, err := c.Gateway(t.Context(), "a")
	if err != nil || g.Guardrails.Prompts[aigateway.ViolentCrimes] != "REDACT" || len(g.DLP) != 1 || g.DLP[0].Enabled || !g.DLP[0].Answers {
		t.Fatalf("Gateway = %+v, %v", g, err)
	}
	h := g.Handling
	h.RetryAttempts, h.RetryDelay = 2, 1500*time.Millisecond
	h.Guardrails.Answers[aigateway.Hate] = aigateway.Flag
	if _, err := c.SetHandling(t.Context(), "a", h); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(now["retry_max_attempts"], " ", now["retry_delay"], " ", now["retry_backoff"]) != "2 1500 constant" {
		t.Errorf("the retries went out as %v", now)
	}
	if got, _ := json.Marshal(now["guardrails"]); !strings.Contains(string(got), `"S15":"BLOCK"`) || !strings.Contains(string(got), `"S1":"REDACT"`) || !strings.Contains(string(got), `"S10":"FLAG"`) || !strings.Contains(string(got), `"strict":true`) {
		t.Errorf("the guardrails went out as %s", got)
	}
	for name, odd := range map[string]map[string]any{
		"null":        {"guardrails": nil, "dlp": nil, "spend_limits": nil, "otel": nil, "retry_max_attempts": nil, "log_management": nil},
		"other types": {"guardrails": "on", "dlp": []any{1}, "spend_limits": 5, "otel": map[string]any{"url": 1}},
		"half":        {"guardrails": map[string]any{"prompt": nil}, "dlp": map[string]any{}, "spend_limits": map[string]any{"rules": []any{nil}}, "otel": []any{nil}},
	} {
		now = odd
		now["id"], now["cache_ttl"] = "a", 60
		if g, err := c.Gateway(t.Context(), "a"); err != nil || g.CacheTTL != 60 {
			t.Errorf("%s: %+v, %v", name, g, err)
		}
	}
}

// openSettings opens the settings of the gateway called id.
func openSettings(t *testing.T, s *cftest.Server, width core.Points, id string) *nsgotest.App {
	t.Helper()
	app := open(t, s, width, id)
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	return app
}

// pick chooses the option called name of the control with that ID.
func pick(app *nsgotest.App, id, name string) {
	app.ScrollIntoView("id:" + id)
	app.Press("id:" + id)
	app.WaitFor("role:option >> text:"+name, wait)
	app.Press("role:option >> text:" + name)
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	app := openSettings(t, s, 900, "support-bot")
	if app.Exists("id:retry-delay") {
		t.Fatal("a gateway without retries has a delay")
	}
	pick(app, "retry-attempts", "2")
	app.WaitFor("id:retry-delay", wait)
	app.Clear("id:retry-delay")
	app.Type("id:retry-delay", "61")
	app.WaitFor("role:alert Enter 0 to 60 seconds.", wait)
	if app.Enabled("id:settings-save") {
		t.Fatal("a delay of 61 seconds can be saved")
	}
	app.Clear("id:retry-delay")
	app.Type("id:retry-delay", "０.25")
	pick(app, "retry-backoff", "Linear")
	app.ScrollIntoView("id:log-limit")
	app.Type("id:log-limit", "500")
	app.WaitFor("role:alert Enter 10,000 to 10,000,000, or nothing for the plan's limit.", wait)
	app.Clear("id:log-limit")
	app.Type("id:log-limit", "20000")
	pick(app, "when-full", "Delete the oldest logs")
	pick(app, "guard-all-answers", "Flag")
	pick(app, "guard-S4-answers", "Block")
	pick(app, "guard-P1-prompts", "Block")
	app.WaitFor("id:guard-all-answers >> text:Mixed", wait)
	if app.Exists("id:guard-P1-answers") {
		t.Error("prompt injection is looked for in answers")
	}
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	g, err := aigateway.NewClient(s.Session(), cftest.AccountID).Gateway(t.Context(), "support-bot")
	want := aigateway.Handling{RetryAttempts: 2, RetryDelay: 250 * time.Millisecond, RetryBackoff: aigateway.Linear, LogLimit: 20_000, DeleteOldest: true}
	want.Guardrails.Prompts[aigateway.PromptInjection] = aigateway.Block
	for h := aigateway.ViolentCrimes; h <= aigateway.CodeInterpreterAbuse; h++ {
		want.Guardrails.Answers[h] = aigateway.Flag
	}
	want.Guardrails.Answers[aigateway.ChildExploitation] = aigateway.Block
	if err != nil || g.Handling != want || g.CacheTTL != 300 || !g.CollectLogs {
		t.Fatalf("saved %+v, %v; want %+v", g, err, want)
	}

	// Turning them off again takes the rest of them with it, and leaving asks first.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:settings")
	app.WaitFor("id:retry-delay", wait)
	pick(app, "retry-attempts", "Off")
	app.WaitForGone("id:retry-delay", wait)
	app.Press("label:Back")
	app.WaitFor("id:confirm-cancel", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-cancel", wait)
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	if raw := rawGateway(t, s, "support-bot"); raw["retry_max_attempts"] != nil || raw["retry_delay"] != nil || fmt.Sprint(raw["log_management"]) != "20000" {
		t.Errorf("saved %v", raw)
	}
}

// TestSettingsFixed shows what only the dashboard changes, without the collector's key, and keeps it.
func TestSettingsFixed(t *testing.T) {
	s := cftest.Demo()
	app := openSettings(t, s, 900, "production")
	app.ScrollIntoView("id:fixed")
	for _, text := range []string{"/card-numbers · Prompts · 1 profile/", "/\\$50.* per day · Anthropic/", "https://otel.example.com/v1/traces", "Protobuf"} {
		app.WaitFor("id:fixed >> text:"+text, wait)
	}
	if strings.Contains(strings.Join(app.Texts(), "\n"), "demo-collector-key") {
		t.Error("the page shows the collector's key")
	}
	before := rawGateway(t, s, "production")
	app.ScrollIntoView("id:gateway-logs")
	app.Press("id:gateway-logs")
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	after := rawGateway(t, s, "production")
	if after["collect_logs"] != false {
		t.Fatal("nothing was saved")
	}
	before["collect_logs"] = false
	for name, was := range before {
		if fmt.Sprint(after[name]) != fmt.Sprint(was) {
			t.Errorf("%s was %v and is %v", name, was, after[name])
		}
	}
	app.WaitFor("id:gateway-page", wait)

	plain := openSettings(t, cftest.Demo(), 900, "support-bot")
	plain.ScrollIntoView("id:fixed")
	if n := len(plain.Query("id:fixed >> text:Off")); n != 3 {
		t.Errorf("%d of the three are off", n)
	}
}

// TestSettingsClash saves beside what someone else changed, and not over it.
func TestSettingsClash(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	app := openSettings(t, s, 900, "support-bot")
	theirs := aigateway.Handling{RetryAttempts: 5, RetryBackoff: aigateway.Constant}
	theirs.Guardrails.Prompts[aigateway.Hate] = aigateway.Flag
	if _, err := c.SetHandling(t.Context(), "support-bot", theirs); err != nil {
		t.Fatal(err)
	}
	pick(app, "guard-S10-prompts", "Block")
	app.Press("id:settings-save")
	app.WaitFor("id:settings-error", wait)
	if got := app.Find("id:settings-error").Text; !strings.Contains(got, "Someone else") {
		t.Errorf("the refusal reads %q", got)
	}
	if g, err := c.Gateway(t.Context(), "support-bot"); err != nil || g.Handling != theirs {
		t.Fatalf("saved %+v, %v", g.Handling, err)
	}
	pick(app, "guard-S10-prompts", "Ignore")
	pick(app, "guard-S9-prompts", "Block")
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	theirs.Guardrails.Prompts[aigateway.IndiscriminateWeapons] = aigateway.Block
	if g, err := c.Gateway(t.Context(), "support-bot"); err != nil || g.Handling != theirs {
		t.Fatalf("saved %+v, %v; want %+v", g.Handling, err, theirs)
	}
}

func TestSettingsRefused(t *testing.T) {
	s := cftest.Demo()
	app := openSettings(t, s, 900, "support-bot")
	s.Handle("PUT "+gateways+"/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:gateway-logs")
	app.Press("id:settings-save")
	app.WaitFor("id:settings-error", wait)
	app.Key("escape")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:settings-page", wait)
	app.WaitFor("id:gateway-page", wait)
}

// TestSettingsElsewhere has no limit for logs that are in Workers Logs, which it would not hold for.
func TestSettingsElsewhere(t *testing.T) {
	app := open(t, inWorkersLogs(), 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:settings")
	app.WaitFor("id:gateway-logs", wait)
	if app.Exists("id:log-limit") || app.Exists("id:when-full") {
		t.Error("the limit is there")
	}
}

func TestSettingsPhone(t *testing.T) {
	app := openSettings(t, cftest.Demo(), 360, "production")
	within(t, app, 360, "gateway-cache", "gateway-limit", "gateway-interval", "gateway-window", "retry-attempts", "retry-delay", "retry-backoff", "gateway-logs", "log-limit", "when-full", "settings-save", "guard-all-prompts", "guard-all-answers", "guard-S9-prompts", "guard-S9-answers", "guard-S14-answers")
	if got := app.Find("id:guard-S9-answers").Props.Label; !strings.Contains(got, "Indiscriminate weapons, Answers") {
		t.Errorf("a choice is called %q", got)
	}
}

// TestLookSettings saves how the settings look; only a run on a platform draws.
func TestLookSettings(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		app := openSettings(t, cftest.Demo(), width, "production")
		app.Advance(time.Second)
		app.Screenshot("settings" + name)
		app.ScrollIntoView("id:guard-S5-prompts")
		app.Advance(time.Second)
		app.Screenshot("settings-guardrails" + name)
		app.ScrollIntoView("id:fixed")
		app.Advance(time.Second)
		app.Screenshot("settings-dashboard" + name)
	}
}
