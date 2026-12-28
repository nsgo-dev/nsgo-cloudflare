package rules_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

// otherZone is a zone of the demo with no rules at all.
const otherZone = "9a7806061c88ada191ed06f989cc3dac"

const wait = 5 * time.Second

// desk is a window with tabs instead of the menu.
const desk core.Points = 1100

func list(t *testing.T, s *cftest.Server, zone string, phase rules.Phase) rules.Ruleset {
	t.Helper()
	set, err := rules.NewClient(s.Session()).Rules(t.Context(), zone, phase)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// stored are the rules of a phase as the server keeps them.
func stored(t *testing.T, s *cftest.Server, phase rules.Phase) []map[string]any {
	t.Helper()
	var out struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := s.Session().JSON(t.Context(), http.MethodGet, "zones/"+cftest.ZoneID+"/rulesets/phases/"+string(phase)+"/entrypoint", nil, nil, &out); err != nil {
		t.Fatal(err)
	}
	return out.Rules
}

func names(set rules.Ruleset) []string {
	var list []string
	for _, r := range set.Rules {
		list = append(list, r.Description)
	}
	return list
}

func at(text string) rules.Value { return rules.Value{Text: text} }

func computed(expression string) rules.Value { return rules.Value{Text: expression, Dynamic: true} }

// TestFirstRules makes, in a zone without any, the ruleset of each phase and a second rule in it, and reads back what they say.
func TestFirstRules(t *testing.T) {
	path, query := computed(`concat("/a", http.request.uri.path)`), at("")
	made := map[rules.Phase]rules.Rule{
		rules.Redirects:       {Redirect: rules.Redirect{Target: computed(`concat("https://example.com", http.request.uri.path)`), Status: 308, KeepQuery: true}},
		rules.Rewrites:        {Path: &path, Query: &query},
		rules.RequestHeaders:  {Headers: []rules.Header{{Name: "X-A", Operation: rules.SetHeader, Value: at("1")}, {Name: "X-B", Operation: rules.RemoveHeader}}},
		rules.ResponseHeaders: {Headers: []rules.Header{{Name: "X-A", Operation: rules.AddHeader, Value: computed("cf.ray_id")}}},
		rules.CacheRules: {Cache: rules.Cache{Eligibility: rules.Eligible, Edge: rules.TTL{Mode: rules.OverrideOrigin, Time: time.Hour}, Browser: rules.TTL{Mode: rules.RespectOrigin},
			Codes: []rules.CodeTTL{{From: 404, To: 404, Time: time.Minute}, {From: 500, Time: rules.NoStore}, {To: 199}}, Key: rules.CacheKey{Query: rules.QueryExcept, Params: []string{"utm_source"}, Headers: []string{"X-A"}, HeadersPresent: []string{"X-B"}, Cookies: []string{"c"}, CookiesPresent: []string{"d"}},
			Options: map[string]string{"cache_key.custom_key.user.geo": rules.On, "respect_strong_etags": rules.On, "serve_stale.disable_stale_while_updating": rules.Off}}},
		rules.Origins:       {Origin: rules.Origin{HostHeader: "a.example.com", SNI: "b.example.com", Host: "c.example.com", Port: 8443}},
		rules.Configuration: {Config: map[string]string{"ssl": "strict", "rocket_loader": rules.Off, "disable_zaraz": rules.On}},
		rules.Compression:   {Compression: []string{"brotli", "gzip"}},
		rules.CustomErrors:  {Answer: rules.Answer{ContentType: "text/plain", Content: "Back soon", Status: 503}},
	}
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	for _, phase := range rules.Phases {
		t.Run(string(phase), func(t *testing.T) {
			if set := list(t, s, otherZone, phase); set.ID != "" || len(set.Rules) != 0 {
				t.Fatalf("Rules of a zone without any = %+v", set)
			}
			r := made[phase]
			r.Description, r.Expression, r.Enabled = "one", "ssl", true
			set, err := c.AddRule(t.Context(), otherZone, phase, r)
			if err != nil || set.ID == "" || len(set.Rules) != 1 {
				t.Fatalf("AddRule = %+v, %v", set, err)
			}
			r.Action = phase.Action()
			if !set.Rules[0].Same(r) || len(set.Rules[0].Settings()) != 0 {
				t.Fatalf("the rule came back as %+v with %v, want %+v", set.Rules[0], set.Rules[0].Settings(), r)
			}
			r.Description, r.Enabled = "two", false
			if set, err = c.AddRule(t.Context(), otherZone, phase, r); err != nil || !slices.Equal(names(set), []string{"one", "two"}) || set.Rules[1].Enabled {
				t.Fatalf("AddRule = %v, %v", names(set), err)
			}
		})
	}
}

// TestEditKeeps writes back every part of every rule of the demo that an edit is not about.
func TestEditKeeps(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	kept := 0
	for _, phase := range rules.Phases[:8] {
		for i, before := range stored(t, s, phase) {
			set, err := c.EditRule(t.Context(), cftest.ZoneID, phase, before["id"].(string), func(r *rules.Rule) error {
				r.Description += "!"
				r.Enabled = !r.Enabled
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			kept += len(set.Rules[i].Settings())
			after := stored(t, s, phase)[i]
			if after["description"] != before["description"].(string)+"!" || after["enabled"] == before["enabled"] || !reflect.DeepEqual(after["action_parameters"], before["action_parameters"]) || after["ref"] != before["ref"] {
				t.Errorf("%s: %v became %v", phase, before, after)
			}
		}
	}
	if kept < 2 {
		t.Errorf("the demo has %d settings without a field, too few to show that they stay", kept)
	}
}

// TestEditOne changes one parameter and leaves those beside it, also inside the same object.
func TestEditOne(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	assets := list(t, s, cftest.ZoneID, rules.CacheRules).Rules[0]
	var names []string
	for _, setting := range assets.Settings() {
		names = append(names, setting.Name)
	}
	if !slices.Equal(names, []string{"origin_range_requests"}) {
		t.Fatalf("Settings = %v", names)
	}
	edit := func(phase rules.Phase, i int, change func(r *rules.Rule)) map[string]any {
		t.Helper()
		id := list(t, s, cftest.ZoneID, phase).Rules[i].ID
		if _, err := c.EditRule(t.Context(), cftest.ZoneID, phase, id, func(r *rules.Rule) error { change(r); return nil }); err != nil {
			t.Fatal(err)
		}
		return stored(t, s, phase)[i]["action_parameters"].(map[string]any)
	}
	was := stored(t, s, rules.CacheRules)[0]["action_parameters"].(map[string]any)
	now := edit(rules.CacheRules, 0, func(r *rules.Rule) { r.Cache.Edge.Time = time.Hour })
	want := was["edge_ttl"].(map[string]any)
	want["default"] = float64(3600)
	if !reflect.DeepEqual(now, was) {
		t.Errorf("the cache rule is %v, want %v", now, was)
	}
	now = edit(rules.CacheRules, 0, func(r *rules.Rule) { r.Cache.Edge = rules.TTL{Mode: rules.RespectOrigin} })
	delete(want, "default")
	want["mode"] = "respect_origin"
	if !reflect.DeepEqual(now, was) {
		t.Errorf("the cache rule is %v, want %v", now, was)
	}
	now = edit(rules.CacheRules, 0, func(r *rules.Rule) {
		r.Cache.Edge = rules.TTL{}
		r.Cache.Key = rules.CacheKey{Query: rules.QueryNone, Cookies: []string{"theme"}}
		delete(r.Cache.Options, "cache_key.ignore_query_strings_order")
		delete(r.Cache.Options, "serve_stale.disable_stale_while_updating")
	})
	if want := map[string]any{"cache": true, "browser_ttl": was["browser_ttl"], "origin_range_requests": was["origin_range_requests"],
		"edge_ttl":  map[string]any{"mode": "respect_origin", "status_code_ttl": want["status_code_ttl"]},
		"cache_key": map[string]any{"custom_key": map[string]any{"query_string": map[string]any{"exclude": map[string]any{"all": true}}, "cookie": map[string]any{"include": []any{"theme"}}}}}; !reflect.DeepEqual(now, want) {
		t.Errorf("the cache rule is %v, want %v", now, want)
	}
	now = edit(rules.CacheRules, 0, func(r *rules.Rule) { r.Cache.Codes, r.Cache.Key = nil, rules.CacheKey{} })
	if want := map[string]any{"cache": true, "browser_ttl": was["browser_ttl"], "origin_range_requests": was["origin_range_requests"], "edge_ttl": map[string]any{"mode": "respect_origin"}}; !reflect.DeepEqual(now, want) {
		t.Errorf("the cache rule is %v, want %v", now, want)
	}
	now = edit(rules.Configuration, 0, func(r *rules.Rule) { delete(r.Config, "ssl"); r.Config["polish"] = "lossy" })
	if want := map[string]any{"rocket_loader": false, "disable_rum": true, "mirage": false, "polish": "lossy"}; !reflect.DeepEqual(now, want) {
		t.Errorf("the configuration rule is %v, want %v", now, want)
	}
	now = edit(rules.Rewrites, 1, func(r *rules.Rule) { r.Query = nil })
	if want := map[string]any{"uri": map[string]any{"path": map[string]any{"value": "/landing"}}}; !reflect.DeepEqual(now, want) {
		t.Errorf("the rewrite is %v, want %v", now, want)
	}
	now = edit(rules.Origins, 0, func(r *rules.Rule) { r.Origin.Host = ""; r.Origin.SNI = "docs.example.net" })
	if want := map[string]any{"host_header": "docs.example.net", "sni": map[string]any{"value": "docs.example.net"}}; !reflect.DeepEqual(now, want) {
		t.Errorf("the origin rule is %v, want %v", now, want)
	}
	now = edit(rules.RequestHeaders, 0, func(r *rules.Rule) {
		r.Headers = slices.DeleteFunc(r.Headers, func(h rules.Header) bool { return h.Name == "X-Debug" })
	})
	if want := map[string]any{"headers": map[string]any{"X-Edge": map[string]any{"operation": "set", "value": "acme"}, "X-Visitor-Country": map[string]any{"operation": "set", "expression": "ip.src.country"}}}; !reflect.DeepEqual(now, want) {
		t.Errorf("the header rule is %v, want %v", now, want)
	}
}

func TestMoveAndDelete(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	set := list(t, s, cftest.ZoneID, rules.Redirects)
	last := set.Rules[2].ID
	if moved, err := c.MoveRule(t.Context(), cftest.ZoneID, set.ID, last, set.Rules[0].ID); err != nil || moved.Rules[0].ID != last || moved.Rules[0].Redirect != set.Rules[2].Redirect {
		t.Fatalf("MoveRule = %+v, %v", moved, err)
	}
	if moved, err := c.MoveRule(t.Context(), cftest.ZoneID, set.ID, last, ""); err != nil || moved.Rules[2].ID != last {
		t.Fatalf("MoveRule = %+v, %v", moved, err)
	}
	// Deleting what is gone is no failure, and shows what is left.
	for range 2 {
		if left, err := c.DeleteRule(t.Context(), cftest.ZoneID, rules.Redirects, set.ID, last); err != nil || len(left.Rules) != 2 {
			t.Fatalf("DeleteRule = %v, %v", names(left), err)
		}
	}
	if _, err := c.EditRule(t.Context(), cftest.ZoneID, rules.Redirects, last, func(*rules.Rule) error { return nil }); err != rules.ErrGone {
		t.Fatalf("EditRule of a deleted rule = %v", err)
	}
}

func TestRefusals(t *testing.T) {
	c := rules.NewClient(cftest.Demo().Session())
	for name, r := range map[string]rules.Rule{
		"parsing": {Expression: `http.host eq "`, Headers: []rules.Header{{Name: "X-A", Operation: rules.RemoveHeader}}},
		"header":  {Expression: "ssl", Headers: []rules.Header{{Name: "CF-Ray", Operation: rules.SetHeader, Value: at("1")}}},
	} {
		if _, err := c.AddRule(t.Context(), cftest.ZoneID, rules.RequestHeaders, r); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: AddRule = %v", name, err)
		}
	}
}

func TestManagedClient(t *testing.T) {
	c := rules.NewClient(cftest.Demo().Session())
	find := func(list []rules.ManagedTransform, id string) rules.ManagedTransform {
		return list[slices.IndexFunc(list, func(m rules.ManagedTransform) bool { return m.ID == id })]
	}
	all, err := c.ManagedTransforms(t.Context(), cftest.ZoneID)
	if err != nil || len(all) != 7 {
		t.Fatalf("ManagedTransforms = %+v, %v", all, err)
	}
	security, hidden := find(all, "add_security_headers"), find(all, "remove_visitor_ip_headers")
	if !security.Response || security.Enabled || hidden.Response || !hidden.Blocked {
		t.Fatalf("ManagedTransforms = %+v", all)
	}
	if all, err = c.SetManagedTransform(t.Context(), cftest.ZoneID, security, true); err != nil || !find(all, security.ID).Enabled || !find(all, "add_visitor_location_headers").Enabled {
		t.Fatalf("SetManagedTransform = %+v, %v", all, err)
	}
	if _, err = c.SetManagedTransform(t.Context(), cftest.ZoneID, hidden, true); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("SetManagedTransform of a blocked one = %v", err)
	}
	if n, err := c.SetNormalization(t.Context(), cftest.ZoneID, rules.Normalization{Type: "rfc3986", Scope: "both"}); err != nil || n != (rules.Normalization{Type: "rfc3986", Scope: "both"}) {
		t.Fatalf("SetNormalization = %+v, %v", n, err)
	}
	if n, err := c.Normalization(t.Context(), cftest.ZoneID); err != nil || n.Scope != "both" {
		t.Fatalf("Normalization = %+v, %v", n, err)
	}
}

func TestPageRulesClient(t *testing.T) {
	c := rules.NewClient(cftest.Demo().Session())
	all, err := c.PageRules(t.Context(), cftest.ZoneID)
	if err != nil || len(all) != 3 || all[0].Target != "*example.com/images/*" || all[2].Enabled {
		t.Fatalf("PageRules = %+v, %v", all, err)
	}
	if got, want := all[1].Actions, []rules.Setting{{Name: "forwarding_url", Value: "301 https://blog.example.com/$1"}}; !slices.Equal(got, want) {
		t.Errorf("the forwarding is %+v", got)
	}
	if got, want := all[0].Actions, []rules.Setting{{Name: "cache_level", Value: "cache_everything"}, {Name: "edge_cache_ttl", Value: "7200"}}; !slices.Equal(got, want) {
		t.Errorf("the caching is %+v", got)
	}
	for range 2 {
		if err := c.DeletePageRule(t.Context(), cftest.ZoneID, all[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	if all, err = c.PageRules(t.Context(), cftest.ZoneID); err != nil || len(all) != 2 {
		t.Fatalf("PageRules = %+v, %v", all, err)
	}
}

// TestMovePageRule changes the priority of as few rules as it can, and turns one off without another change.
func TestMovePageRule(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	read := func() []rules.PageRule {
		t.Helper()
		all, err := c.PageRules(t.Context(), cftest.ZoneID)
		if err != nil || len(all) != 3 {
			t.Fatalf("PageRules = %+v, %v", all, err)
		}
		return all
	}
	was := read()
	patches := func() (n int) {
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "PATCH ") {
				n++
			}
		}
		return n
	}
	for _, move := range []struct {
		id, before string
		want       [3]int
		patches    int
	}{
		{was[1].ID, was[0].ID, [3]int{1, 0, 2}, 1},
		{was[1].ID, was[2].ID, [3]int{0, 1, 2}, 1},
		{was[2].ID, was[0].ID, [3]int{2, 0, 1}, 1},
		{was[2].ID, "", [3]int{0, 1, 2}, 2},
		{was[2].ID, "", [3]int{0, 1, 2}, 0},
	} {
		before := patches()
		if err := c.MovePageRule(t.Context(), cftest.ZoneID, move.id, move.before); err != nil {
			t.Fatal(err)
		}
		for i, r := range read() {
			if r.ID != was[move.want[i]].ID {
				t.Errorf("moving %s before %q put %s at %d", move.id, move.before, r.ID, i)
			}
		}
		if n := patches() - before; n > move.patches {
			t.Errorf("moving %s before %q took %d changes, want %d at most", move.id, move.before, n, move.patches)
		}
	}
	if err := c.EnablePageRule(t.Context(), cftest.ZoneID, was[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if now := read()[0]; now.Enabled || now.ID != was[0].ID || len(now.Actions) != len(was[0].Actions) {
		t.Errorf("turned off, the rule is %+v", now)
	}
	for _, err := range []error{c.EnablePageRule(t.Context(), cftest.ZoneID, "none", true), c.MovePageRule(t.Context(), cftest.ZoneID, "none", "")} {
		if !errors.Is(err, rules.ErrGone) {
			t.Errorf("a rule that is gone: %v", err)
		}
	}
}

func mac(locale string, dark bool) core.Environment {
	return core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}
}

func show(t *testing.T, s *session.Session, zone string, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return rules.View{Session: s, ZoneID: zone, ZoneName: "example.com"} }, nsgotest.Size(width, 760), nsgotest.Environment(env))
}

// open starts the view of a zone at the tab of a phase.
func open(t *testing.T, s *cftest.Server, zone string, tab string) *nsgotest.App {
	t.Helper()
	app := show(t, s.Session(), zone, desk, mac("en-US", false))
	app.WaitFor("id:tab-"+tab, wait)
	app.Press("id:tab-" + tab)
	app.Settle()
	return app
}

// choose picks an option of the select field.
func choose(app *nsgotest.App, field, option string) {
	app.Press("id:" + field)
	app.WaitFor("role:option >> text:"+option, wait)
	app.Press("role:option >> text:" + option)
	app.Settle()
}

// alone reports whether one view matches selector: the form that a template begins takes the place of the one before it, which is there for a moment longer.
func alone(app *nsgotest.App, selector string) bool { return len(app.Query(selector)) == 1 }

func saved(app *nsgotest.App) {
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
}

// add opens the form of a new rule in a zone that has none, and names it.
func add(t *testing.T, s *cftest.Server, phase rules.Phase) *nsgotest.App {
	t.Helper()
	app := open(t, s, otherZone, string(phase))
	app.WaitFor("id:no-rules", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-page", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("an empty rule can be saved")
	}
	app.Type("id:form-name", "First")
	app.Type("id:expression", "ssl")
	return app
}

func first(t *testing.T, s *cftest.Server, phase rules.Phase) rules.Rule {
	t.Helper()
	set := list(t, s, otherZone, phase)
	if len(set.Rules) != 1 || set.Rules[0].Description != "First" || set.Rules[0].Expression != "ssl" || !set.Rules[0].Enabled {
		t.Fatalf("the rules are %+v", set.Rules)
	}
	return set.Rules[0]
}

// TestCompletionLanguage says in the user's language what the names in the list are.
func TestCompletionLanguage(t *testing.T) {
	app := show(t, cftest.Demo().Session(), otherZone, desk, mac("zh-Hans", false))
	app.WaitFor("id:no-rules", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-page", wait)
	app.Type("id:expression", "http.")
	app.WaitFor("text:字段 >> nth=0", wait)
}

func TestAddRedirect(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.Redirects)
	if app.Enabled("id:form-save") {
		t.Fatal("a redirect to nowhere can be saved")
	}
	app.Type("id:form-target", "https://example.com/new")
	choose(app, "form-status", "302 Temporary")
	app.Press("id:form-query")
	saved(app)
	app.WaitFor("text:302 https://example.com/new", wait)
	if got, want := first(t, s, rules.Redirects).Redirect, (rules.Redirect{Target: at("https://example.com/new"), Status: 302, KeepQuery: true}); got != want {
		t.Fatalf("the redirect is %+v", got)
	}
}

func TestAddRewrite(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.Rewrites)
	app.Press("id:form-path-dynamic")
	app.WaitFor("id:form-path", wait)
	app.Type("id:form-path", `lower(http.request.uri.path)`)
	app.Press("id:form-query-static")
	saved(app)
	app.WaitFor("text:Path → lower(http.request.uri.path) · No query", wait)
	if r := first(t, s, rules.Rewrites); r.Path == nil || *r.Path != computed("lower(http.request.uri.path)") || r.Query == nil || *r.Query != at("") {
		t.Fatalf("the rewrite is %+v, %+v", r.Path, r.Query)
	}
}

func TestAddHeaders(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.ResponseHeaders)
	app.Type("id:header-1 >> id:header-name", "X-Frame-Options")
	app.Type("id:header-1 >> id:header-value", "DENY")
	app.Press("id:header-add")
	app.WaitFor("id:header-2", wait)
	choose(app, "header-2 >> id:header-op", "Remove")
	if app.Exists("id:header-2 >> id:header-value") {
		t.Fatal("a header to remove asks for a value")
	}
	app.Type("id:header-2 >> id:header-name", "x-frame-options")
	app.WaitFor("id:header-twice", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("a header that is there twice can be saved")
	}
	app.Clear("id:header-2 >> id:header-name")
	app.Type("id:header-2 >> id:header-name", "Server")
	app.Press("id:header-add")
	app.WaitFor("id:header-3", wait)
	app.Press("id:header-3 >> id:header-remove")
	app.WaitForGone("id:header-3", wait)
	saved(app)
	app.WaitFor("text:Remove Server · Set X-Frame-Options", wait)
	if got, want := first(t, s, rules.ResponseHeaders).Headers, []rules.Header{{Name: "Server", Operation: rules.RemoveHeader}, {Name: "X-Frame-Options", Operation: rules.SetHeader, Value: at("DENY")}}; !slices.Equal(got, want) {
		t.Fatalf("the headers are %+v", got)
	}
}

func TestAddCache(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.CacheRules)
	choose(app, "form-edge", "Ignore Cache-Control")
	app.WaitFor("id:form-edge-time", wait)
	choose(app, "form-edge-time", "1 day")
	choose(app, "form-browser", "Respect origin")
	saved(app)
	app.WaitFor("text:Cached · Edge 1 day · Browser as the origin says", wait)
	want := rules.Cache{Eligibility: rules.Eligible, Edge: rules.TTL{Mode: rules.OverrideOrigin, Time: 24 * time.Hour}, Browser: rules.TTL{Mode: rules.RespectOrigin}, Options: map[string]string{}}
	if got := first(t, s, rules.CacheRules).Cache; !reflect.DeepEqual(got, want) {
		t.Fatalf("the cache is %+v", got)
	}
	app.Press("text:First")
	app.WaitFor("id:rule-page", wait)
	choose(app, "form-eligible", "Bypass cache")
	app.WaitForGone("id:form-edge", wait)
	saved(app)
	if got := first(t, s, rules.CacheRules).Cache; got.Eligibility != rules.Bypass || got.Edge != (rules.TTL{}) {
		t.Fatalf("the bypass is %+v", got)
	}
}

// raw makes a cache rule of the other zone with parameters as another tool may write them, and returns its ID.
func raw(t *testing.T, s *cftest.Server, params string) string {
	t.Helper()
	var set struct {
		Rules []struct{ ID string }
	}
	body := map[string]any{"name": "default", "kind": "zone", "phase": rules.CacheRules, "rules": []any{map[string]any{"description": "First", "expression": "ssl", "action": "set_cache_settings", "action_parameters": json.RawMessage(params)}}}
	if err := s.Session().JSON(t.Context(), http.MethodPost, "zones/"+otherZone+"/rulesets", nil, body, &set); err != nil {
		t.Fatal(err)
	}
	return set.Rules[0].ID
}

// TestCacheShapes reads a cache key's query string however it is written, and keeps what it does not know, which shows without a field that would replace it.
func TestCacheShapes(t *testing.T) {
	for params, want := range map[string]struct {
		query rules.QueryKey
		names []string
		kept  []string
	}{
		`{"cache_key":{"custom_key":{"query_string":{"exclude":"*"}}}}`:                                       {query: rules.QueryNone},
		`{"cache_key":{"custom_key":{"query_string":{"exclude":["*"]}}}}`:                                     {query: rules.QueryNone},
		`{"cache_key":{"custom_key":{"query_string":{"include":{"all":true}}}}}`:                              {query: rules.QueryAll},
		`{"cache_key":{"custom_key":{"query_string":{"exclude":{"list":["a","b"]}}}}}`:                        {query: rules.QueryExcept, names: []string{"a", "b"}},
		`{"cache_key":{"custom_key":{"query_string":{"include":["a"]}}}}`:                                     {query: rules.QueryOnly, names: []string{"a"}},
		`{"cache_key":{"custom_key":{"query_string":{"include":{"pattern":"a*"}}}}}`:                          {kept: []string{"cache_key"}},
		`{"cache_key":{"custom_key":{"query_string":null,"header":{"contains":{"accept":["image/webp"]}}}}}`:  {kept: []string{"cache_key"}},
		`{"edge_ttl":{"mode":"respect_origin","status_code_ttl":[{"status_code":404,"value":1,"jitter":2}]}}`: {kept: []string{"edge_ttl.status_code_ttl"}},
		`{"edge_ttl":null,"cache_key":null,"respect_strong_etags":null}`:                                      {kept: []string{"cache_key", "respect_strong_etags"}},
	} {
		s := cftest.Demo()
		raw(t, s, params)
		r := list(t, s, otherZone, rules.CacheRules).Rules[0]
		var kept []string
		for _, setting := range r.Settings() {
			kept = append(kept, setting.Name)
		}
		if r.Cache.Key.Query != want.query || !slices.Equal(r.Cache.Key.Params, want.names) || !slices.Equal(kept, want.kept) {
			t.Errorf("%s reads as %+v with %v", params, r.Cache.Key, kept)
		}
	}
	s := cftest.Demo()
	raw(t, s, `{"edge_ttl":{"mode":"override_origin","default":60,"status_code_ttl":[{"status_code":404,"value":1,"jitter":2}]},"cache_key":{"custom_key":{"query_string":{"include":{"pattern":"a*"}}}}}`)
	app := open(t, s, otherZone, string(rules.CacheRules))
	app.WaitFor("text:First", wait)
	app.Press("text:First")
	app.WaitFor("id:form-kept", wait)
	if app.Exists("id:code-add") || app.Exists("id:form-key-query") {
		t.Fatal("a setting nobody can read has a field")
	}
	// The mode goes, and the times beside it stay with the one Cloudflare wants for them.
	choose(app, "form-edge", "No change")
	saved(app)
	r := list(t, s, otherZone, rules.CacheRules).Rules[0]
	if kept := r.Settings(); r.Cache.Edge != (rules.TTL{Mode: rules.RespectOrigin}) || !slices.ContainsFunc(kept, func(o rules.Setting) bool {
		return o.Name == "edge_ttl.status_code_ttl" && strings.Contains(o.Value, "jitter")
	}) {
		t.Fatalf("the cache is %+v with %v", r.Cache, kept)
	}
}

// TestCacheOptions sets a time by status code, the cache key and the options, and changes each again.
func TestCacheOptions(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.CacheRules)
	app.Press("id:code-add")
	app.WaitFor("id:code-1", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("a time for no status code can be saved")
	}
	app.Type("id:code-codes", "599-500")
	app.WaitFor("id:code-wrong", wait)
	app.Clear("id:code-codes")
	app.Type("id:code-codes", "500 – 599")
	app.WaitForGone("id:code-wrong", wait)
	app.Press("id:code-add")
	app.WaitFor("id:code-2", wait)
	app.Type("id:code-2 >> id:code-codes", "404")
	app.Press("id:code-2 >> id:code-time")
	app.WaitFor("role:option >> text:1 minute", wait)
	app.Press("role:option >> text:1 minute")
	app.Settle()
	choose(app, "form-key-query", "All parameters except")
	if app.Enabled("id:form-save") {
		t.Fatal("no parameters can be saved")
	}
	// Typed and not entered.
	app.Type("id:form-key-params", "utm_source, utm_medium")
	app.Press("id:form-key-more >> role:button")
	app.WaitFor("id:form-key-headers", wait)
	app.Type("id:form-key-headers", "X-Language")
	app.Type("id:form-key-cookies-present", "session")
	for _, name := range []string{"respect_strong_etags", "serve_stale.disable_stale_while_updating"} {
		app.Press("id:config-add")
		app.WaitFor("id:add-"+name, wait)
		app.Press("id:add-" + name)
		app.WaitFor("id:config-"+name, wait)
	}
	saved(app)
	app.WaitFor("text:Cached · Edge as the origin says · TTL by status code · Custom cache key · Serve stale while revalidating: Off · Strong ETags: On", wait)
	want := rules.Cache{Eligibility: rules.Eligible, Edge: rules.TTL{Mode: rules.RespectOrigin}, Codes: []rules.CodeTTL{{From: 500, To: 599, Time: rules.NoStore}, {From: 404, To: 404, Time: time.Minute}},
		Key:     rules.CacheKey{Query: rules.QueryExcept, Params: []string{"utm_source", "utm_medium"}, Headers: []string{"X-Language"}, CookiesPresent: []string{"session"}},
		Options: map[string]string{"respect_strong_etags": rules.On, "serve_stale.disable_stale_while_updating": rules.On}}
	if got := first(t, s, rules.CacheRules).Cache; !reflect.DeepEqual(got, want) {
		t.Fatalf("the cache is %+v", got)
	}
	app.Press("text:First")
	app.WaitFor("id:rule-page", wait)
	app.WaitFor("id:form-key-headers", wait)
	app.Press("id:code-1 >> id:code-remove")
	app.WaitForGone("id:code-2", wait)
	choose(app, "form-key-query", "Ignore query string")
	app.Press("id:remove-respect_strong_etags")
	app.WaitForGone("id:config-respect_strong_etags", wait)
	saved(app)
	want.Codes, want.Key.Query, want.Key.Params = want.Codes[1:], rules.QueryNone, nil
	delete(want.Options, "respect_strong_etags")
	if got := first(t, s, rules.CacheRules).Cache; !reflect.DeepEqual(got, want) {
		t.Fatalf("the cache is %+v", got)
	}
	// Back from bypassing, nothing typed is lost; bypassing drops it all.
	app.Press("text:First")
	app.WaitFor("id:form-key-query", wait)
	choose(app, "form-eligible", "Bypass cache")
	app.WaitForGone("id:form-key-query", wait)
	saved(app)
	if got := first(t, s, rules.CacheRules).Cache; !reflect.DeepEqual(got, rules.Cache{Eligibility: rules.Bypass, Options: map[string]string{}}) {
		t.Fatalf("the bypass is %+v", got)
	}
}

// TestCacheMerge saves a change of the cache key beside one made elsewhere, and refuses one of the same part.
func TestCacheMerge(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	elsewhere := func(change func(k *rules.Cache)) {
		t.Helper()
		set := list(t, s, cftest.ZoneID, rules.CacheRules)
		if _, err := c.EditRule(t.Context(), cftest.ZoneID, rules.CacheRules, set.Rules[0].ID, func(r *rules.Rule) error { change(&r.Cache); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app := open(t, s, cftest.ZoneID, string(rules.CacheRules))
	app.WaitFor("text:Assets for a month", wait)
	app.Press("text:Assets for a month")
	app.WaitFor("id:form-key-query", wait)
	choose(app, "form-key-query", "/^All parameters$/")
	elsewhere(func(k *rules.Cache) { k.Key.Headers, k.Codes = []string{"X-A"}, nil })
	saved(app)
	if got := list(t, s, cftest.ZoneID, rules.CacheRules).Rules[0].Cache; got.Key.Query != rules.QueryAll || !slices.Equal(got.Key.Headers, []string{"X-A"}) || len(got.Codes) != 0 {
		t.Fatalf("the cache is %+v", got)
	}
	app.Press("text:Assets for a month")
	app.WaitFor("id:form-key-query", wait)
	choose(app, "form-key-query", "Ignore query string")
	elsewhere(func(k *rules.Cache) { k.Key.Query, k.Key.Params = rules.QueryOnly, []string{"v"} })
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
}

// TestCachePhone has every field of the cache key and its options within a phone's width, each with a name.
func TestCachePhone(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s.Session(), cftest.ZoneID, 360, core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "zh-Hans"})
	app.WaitFor("text:Careers moved", wait)
	choose(app, "kind", "缓存")
	app.WaitFor("text:Assets for a month", wait)
	app.Press("text:Assets for a month")
	app.WaitFor("id:form-key-more", wait)
	app.Press("id:form-key-more >> role:button")
	app.WaitFor("id:form-key-cookies", wait)
	for _, id := range []string{"code-codes", "code-time", "code-remove", "form-key-query", "form-key-params", "form-key-headers", "form-key-cookies-present", "config-serve_stale.disable_stale_while_updating", "config-add"} {
		if box := app.Find("id:" + id).Bounds(); box.Size.Width <= 0 || box.Origin.X < 0 || box.Origin.X+box.Size.Width > 360 {
			t.Errorf("%s is at %v", id, box)
		}
	}
	for _, label := range []string{"去掉 500-", "缓存密钥中的查询字符串", "查询参数", "标头是否存在"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
}

// TestBypass turns a rule with settings of every kind into one that bypasses the cache, which Cloudflare takes with the browser's time alone.
func TestBypass(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.CacheRules))
	app.WaitFor("text:Assets for a month", wait)
	app.Press("text:Assets for a month")
	app.WaitFor("id:form-kept", wait)
	choose(app, "form-eligible", "Bypass cache")
	app.WaitForGone("id:form-kept", wait)
	choose(app, "form-eligible", "Eligible for cache")
	app.WaitFor("id:form-kept", wait)
	choose(app, "form-eligible", "Bypass cache")
	saved(app)
	got := list(t, s, cftest.ZoneID, rules.CacheRules).Rules[0]
	if want := (rules.Cache{Eligibility: rules.Bypass, Browser: rules.TTL{Mode: rules.OverrideOrigin, Time: 24 * time.Hour}, Options: map[string]string{}}); !reflect.DeepEqual(got.Cache, want) || len(got.Settings()) > 0 {
		t.Fatalf("the rule is %+v with %v", got.Cache, got.Settings())
	}
}

func TestAddOrigin(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.Origins)
	app.Type("id:form-host", "app.example.net")
	app.Type("id:form-port", "80800")
	if app.Enabled("id:form-save") {
		t.Fatal("a port out of range can be saved")
	}
	app.Clear("id:form-port")
	app.Type("id:form-port", "8080")
	saved(app)
	app.WaitFor("text:Host header: app.example.net · Port: 8080", wait)
	if got := first(t, s, rules.Origins).Origin; got != (rules.Origin{HostHeader: "app.example.net", Port: 8080}) {
		t.Fatalf("the origin is %+v", got)
	}
}

func TestAddConfiguration(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.Configuration)
	for _, name := range []string{"ssl", "disable_zaraz", "bic"} {
		app.Press("id:config-add")
		app.WaitFor("id:add-"+name, wait)
		app.Press("id:add-" + name)
		app.WaitFor("id:config-"+name, wait)
	}
	choose(app, "value-ssl", "Full (strict)")
	app.Press("id:remove-bic")
	app.WaitForGone("id:config-bic", wait)
	saved(app)
	app.WaitFor("text:SSL/TLS: Full (strict) · Zaraz: Off", wait)
	if got := first(t, s, rules.Configuration).Config; !reflect.DeepEqual(got, map[string]string{"ssl": "strict", "disable_zaraz": rules.On}) {
		t.Fatalf("the settings are %v", got)
	}
}

func TestAddCompression(t *testing.T) {
	s := cftest.Demo()
	app := add(t, s, rules.Compression)
	choose(app, "form-compression", "/^Brotli, Gzip$/")
	saved(app)
	app.WaitFor("text:Brotli, Gzip", wait)
	if got := first(t, s, rules.Compression).Compression; !slices.Equal(got, []string{"brotli", "gzip"}) {
		t.Fatalf("the algorithms are %v", got)
	}
}

// TestEditForm saves one change of a rule with settings the form does not have, and shows those.
func TestEditForm(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.CacheRules))
	app.WaitFor("text:Assets for a month", wait)
	before := stored(t, s, rules.CacheRules)[0]
	app.Press("text:Assets for a month")
	app.WaitFor("id:form-kept", wait)
	if got := app.Find("id:form-kept").Text; got != `origin_range_requests: {"mode":"on"}` {
		t.Fatalf("the other settings are %q", got)
	}
	app.Type("id:form-name", "s")
	saved(app)
	after := stored(t, s, rules.CacheRules)[0]
	if after["description"] != "Assets for a months" || !reflect.DeepEqual(after["action_parameters"], before["action_parameters"]) {
		t.Fatalf("%v became %v", before, after)
	}
}

// TestEveryForm opens each rule of the demo: a form nobody touched has nothing to save or lose, and its rule stays what it was when saved.
func TestEveryForm(t *testing.T) {
	s := cftest.Demo()
	for _, phase := range rules.Phases[:8] {
		t.Run(string(phase), func(t *testing.T) {
			app := open(t, s, cftest.ZoneID, string(phase))
			for i, before := range stored(t, s, phase) {
				row := "id:rule-" + before["id"].(string)
				app.WaitFor(row, wait)
				app.Press(row)
				app.WaitFor("id:rule-page", wait)
				app.Press("label:Back")
				app.WaitForGone("id:rule-page", wait)
				app.Press(row)
				app.WaitFor("id:rule-page", wait)
				saved(app)
				if after := stored(t, s, phase)[i]; !reflect.DeepEqual(after["action_parameters"], before["action_parameters"]) || after["expression"] != before["expression"] || after["description"] != before["description"] || after["enabled"] != before["enabled"] {
					t.Errorf("%v became %v", before, after)
				}
			}
		})
	}
}

// TestRefusedRule keeps the page and what it holds, with Cloudflare's reason, and asks before that is lost.
func TestRefusedRule(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.Redirects))
	app.WaitFor("text:Careers moved", wait)
	app.Press("text:Careers moved")
	app.WaitFor("id:rule-page", wait)
	app.Type("id:expression", " (")
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	if got := app.Find("id:form-error").Text; !strings.Contains(got, "parsing error") {
		t.Fatalf("the reason is %q", got)
	}
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Find("id:rule-page")
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule-page", wait)
}

// TestEditStale saves from rules read before a change made elsewhere: what the user left alone keeps that change, and what both changed is not overwritten.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	app := open(t, s, cftest.ZoneID, string(rules.Redirects))
	app.WaitFor("text:Careers moved", wait)
	id := list(t, s, cftest.ZoneID, rules.Redirects).Rules[1].ID
	elsewhere := func(change func(r *rules.Rule)) {
		t.Helper()
		if _, err := c.EditRule(t.Context(), cftest.ZoneID, rules.Redirects, id, func(r *rules.Rule) error { change(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("text:Careers moved")
	app.WaitFor("id:rule-page", wait)
	elsewhere(func(r *rules.Rule) { r.Redirect.Status = 308; r.Expression = "ssl" })
	app.Clear("id:form-target")
	app.Type("id:form-target", "https://example.com/work")
	saved(app)
	if r := list(t, s, cftest.ZoneID, rules.Redirects).Rules[1]; r.Redirect != (rules.Redirect{Target: at("https://example.com/work"), Status: 308}) || r.Expression != "ssl" {
		t.Fatalf("the rule is now %+v", r)
	}
	app.Press("text:Careers moved")
	app.WaitFor("id:rule-page", wait)
	elsewhere(func(r *rules.Rule) { r.Redirect.Target = at("https://example.com/theirs") })
	app.Type("id:form-target", "-mine")
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	if r := list(t, s, cftest.ZoneID, rules.Redirects).Rules[1]; r.Redirect.Target.Text != "https://example.com/theirs" {
		t.Fatalf("the newer target was overwritten: %+v", r)
	}
	set := list(t, s, cftest.ZoneID, rules.Redirects)
	if _, err := c.DeleteRule(t.Context(), cftest.ZoneID, rules.Redirects, set.ID, id); err != nil {
		t.Fatal(err)
	}
	app.Press("id:form-save")
	app.WaitFor("text:/deleted elsewhere/", wait)
}

func TestEnableMoveDelete(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.Redirects))
	app.WaitFor("text:Careers moved", wait)
	order := func() []string {
		var ids []string
		for _, r := range list(t, s, cftest.ZoneID, rules.Redirects).Rules {
			ids = append(ids, r.ID)
		}
		return ids
	}
	ids := order()
	a, b, c := ids[0], ids[1], ids[2]
	row := "id:rule-" + a
	app.Press(row + " >> id:rule-enabled")
	app.WaitUntil(wait, func() bool { return !list(t, s, cftest.ZoneID, rules.Redirects).Rules[0].Enabled })
	for _, step := range []struct {
		item string
		want []string
	}{{"rule-down", []string{b, a, c}}, {"rule-bottom", []string{b, c, a}}, {"rule-up", []string{b, a, c}}, {"rule-top", []string{a, b, c}}} {
		app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
		app.Press(row + " >> id:rule-menu")
		app.WaitFor("id:"+step.item, wait)
		app.Press("id:" + step.item)
		app.WaitUntil(wait, func() bool { return slices.Equal(order(), step.want) })
	}
	app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
	app.Press(row + " >> id:rule-menu")
	app.WaitFor("id:rule-delete", wait)
	if app.Enabled("id:rule-up") || !app.Enabled("id:rule-down") {
		t.Error("the first rule can go up, or cannot go down")
	}
	app.Press("id:rule-delete")
	app.WaitFor("text:Delete Old shop to the new one?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:Old shop to the new one", wait)
	// A rule without a name goes by its place, in the form too.
	app.Find("id:rule-" + c + " >> label:Enable rule 2")
	app.Press("id:rule-" + c)
	app.WaitFor("id:form-delete", wait)
	app.Press("id:form-delete")
	app.WaitFor("text:Delete rule 2?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule-page", wait)
	if got := order(); !slices.Equal(got, []string{b}) {
		t.Fatalf("the rules left are %v", got)
	}
}

type roundTrip func(r *http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestBusy holds the other rules' switches and moves while a change is on its way.
func TestBusy(t *testing.T) {
	s := cftest.Demo()
	free := make(chan struct{})
	held := through(s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			<-free
		}
		return s.RoundTrip(r)
	})
	app := show(t, held, cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:Careers moved", wait)
	set := list(t, s, cftest.ZoneID, rules.Redirects)
	other := "id:rule-" + set.Rules[1].ID
	app.Press("id:rule-" + set.Rules[0].ID + " >> id:rule-enabled")
	if app.Enabled(other + " >> id:rule-enabled") {
		t.Error("another rule's switch can be pressed")
	}
	close(free)
	app.WaitUntil(wait, func() bool { return app.Enabled(other + " >> id:rule-enabled") })
}

// through is the server's session with do between the view and it.
func through(s *cftest.Server, do roundTrip) *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: do}})
}

// TestChangeDuringRefresh changes something while an answer from before the change is still on its way, which must not bring the old state back.
func TestChangeDuringRefresh(t *testing.T) {
	for name, test := range map[string]struct {
		tab, path string
		change    func(app *nsgotest.App)
		still     func(app *nsgotest.App) bool
	}{
		"delete": {string(rules.Redirects), "/entrypoint", func(app *nsgotest.App) {
			app.Press("text:Careers moved")
			app.WaitFor("id:form-delete", wait)
			app.Press("id:form-delete")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:rule-page", wait)
		}, func(app *nsgotest.App) bool { return !app.Exists("text:Careers moved") }},
		"save": {string(rules.Redirects), "/entrypoint", func(app *nsgotest.App) {
			app.Press("id:add")
			app.WaitFor("id:rule-page", wait)
			app.Type("id:form-name", "Newest")
			app.Type("id:expression", "ssl")
			app.Type("id:form-target", "https://example.com/")
			saved(app)
		}, func(app *nsgotest.App) bool { return app.Exists("text:Newest") }},
		"transform": {"managed", "/managed_headers", func(app *nsgotest.App) {
			app.Press("id:switch-add_security_headers")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:switch-add_security_headers") })
		}, func(app *nsgotest.App) bool {
			return app.Exists("id:transform-add_security_headers >> state:checked")
		}},
		"normalization": {"managed", "/url_normalization", func(app *nsgotest.App) {
			app.Press("id:normalize-origin")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:normalize-incoming") })
		}, func(app *nsgotest.App) bool { return app.Find("id:normalize-origin").Props.Checked }},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			var hold atomic.Bool
			held, free := make(chan struct{}), make(chan struct{})
			app := show(t, through(s, func(r *http.Request) (*http.Response, error) {
				resp, err := s.RoundTrip(r)
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, test.path) && hold.CompareAndSwap(true, false) {
					close(held)
					<-free
				}
				return resp, err
			}), cftest.ZoneID, desk, mac("en-US", false))
			app.WaitFor("text:Careers moved", wait)
			app.Press("id:tab-" + test.tab)
			ready := func() bool { return app.Enabled("id:refresh") }
			app.WaitUntil(wait, ready)
			hold.Store(true)
			app.Press("id:refresh")
			<-held
			test.change(app)
			app.WaitUntil(wait, func() bool { return test.still(app) })
			close(free)
			app.WaitUntil(wait, ready)
			if !test.still(app) {
				t.Fatal("the older answer brought the old state back")
			}
		})
	}
}

// TestLeaveWhileSaving gives a save up after Cloudflare did it and before it said so: the rules then show what it did.
func TestLeaveWhileSaving(t *testing.T) {
	s := cftest.Demo()
	done := make(chan struct{})
	app := show(t, through(s, func(r *http.Request) (*http.Response, error) {
		resp, err := s.RoundTrip(r)
		if r.Method == http.MethodPatch {
			close(done)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return resp, err
	}), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:Careers moved", wait)
	app.Press("text:Careers moved")
	app.WaitFor("id:rule-page", wait)
	app.Type("id:form-name", " on")
	app.Press("id:form-save")
	<-done
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:Careers moved on", wait)
}

// TestSavedWhileAsking takes the question about losing changes away with the form that a save closed.
func TestSavedWhileAsking(t *testing.T) {
	s := cftest.Demo()
	free := make(chan struct{})
	app := show(t, through(s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			<-free
		}
		return s.RoundTrip(r)
	}), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:Careers moved", wait)
	app.Press("text:Careers moved")
	app.WaitFor("id:rule-page", wait)
	app.Type("id:form-name", " on")
	app.Press("id:form-save")
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	close(free)
	app.WaitForGone("id:rule-page", wait)
	app.WaitForGone("id:confirm-action", wait)
}

// TestTurningOff names no other transform as the obstacle once the only one is off, though the answer that clears it is on its way.
func TestTurningOff(t *testing.T) {
	s := cftest.Demo()
	free := make(chan struct{})
	app := show(t, through(s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			<-free
		}
		return s.RoundTrip(r)
	}), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("id:tab-managed", wait)
	app.Press("id:tab-managed")
	app.WaitFor("text:/^Not together with/", wait)
	app.Press("id:switch-add_true_client_ip_headers")
	app.Settle()
	if app.Exists("text:/^Not together with/") {
		t.Errorf("it says %q", app.Find("text:/^Not together with/").Text)
	}
	close(free)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:switch-remove_visitor_ip_headers") })
}

// TestFailedSwitch puts the switch back where Cloudflare left it.
func TestFailedSwitch(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, string(rules.Origins))
	app.WaitFor("text:Staging port", wait)
	s.Handle("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	row := "id:rule-" + list(t, s, cftest.ZoneID, rules.Origins).Rules[1].ID
	app.Press(row + " >> id:rule-enabled")
	app.WaitFor("text:/lacks the permission/", wait)
	app.WaitUntil(wait, func() bool { return app.Exists(row+" >> state:checked") && app.Enabled(row+" >> id:rule-enabled") })
}

func TestManaged(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	app := open(t, s, cftest.ZoneID, "managed")
	app.WaitFor("id:switch-add_security_headers", wait)
	on := func(id string) bool {
		all, err := c.ManagedTransforms(t.Context(), cftest.ZoneID)
		if err != nil {
			t.Fatal(err)
		}
		return all[slices.IndexFunc(all, func(m rules.ManagedTransform) bool { return m.ID == id })].Enabled
	}
	if app.Exists("id:add") {
		t.Error("a managed transform can be added")
	}
	const hidden, client = "remove_visitor_ip_headers", "add_true_client_ip_headers"
	if app.Enabled("id:switch-" + hidden) {
		t.Error("a transform can be turned on beside the one that excludes it")
	}
	app.Find("text:Not together with Add True-Client-IP header")
	app.Press("id:switch-" + client)
	app.WaitUntil(wait, func() bool { return !on(client) && app.Enabled("id:switch-"+hidden) })
	app.Press("id:switch-" + hidden)
	app.WaitUntil(wait, func() bool { return on(hidden) && app.Exists("text:Not together with Remove visitor IP headers") })
	app.Press("id:switch-add_security_headers")
	app.WaitUntil(wait, func() bool { return on("add_security_headers") })

	is := func(scope, kind string) func() bool {
		return func() bool {
			n, err := c.Normalization(t.Context(), cftest.ZoneID)
			if err != nil {
				t.Fatal(err)
			}
			return n == rules.Normalization{Type: kind, Scope: scope} && app.Enabled("id:normalize-incoming")
		}
	}
	app.WaitFor("id:normalize-origin", wait)
	app.Press("id:normalize-origin")
	app.WaitUntil(wait, is("both", "cloudflare"))
	choose(app, "normalize-type", "RFC 3986")
	app.WaitUntil(wait, is("both", "rfc3986"))
	app.Press("id:normalize-incoming")
	app.WaitUntil(wait, is("none", "rfc3986"))
	if app.Enabled("id:normalize-origin") {
		t.Error("URLs to the origin can be normalized without the incoming ones")
	}
}

func TestPageRules(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, cftest.ZoneID, "pagerules")
	app.WaitFor("text:http://example.com/blog/*", wait)
	app.Press("text:http://example.com/blog/*")
	app.WaitFor("id:page-rule-info", wait)
	if got := app.Find("id:page-rule-actions").Text; got != "forwarding_url: 301 https://blog.example.com/$1" {
		t.Fatalf("the actions are %q", got)
	}
	app.Press("id:page-rule-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:http://example.com/blog/*", wait)
	app.Find("text:*example.com/images/*")
	if all, err := rules.NewClient(s.Session()).PageRules(t.Context(), cftest.ZoneID); err != nil || len(all) != 2 {
		t.Fatalf("PageRules = %+v, %v", all, err)
	}
	app = open(t, s, otherZone, "pagerules")
	app.WaitFor("id:no-page-rules", wait)
}

// TestSwitchPageRule turns a rule on, moves it and says why Cloudflare refuses, on a phone too.
func TestSwitchPageRule(t *testing.T) {
	for _, width := range []core.Points{desk, 360} {
		s := cftest.Demo()
		app := show(t, s.Session(), cftest.ZoneID, width, mac("en-US", false))
		read := func() []rules.PageRule {
			all, err := rules.NewClient(s.Session()).PageRules(t.Context(), cftest.ZoneID)
			if err != nil {
				t.Fatal(err)
			}
			return all
		}
		was := read()
		if width < desk {
			choose(app, "kind", "Page rules")
		} else {
			app.Press("id:tab-pagerules")
		}
		first := "id:page-rule-" + was[0].ID
		app.WaitFor(first, wait)
		app.Press(first + " >> label:Enable " + was[0].Target)
		app.WaitUntil(wait, func() bool { return !read()[0].Enabled })
		app.WaitUntil(wait, func() bool { return app.Enabled(first + " >> id:page-rule-enabled") })
		app.Press(first + " >> id:page-rule-menu")
		app.WaitFor("id:page-rule-down", wait)
		if app.Enabled("id:page-rule-up") {
			t.Error("the first rule can move up")
		}
		app.Press("id:page-rule-down")
		app.WaitUntil(wait, func() bool { return read()[1].ID == was[0].ID })
		app.WaitUntil(wait, func() bool { return app.Enabled(first + " >> id:page-rule-enabled") })
		s.Handle("PATCH /zones/{zone}/pagerules/{rule}", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(400, 1004, "Page Rule validation failed")
		})
		app.Press(first + " >> id:page-rule-enabled")
		app.WaitFor("text:/Page Rule validation failed/", wait)
		app.WaitUntil(wait, func() bool { return !app.Find(first + " >> id:page-rule-enabled").Props.Checked })
	}
}

// TestOnDemand loads a kind of rules when its tab first shows, and again when asked to.
func TestOnDemand(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s.Session(), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:Careers moved", wait)
	if n := len(s.Requests()); n != 1 {
		t.Fatalf("the first tab took %d requests: %v", n, s.Requests())
	}
	app.Press("id:tab-" + string(rules.Origins))
	app.WaitFor("text:Staging port", wait)
	app.Press("id:tab-" + string(rules.Redirects))
	app.WaitFor("text:Careers moved", wait)
	if n := len(s.Requests()); n != 2 {
		t.Fatalf("two tabs took %d requests: %v", n, s.Requests())
	}
	app.Press("label:Refresh")
	app.WaitUntil(wait, func() bool { return len(s.Requests()) == 3 })
}

// TestNoZone does not take a request that led nowhere for a zone without rules.
func TestNoZone(t *testing.T) {
	if set, err := rules.NewClient(cftest.Demo().Session()).Rules(t.Context(), "", rules.Redirects); err == nil {
		t.Errorf("no zone has %v", set)
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const path = "GET /zones/{zone}/rulesets/phases/{phase}/entrypoint"
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := show(t, s.Session(), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle(path, func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusNotFound, 10003, "none") })
	app.Press("id:retry")
	app.WaitFor("id:no-rules", wait)
}

// TestOddRule opens a rule this package has no fields for, as another tool or a newer API could have made, and changes only its name.
func TestOddRule(t *testing.T) {
	s := cftest.Demo()
	params := map[string]any{"from_list": map[string]any{"name": "moved", "key": "http.request.full_uri"}}
	rule := map[string]any{"id": "y", "version": "1", "last_updated": time.Now(), "enabled": true, "description": "From a list", "action": "redirect", "expression": "http.request.full_uri in $moved", "action_parameters": params, "logging": map[string]any{"enabled": true}}
	set := func() cftest.Response {
		return cftest.Result(map[string]any{"id": "x", "name": "default", "kind": "zone", "phase": rules.Redirects, "version": "1", "last_updated": time.Now(), "rules": []any{rule}})
	}
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response { return set() })
	var sent map[string]any
	s.Handle("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(r *cftest.Request) cftest.Response {
		_ = json.Unmarshal(r.Body, &sent)
		return set()
	})
	app := show(t, s.Session(), cftest.ZoneID, desk, mac("en-US", false))
	app.WaitFor("text:from_list · logging", wait)
	app.Press("text:From a list")
	app.WaitFor("id:rule-page", wait)
	if app.Exists("id:form-target") {
		t.Error("a redirect from a list asks for a URL")
	}
	app.Type("id:form-name", "s")
	saved(app)
	if sent["description"] != "From a lists" || !reflect.DeepEqual(sent["action_parameters"], params) || sent["logging"] == nil {
		t.Fatalf("what was sent is %v", sent)
	}
}

func TestBackButton(t *testing.T) {
	left := false
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return rules.View{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: func() { left = true }}
	}, nsgotest.Size(desk, 760), nsgotest.Environment(mac("en-US", false)))
	app.WaitFor("text:Careers moved", wait)
	app.Press("label:Back")
	if !left {
		t.Fatal("the back button does not leave")
	}
}

// TestPhone goes the main ways at a phone's width: the kinds are in a menu, and nothing is wider than the window.
func TestPhone(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s.Session(), cftest.ZoneID, 390, core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"})
	app.WaitFor("text:Careers moved", wait)
	if app.Exists("id:tabs") {
		t.Fatal("the tabs show on a phone")
	}
	choose(app, "kind", "Response headers")
	app.WaitFor("text:Framing and origin software", wait)
	app.Press("text:Framing and origin software")
	app.WaitFor("id:header-3", wait)
	for _, id := range []string{"form-save", "header-3 >> id:header-remove", "header-1 >> id:header-value"} {
		if box := app.Find("id:" + id).Frame; box.Size.Width <= 0 || box.Size.Width > 390 {
			t.Errorf("%s is %v wide", id, box.Size.Width)
		}
	}
	if w := app.Find("id:header-1 >> id:header-name").Frame.Size.Width; w < 280 {
		t.Errorf("a header's name has %v", w)
	}
	app.Press("id:header-3 >> id:header-remove")
	app.WaitForGone("id:header-3", wait)
	saved(app)
	if got := list(t, s, cftest.ZoneID, rules.ResponseHeaders).Rules[0].Headers; len(got) != 2 {
		t.Fatalf("the headers are %+v", got)
	}
}

// TestEscapes sends IDs as parts of a path whatever is in them.
func TestEscapes(t *testing.T) {
	var asked *url.URL
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = r.URL
		return nil, http.ErrHandlerTimeout
	})}})
	if _, err := rules.NewClient(s).MoveRule(t.Context(), "a/b", "c?d", "e#f", ""); err == nil || asked == nil || !strings.HasSuffix(asked.EscapedPath(), "/zones/a%2Fb/rulesets/c%3Fd/rules/e%23f") {
		t.Fatalf("asked %v, %v", asked, err)
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		env   core.Environment
	}{"": {desk, mac("en-US", false)}, "phone-": {390, mac("en-US", false)}, "dark-": {desk, mac("en-US", true)}, "zh-": {desk, mac("zh-Hans", false)}, "zh-phone-": {390, mac("zh-Hans", false)}} {
		t.Run(name, func(t *testing.T) {
			app := show(t, cftest.Demo().Session(), cftest.ZoneID, look.width, look.env)
			shot := func(until, as string) {
				t.Helper()
				app.WaitFor(until, wait)
				app.Advance(time.Second)
				app.Screenshot(name + as)
			}
			back := func() {
				t.Helper()
				app.Press("id:rule-page >> role:button >> nth=0")
				app.WaitForGone("id:rule-page", wait)
				app.Advance(time.Second)
			}
			tab := func(id, until string) {
				t.Helper()
				if look.width >= desk {
					app.Press("id:tab-" + id)
					return
				}
				// A list of the platform closes by itself when someone uses the machine's other windows meanwhile, so what is not there yet is chosen again, after leaving the rule that a press meant for the list may have opened under it.
				for try := 0; try < 10 && !app.Exists(until); try++ {
					if app.Exists("id:rule-page") {
						back()
					}
					app.Press("id:kind")
					app.Advance(500 * time.Millisecond)
					if app.Exists("id:tab-" + id) {
						app.Press("id:tab-" + id)
					}
					app.Advance(time.Second)
				}
			}
			shot("text:Careers moved", "redirects")
			for _, f := range []struct {
				phase      rules.Phase
				rule, name string
			}{{rules.Redirects, "Old shop to the new one", "redirect"}, {rules.Rewrites, "Tracking out of the cache", "rewrite"}, {rules.ResponseHeaders, "Framing and origin software", "headers"}, {rules.CacheRules, "Assets for a month", "cache"}, {rules.Origins, "Documentation host", "origin"}, {rules.Configuration, "Admin area", "config"}, {rules.CustomErrors, "API errors", "error"}} {
				tab(string(f.phase), "text:"+f.rule)
				if f.name != "redirect" {
					shot("text:"+f.rule, f.name+"-rules")
				}
				app.Press("text:" + f.rule)
				shot("id:rule-page", f.name)
				if f.phase == rules.CacheRules {
					app.Press("id:form-key-more >> role:button")
					app.WaitFor("id:form-key-cookies-present", wait)
					app.ScrollIntoView("id:config-add")
					shot("id:form-key-cookies-present", "cache-key")
				}
				back()
			}
			tab(string(rules.Compression), "id:no-rules")
			shot("id:no-rules", "none")
			app.Press("id:add")
			shot("id:form-compression", "new")
			back()
			tab(string(rules.Redirects), "text:Careers moved")
			app.Press("id:add")
			app.WaitFor("id:templates", wait)
			app.Press("id:templates")
			shot("id:template-www", "templates")
			app.Press("id:template-www")
			shot("id:rule-page", "from-template")
			back()
			tab("errorpages", "id:error-page-500_errors")
			shot("id:error-page-500_errors", "error-pages")
			app.Press("id:error-page-500_errors")
			shot("id:error-page-url", "error-page")
			app.Press("id:error-page-form-cancel")
			app.WaitForGone("id:error-page-form", wait)
			tab("snippets", "text:security_headers")
			shot("text:security_headers", "snippets")
			app.Press("text:ab_test")
			app.WaitFor("id:snippet-code", wait)
			shot("id:snippet-page", "snippet")
			app.Press("id:snippet-page >> role:button >> nth=0")
			app.WaitForGone("id:snippet-page", wait)
			app.Advance(time.Second)
			tab("managed", "id:normalize-type")
			shot("id:normalize-type", "managed")
			tab("pagerules", "id:page-rule")
			shot("id:page-rule", "page-rules")
			app.Press("text:http://example.com/blog/*")
			shot("id:page-rule-info", "page-rule")
		})
	}
}
