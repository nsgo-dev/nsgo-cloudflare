package rules_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
)

func errorPage(t *testing.T, s *cftest.Server, zone, id string) rules.ErrorPage {
	t.Helper()
	list, err := rules.NewClient(s.Session()).ErrorPages(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(p rules.ErrorPage) bool { return p.ID == id })
	if i < 0 {
		t.Fatalf("%s is not among %+v", id, list)
	}
	return list[i]
}

func TestErrorPages(t *testing.T) {
	s, ctx := cftest.Demo(), t.Context()
	c := rules.NewClient(s.Session())
	if p := errorPage(t, s, cftest.ZoneID, "500_errors"); !p.Custom || p.URL != "https://example.com/errors/500.html" || !slices.Equal(p.Tokens, []string{"::CLOUDFLARE_ERROR_500S_BOX::"}) || p.Modified.IsZero() {
		t.Errorf("the page is %+v", p)
	}
	if err := c.SetErrorPage(ctx, otherZone, "ip_block", "https://example.com/blocked.html"); err != nil {
		t.Fatal(err)
	}
	if p := errorPage(t, s, otherZone, "ip_block"); !p.Custom || p.URL != "https://example.com/blocked.html" {
		t.Errorf("the page is %+v", p)
	}
	if err := c.SetErrorPage(ctx, otherZone, "ip_block", ""); err != nil {
		t.Fatal(err)
	}
	if p := errorPage(t, s, otherZone, "ip_block"); p.Custom || p.URL != "" {
		t.Errorf("the page is %+v", p)
	}
	if err := rules.NewClient(demoOn("free").Session()).SetErrorPage(ctx, otherZone, "ip_block", "https://example.com/blocked.html"); err == nil {
		t.Error("the Free plan took a page")
	}
	// Cloudflare is asked for its own page with no address at all.
	var body string
	s.Handle("PUT /zones/{zone}/custom_pages/{kind}", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(nil)
	})
	if err := c.SetErrorPage(ctx, otherZone, "ip_block", ""); err != nil || !strings.Contains(body, `"url":null`) || !strings.Contains(body, `"state":"default"`) {
		t.Errorf("sent %s, %v", body, err)
	}
	s.Handle("GET /zones/{zone}/custom_pages", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if list, err := c.ErrorPages(ctx, otherZone); err != nil || len(list) != 0 {
		t.Errorf("an answer of null is %v, %v", list, err)
	}
}

func TestErrorPageForm(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, "errorpages")
	app.WaitFor("id:error-page-500_errors", wait)
	app.Press("id:error-page-ip_block")
	app.WaitFor("id:error-page-form", wait)
	if app.Exists("id:error-page-url") || app.Enabled("id:error-page-form-submit") {
		t.Fatal("Cloudflare's page has an address, or can be saved again")
	}
	choose(app, "error-page-kind", "Custom page")
	app.WaitFor("id:error-page-url", wait)
	app.Type("id:error-page-url", "blocked")
	if app.Enabled("id:error-page-form-submit") {
		t.Fatal("a page without a host can be saved")
	}
	app.Clear("id:error-page-url")
	app.Type("id:error-page-url", "https://example.com/blocked.html")
	app.Press("id:error-page-form-submit")
	app.WaitForGone("id:error-page-form", wait)
	app.WaitFor("id:error-page-ip_block >> text:https://example.com/blocked.html", wait)

	app.Press("id:error-page-500_errors")
	app.WaitFor("text:::CLOUDFLARE_ERROR_500S_BOX::", wait)
	app.Press("id:error-page-open")
	if !slices.Equal(app.OpenedURLs, []string{"https://example.com/errors/500.html"}) {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	before := errorPage(t, s, cftest.ZoneID, "500_errors").Modified
	app.Press("id:error-page-again")
	app.WaitForGone("id:error-page-form", wait)
	if p := errorPage(t, s, cftest.ZoneID, "500_errors"); !p.Custom || !p.Modified.After(before) {
		t.Errorf("fetched again, the page is %+v", p)
	}

	app.Press("id:error-page-500_errors")
	app.WaitFor("id:error-page-url", wait)
	choose(app, "error-page-kind", "Cloudflare's page")
	if app.Exists("id:error-page-open") {
		t.Error("the page that goes can be fetched again")
	}
	// Someone changes it meanwhile.
	if err := rules.NewClient(s.Session()).SetErrorPage(t.Context(), cftest.ZoneID, "500_errors", "https://example.com/new.html"); err != nil {
		t.Fatal(err)
	}
	app.Press("id:error-page-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	app.Press("id:error-page-form-cancel")
	app.WaitForGone("id:error-page-form", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:https://example.com/new.html", wait)
	app.Press("id:error-page-500_errors")
	app.WaitFor("id:error-page-url", wait)
	choose(app, "error-page-kind", "Cloudflare's page")
	app.Press("id:error-page-form-submit")
	app.WaitForGone("id:error-page-form", wait)
	if errorPage(t, s, cftest.ZoneID, "500_errors").Custom {
		t.Error("the page is still a custom one")
	}
}

func TestErrorPagesRefused(t *testing.T) {
	app := open(t, demoOn("free"), otherZone, "errorpages")
	app.WaitFor("id:error-page-waf_block", wait)
	app.Press("id:error-page-waf_block")
	app.WaitFor("id:error-page-kind", wait)
	choose(app, "error-page-kind", "Custom page")
	app.Type("id:error-page-url", "https://example.com/blocked.html")
	app.Press("id:error-page-form-submit")
	app.WaitFor("id:error-page-form >> text:/not available on the Free plan/", wait)

	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/custom_pages", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = open(t, s, cftest.ZoneID, "errorpages")
	app.WaitFor("text:/Authentication error/", wait)
}

func TestErrorPagePhone(t *testing.T) {
	app := show(t, cftest.Demo().Session(), cftest.ZoneID, 360, core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "zh-Hans"})
	app.WaitFor("text:Careers moved", wait)
	choose(app, "kind", "错误页面")
	app.WaitFor("id:error-page-500_errors", wait)
	if !app.Exists("label:500 类错误, https://example.com/errors/500.html, 自定义页面") {
		t.Error("a page is not read out with what it is")
	}
	fits := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if box := app.Find("id:" + id).Bounds(); box.Size.Width <= 0 || box.Origin.X < 0 || box.Origin.X+box.Size.Width > 360 {
				t.Errorf("%s is at %v", id, box)
			}
		}
	}
	fits("error-page-500_errors", "error-page-managed_challenge")
	app.Press("id:error-page-500_errors")
	app.WaitFor("id:error-page-url", wait)
	fits("error-page-kind", "error-page-url", "error-page-tokens", "error-page-open", "error-page-again", "error-page-form-submit")
	if !app.Exists("id:error-page-kind") || !app.Exists("label:URL") {
		t.Error("a field has no name")
	}
}

func TestErrorRule(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.CustomErrors))
	app.WaitFor("text:503 · JSON", wait)
	if !app.Exists("text:Custom error asset: lost_page") {
		t.Error("the list does not say which page the rule serves")
	}
	app.Press("id:add")
	app.WaitFor("id:templates", wait)
	app.Press("id:templates")
	app.WaitFor("id:template-server", wait)
	app.Press("id:template-server")
	app.WaitFor("id:rule-page", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Type("id:form-status", "200")
	if app.Enabled("id:form-save") {
		t.Error("an error can be answered with 200")
	}
	app.Clear("id:form-status")
	app.Type("id:form-status", "503")
	saved(app)
	set := list(t, s, cftest.ZoneID, rules.CustomErrors)
	made := set.Rules[len(set.Rules)-1]
	if made.Answer.Status != 503 || made.Answer.ContentType != "text/html" || !strings.Contains(made.Answer.Content, "::RAY_ID::") || made.Expression != "http.response.code in {500 502 503 504}" {
		t.Errorf("the rule is %+v", made)
	}

	// From a body to a page kept with Cloudflare, with what the form has no field for as it was.
	app.Press("text:API errors")
	app.WaitFor("id:form-content", wait)
	if !app.Exists("text:/X-Error-Source/") {
		t.Error("the headers do not show")
	}
	choose(app, "form-answer", "Custom error asset")
	if app.Enabled("id:form-save") {
		t.Error("an asset without a name can be saved")
	}
	app.Type("id:form-asset", "api_down")
	saved(app)
	raw := stored(t, s, rules.CustomErrors)[0]["action_parameters"].(map[string]any)
	if raw["asset_name"] != "api_down" || raw["content"] != nil || raw["content_type"] != "application/json" || raw["headers"] == nil || raw["status_code"] == nil {
		t.Errorf("the rule is %v", raw)
	}

	app = open(t, demoOn("free"), otherZone, string(rules.CustomErrors))
	app.WaitFor("id:no-rules", wait)
	app.Press("id:add")
	app.WaitFor("id:templates", wait)
	app.Press("id:templates")
	app.WaitFor("id:template-missing", wait)
	app.Press("id:template-missing")
	app.WaitUntil(wait, func() bool { return alone(app, "id:form-save") && app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("text:/maximum number of rules/", wait)
}

// TestFetchAgainStale does not bring back the address of a page that somebody else changed since.
func TestFetchAgainStale(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, "errorpages")
	app.WaitFor("id:error-page-500_errors", wait)
	app.Press("id:error-page-500_errors")
	app.WaitFor("id:error-page-again", wait)
	if err := rules.NewClient(s.Session()).SetErrorPage(t.Context(), cftest.ZoneID, "500_errors", "https://example.com/new.html"); err != nil {
		t.Fatal(err)
	}
	app.Press("id:error-page-again")
	app.WaitFor("text:/changed elsewhere/", wait)
	if p := errorPage(t, s, cftest.ZoneID, "500_errors"); p.URL != "https://example.com/new.html" {
		t.Errorf("the page is %+v", p)
	}
}

// TestUntypedAsset leaves a rule for an asset that names no content type without one, and has nothing to save when nothing changed.
func TestUntypedAsset(t *testing.T) {
	s := cftest.Demo()
	body := map[string]any{"name": "default", "kind": "zone", "phase": rules.CustomErrors, "rules": []any{map[string]any{"description": "First", "expression": "ssl", "action": "serve_error", "action_parameters": map[string]any{"asset_name": "down"}}}}
	if err := s.Session().JSON(t.Context(), http.MethodPost, "zones/"+otherZone+"/rulesets", nil, body, nil); err != nil {
		t.Fatal(err)
	}
	app := open(t, s, otherZone, string(rules.CustomErrors))
	app.WaitFor("text:First", wait)
	app.Press("text:First")
	app.WaitFor("id:form-asset", wait)
	app.Press("label:Back")
	app.WaitForGone("id:rule-page", wait)
	app.Press("text:First")
	app.WaitFor("id:form-asset", wait)
	app.Clear("id:form-asset")
	app.Type("id:form-asset", "away")
	saved(app)
	if got := list(t, s, otherZone, rules.CustomErrors).Rules[0].Answer; got != (rules.Answer{Asset: "away"}) {
		t.Errorf("the answer is %+v", got)
	}
}
