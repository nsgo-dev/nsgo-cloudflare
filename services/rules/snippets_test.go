package rules_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
)

const answers = "export default { async fetch(request) { return fetch(request); } };\n"

// demoOn is the demo with its zones on plan.
func demoOn(plan string) *cftest.Server {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "plan": map[string]any{"legacy_id": plan}})
	})
	return s
}

func snippetNames(t *testing.T, s *cftest.Server) []string {
	t.Helper()
	list, err := rules.NewClient(s.Session()).Snippets(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range list {
		name := s.Name
		if s.Rule == nil {
			name += " unused"
		} else if !s.Rule.Enabled {
			name += " off"
		}
		names = append(names, name)
	}
	return names
}

func TestSnippetsClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := rules.NewClient(s.Session()), t.Context()
	want := func(names ...string) {
		t.Helper()
		if got := snippetNames(t, s); !slices.Equal(got, names) {
			t.Fatalf("the snippets are %v, want %v", got, names)
		}
	}
	want("security_headers", "ab_test off", "maintenance_page unused")
	code, err := c.SnippetCode(ctx, cftest.ZoneID, "ab_test")
	if err != nil || code.Main != "index.js" || len(code.Files) != 2 || code.Files[1].Name != "variants.js" {
		t.Fatalf("SnippetCode = %+v, %v", code, err)
	}
	mine := rules.SnippetCode{Main: "snippet.js", Files: []rules.SnippetFile{{Name: "snippet.js", Code: answers}}}
	if err := c.AddSnippet(ctx, cftest.ZoneID, "ab_test", mine); !errors.Is(err, rules.ErrNameTaken) {
		t.Fatalf("AddSnippet of a name that is taken: %v", err)
	}
	if err := c.AddSnippet(ctx, cftest.ZoneID, "hello", mine); err != nil {
		t.Fatal(err)
	}
	if got, err := c.SnippetCode(ctx, cftest.ZoneID, "hello"); err != nil || got.Main != mine.Main || !slices.Equal(got.Files, mine.Files) {
		t.Fatalf("the code came back as %+v, %v", got, err)
	}
	rule := rules.SnippetRule{Description: "All", Expression: "true", Enabled: true}
	if err := c.EditSnippetRule(ctx, cftest.ZoneID, "hello", func(r *rules.SnippetRule) error { *r = rule; return nil }); err != nil {
		t.Fatal(err)
	}
	want("security_headers", "ab_test off", "hello", "maintenance_page unused")
	if err := c.MoveSnippet(ctx, cftest.ZoneID, "hello", "security_headers"); err != nil {
		t.Fatal(err)
	}
	want("hello", "security_headers", "ab_test off", "maintenance_page unused")
	if err := c.MoveSnippet(ctx, cftest.ZoneID, "hello", ""); err != nil {
		t.Fatal(err)
	}
	want("security_headers", "ab_test off", "hello", "maintenance_page unused")
	if err := c.MoveSnippet(ctx, cftest.ZoneID, "maintenance_page", ""); !errors.Is(err, rules.ErrGone) {
		t.Fatalf("moving a snippet without a rule: %v", err)
	}
	for _, name := range []string{"hello", "hello", "ab_test", "security_headers", "maintenance_page"} {
		if err := c.DeleteSnippet(ctx, cftest.ZoneID, name); err != nil {
			t.Fatalf("deleting %s: %v", name, err)
		}
	}
	want()
	// The Free plan has none.
	c = rules.NewClient(demoOn("free").Session())
	if list, err := c.Snippets(ctx, otherZone); err != nil || len(list) != 0 {
		t.Fatalf("Snippets = %v, %v", list, err)
	}
	if err := c.AddSnippet(ctx, otherZone, "hello", mine); err == nil {
		t.Fatal("the Free plan took a snippet")
	}
}

// TestSnippetRulesKeep writes the parts of the other rules back that the client does not know.
func TestSnippetRulesKeep(t *testing.T) {
	s := cftest.Demo()
	var wrote string
	s.Handle("GET /zones/{zone}/snippets/snippet_rules", func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"id": "a", "last_updated": "2026-01-01T00:00:00Z", "snippet_name": "security_headers", "expression": "ssl", "enabled": true, "rollout": 5}, nil})
	})
	s.Handle("PUT /zones/{zone}/snippets/snippet_rules", func(r *cftest.Request) cftest.Response {
		wrote = string(r.Body)
		return cftest.Result([]any{})
	})
	c := rules.NewClient(s.Session())
	off := func(r *rules.SnippetRule) error { r.Enabled = false; return nil }
	if err := c.EditSnippetRule(t.Context(), cftest.ZoneID, "security_headers", off); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wrote, `"rollout":5`) || strings.Contains(wrote, `"id"`) || !strings.Contains(wrote, `"enabled":false`) {
		t.Fatalf("wrote %s", wrote)
	}
	s.Handle("GET /zones/{zone}/snippets/snippet_rules", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if got := snippetNames(t, s); !slices.Equal(got, []string{"ab_test unused", "maintenance_page unused", "security_headers unused"}) {
		t.Fatalf("without rules the snippets are %v", got)
	}
}

func openSnippets(t *testing.T, s *cftest.Server, zone string) *nsgotest.App {
	t.Helper()
	return open(t, s, zone, "snippets")
}

func TestAddSnippet(t *testing.T) {
	s := cftest.Demo()
	app := openSnippets(t, s, cftest.ZoneID)
	app.WaitFor("text:security_headers", wait)
	app.Press("id:add")
	app.WaitFor("id:snippet-code", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("a snippet without a name can be saved")
	}
	app.Type("id:snippet-name", "Hello")
	app.WaitFor("text:Only a-z, 0-9 and _", wait)
	app.Clear("id:snippet-name")
	app.Type("id:snippet-name", "ab_test")
	if !app.Exists("id:snippet-idle") {
		t.Fatal("nothing says that the snippet does not run")
	}
	app.Press("id:form-save")
	app.WaitFor("text:The website has a snippet of this name.", wait)
	app.Clear("id:snippet-name")
	app.Type("id:snippet-name", "hello")
	// The snippet is made, its rule refused: the next try goes on with the rule.
	app.Type("id:expression", "http.host eq )")
	app.Press("id:form-save")
	app.WaitFor("text:/Filter parsing error/", wait)
	app.Clear("id:expression")
	app.Type("id:expression", "true")
	app.Type("id:snippet-description", "Greets")
	app.Press("id:form-save")
	app.WaitForGone("id:snippet-page", wait)
	app.WaitFor("text:hello", wait)
	if got := snippetNames(t, s); !slices.Equal(got, []string{"security_headers", "ab_test off", "hello", "maintenance_page unused"}) {
		t.Fatalf("the snippets are %v", got)
	}
}

// TestEditSnippet changes one of two files, and refuses when somebody else changed the code meanwhile.
func TestEditSnippet(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	app := openSnippets(t, s, cftest.ZoneID)
	app.WaitFor("text:ab_test", wait)
	app.Press("text:ab_test")
	app.WaitFor("id:snippet-code", wait)
	choose(app, "snippet-file", "variants.js")
	app.WaitFor("label:variants.js", wait)
	app.Type("id:snippet-code", "// tried\n")
	choose(app, "snippet-file", "index.js")
	app.Press("id:form-save")
	app.WaitForGone("id:snippet-page", wait)
	code, err := c.SnippetCode(t.Context(), cftest.ZoneID, "ab_test")
	if err != nil || code.Main != "index.js" || !strings.Contains(code.Files[1].Code, "// tried") || strings.Contains(code.Files[0].Code, "// tried") {
		t.Fatalf("the code is %+v, %v", code, err)
	}
	app.Press("text:ab_test")
	app.WaitFor("id:snippet-code", wait)
	code.Files[0].Code += "// elsewhere\n"
	if err := c.SaveSnippet(t.Context(), cftest.ZoneID, "ab_test", code); err != nil {
		t.Fatal(err)
	}
	app.Type("id:snippet-code", "// here\n")
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:snippet-page", wait)
	// The rule alone.
	app.Press("text:ab_test")
	app.WaitFor("id:snippet-code", wait)
	app.Press("id:form-enabled")
	app.Press("id:form-save")
	app.WaitForGone("id:snippet-page", wait)
	if got := snippetNames(t, s); got[1] != "ab_test" {
		t.Fatalf("the snippets are %v", got)
	}
}

func TestSnippetList(t *testing.T) {
	s := cftest.Demo()
	app := openSnippets(t, s, cftest.ZoneID)
	app.WaitFor("text:Not in use", wait)
	row := func(name string) string { return "id:snippet-" + name }
	if n := len(app.Query("id:snippet-enabled")); n != 2 {
		t.Fatalf("%d of the snippets have a switch", n)
	}
	app.Press(row("ab_test") + " >> id:snippet-enabled")
	app.WaitUntil(wait, func() bool { return snippetNames(t, s)[1] == "ab_test" })
	app.Press(row("ab_test") + " >> id:snippet-menu")
	app.WaitFor("id:snippet-up", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:snippet-up") })
	app.Press("id:snippet-up")
	app.WaitUntil(wait, func() bool { return snippetNames(t, s)[0] == "ab_test" })
	app.Press("text:maintenance_page")
	app.WaitFor("id:form-delete", wait)
	app.Press("id:form-delete")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("code goes without its name typed")
	}
	app.Type("id:confirm-name", "maintenance_page")
	app.Press("id:confirm-action")
	app.WaitForGone("id:snippet-page", wait)
	app.WaitForGone("text:maintenance_page", wait)
	if got := snippetNames(t, s); !slices.Equal(got, []string{"ab_test", "security_headers"}) {
		t.Fatalf("the snippets are %v", got)
	}
}

// TestSnippetPlan shows why a plan has no snippets in Cloudflare's words, in the form that keeps the code.
func TestSnippetPlan(t *testing.T) {
	s := demoOn("free")
	app := openSnippets(t, s, otherZone)
	app.WaitFor("id:no-snippets", wait)
	app.Press("id:add")
	app.WaitFor("id:snippet-code", wait)
	app.Type("id:snippet-name", "hello")
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	if got := app.Find("id:form-error").Text; !strings.Contains(got, "not available on the plan of this zone") {
		t.Fatalf("the form says %q", got)
	}
	s.Handle("GET /zones/{zone}/snippets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = openSnippets(t, s, cftest.ZoneID)
	app.WaitFor("text:/Authentication error/", wait)
}

func TestSnippetPhone(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s.Session(), cftest.ZoneID, 360, core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "zh-Hans"})
	app.WaitFor("text:Careers moved", wait)
	choose(app, "kind", "代码片段")
	app.WaitFor("text:ab_test", wait)
	app.Press("text:ab_test")
	app.WaitFor("id:snippet-code", wait)
	for _, id := range []string{"form-save", "form-delete", "expression", "snippet-description", "snippet-file", "snippet-code"} {
		if box := app.Find("id:" + id).Bounds(); box.Size.Width <= 0 || box.Origin.X < 0 || box.Origin.X+box.Size.Width > 360 {
			t.Errorf("%s is at %v", id, box)
		}
	}
	for _, label := range []string{"文件", "index.js", "描述", "删除", "启用"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
}

// TestTemplates starts a rule of each phase from each template: Cloudflare takes it as it stands, and the form asks before a template replaces what was typed.
func TestTemplates(t *testing.T) {
	s := cftest.Demo()
	for phase, ids := range map[rules.Phase][]string{
		rules.Redirects: {"no-www", "www", "https", "moved"}, rules.Rewrites: {"section", "no-query"}, rules.RequestHeaders: {"country"}, rules.ResponseHeaders: {"cors", "security", "software"},
		rules.CacheRules: {"static", "query", "admin", "signed-in"}, rules.Origins: {"port"}, rules.Configuration: {"attack", "rocket"}, rules.Compression: nil,
	} {
		app := open(t, s, otherZone, string(phase))
		for i, id := range ids {
			app.WaitFor("id:add", wait)
			app.Press("id:add")
			app.WaitFor("id:templates", wait)
			app.Press("id:templates")
			app.WaitFor("id:template-"+id, wait)
			app.Press("id:template-" + id)
			app.WaitUntil(wait, func() bool { return alone(app, "id:form-save") && app.Enabled("id:form-save") })
			saved(app)
			if set := list(t, s, otherZone, phase); len(set.Rules) != i+1 || set.Rules[i].Description == "" || !set.Rules[i].Enabled || len(set.Rules[i].Settings()) > 0 {
				t.Fatalf("%s made %+v", id, set.Rules)
			}
		}
		if len(ids) == 0 {
			app.Press("id:add")
			app.WaitFor("id:rule-page", wait)
			if app.Exists("id:templates") {
				t.Errorf("%s has a menu without templates", phase)
			}
		}
	}
	if r := list(t, s, otherZone, rules.Redirects).Rules[0]; r.Expression != `http.host eq "www.example.com"` || r.Redirect.Target.Text != `concat("https://example.com", http.request.uri.path)` || r.Description != "www.example.com to example.com" {
		t.Errorf("the redirect is %+v", r)
	}
	app := open(t, s, otherZone, string(rules.Redirects))
	app.Press("id:add")
	app.WaitFor("id:templates", wait)
	app.Type("id:form-name", "Mine")
	app.Press("id:templates")
	app.WaitFor("id:template-https", wait)
	app.Press("id:template-https")
	app.WaitFor("id:confirm-cancel", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-cancel", wait)
	if app.Find("id:form-name").Text != "Mine" {
		t.Fatal("the template took the place of what was typed")
	}
	app.Press("id:templates")
	app.WaitFor("id:template-https", wait)
	app.Press("id:template-https")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm-action", wait)
	app.WaitUntil(wait, func() bool { return alone(app, "id:form-name") && app.Find("id:form-name").Text == "HTTP to HTTPS" })
	app.Press("label:Back")
	app.WaitForGone("id:rule-page", wait)
}
