package zaraz_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zaraz"
)

const (
	wait = 5 * time.Second
	base = "zones/" + cftest.ZoneID + "/settings/zaraz/"
)

func TestMain(m *testing.M) {
	// An app shows the languages its own catalog has.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

func start(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	view := zaraz.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}
	options = append([]nsgotest.Option{nsgotest.Size(width, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	return nsgotest.Start(t, func(*core.Scope) core.Node { return view }, options...)
}

func ready(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, options...)
	app.WaitFor("text:Google Analytics 4", wait)
	return app
}

// ask sends a request of the test's own.
func ask(t *testing.T, s *cftest.Server, method, what string, in, out any) {
	t.Helper()
	if err := s.Session().JSON(t.Context(), method, base+what, nil, in, out); err != nil {
		t.Fatal(err)
	}
}

// withSecret adds a variable that is a secret.
func withSecret(t *testing.T, s *cftest.Server) {
	t.Helper()
	var config map[string]any
	ask(t, s, http.MethodGet, "config", nil, &config)
	config["variables"].(map[string]any)["sPxT"] = map[string]any{"name": "pixel token", "type": "secret", "value": "hush"}
	ask(t, s, http.MethodPut, "config", config, nil)
}

func tool(t *testing.T, c zaraz.Config, name string) zaraz.Tool {
	t.Helper()
	for _, o := range c.Tools {
		if o.Name == name {
			return o
		}
	}
	t.Fatalf("there is no %s in %+v", name, c.Tools)
	return zaraz.Tool{}
}

// writes is how many requests s got that change something.
func writes(s *cftest.Server) int {
	n := 0
	for _, r := range s.Requests() {
		if !strings.HasPrefix(r, http.MethodGet) {
			n++
		}
	}
	return n
}

func TestConfig(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zaraz.NewClient(s.Session()), t.Context()
	config, err := c.Config(ctx, cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	if o := tool(t, config, "Google Analytics 4"); o.Component != "google-analytics_v4" || !o.Enabled || o.Actions != 3 {
		t.Errorf("Google Analytics is %+v", o)
	}
	if o := tool(t, config, "Server events"); o.Component != "server-events" || o.Actions != 1 {
		t.Errorf("the tool of the account's own is %+v", o)
	}
	if len(config.Triggers) != 3 || config.Triggers[1].Name != "Order placed" || config.Triggers[1].Description == "" {
		t.Errorf("the triggers are %+v", config.Triggers)
	}
	if want := []zaraz.Variable{{ID: "cRnc", Name: "currency", Type: zaraz.VariableText, Value: "EUR"}, {ID: "vSgm", Name: "segment", Type: zaraz.VariableWorker, Value: "visitor-segments"}}; !reflect.DeepEqual(config.Variables, want) {
		t.Errorf("the variables are %+v", config.Variables)
	}
	if previews, err := c.Previews(ctx, cftest.ZoneID); err != nil || !previews {
		t.Errorf("it previews: %v, %v", previews, err)
	}
}

// TestConfigOdd reads settings with parts missing.
func TestConfigOdd(t *testing.T) {
	for body, want := range map[string]zaraz.Config{
		`{}`: {},
		`{"tools":null,"triggers":null,"variables":null}`:                                                  {},
		`{"tools":{"a":null},"variables":{"b":{"type":"string","value":{"odd":1}},"c":{"type":"worker"}}}`: {Tools: []zaraz.Tool{{ID: "a", Name: "a"}}, Variables: []zaraz.Variable{{ID: "b", Name: "b", Type: "string"}, {ID: "c", Name: "c", Type: "worker"}}},
		`{"tools":{"a":{"name":"Old","neoEvents":[{},{}]}}}`:                                               {Tools: []zaraz.Tool{{ID: "a", Name: "Old", Actions: 2}}},
	} {
		s := cftest.Demo()
		s.Handle("GET /zones/{zone}/settings/zaraz/config", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(body)) })
		c := zaraz.NewClient(s.Session())
		if got, err := c.Config(t.Context(), cftest.ZoneID); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s reads as %+v, %v", body, got, err)
		}
		if _, err := c.SwitchTool(t.Context(), cftest.ZoneID, "a", true); body != `{"tools":{"a":{"name":"Old","neoEvents":[{},{}]}}}` && !errors.Is(err, zaraz.ErrNoTool) {
			t.Errorf("a tool that is not in %s switches: %v", body, err)
		}
	}
}

// TestSwitchTool changes one thing and no more.
func TestSwitchTool(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zaraz.NewClient(s.Session()), t.Context()
	var before, after map[string]any
	ask(t, s, http.MethodGet, "config", nil, &before)
	config, err := c.Config(ctx, cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	bing := tool(t, config, "Bing Ads")
	if config, err = c.SwitchTool(ctx, cftest.ZoneID, bing.ID, true); err != nil || !tool(t, config, "Bing Ads").Enabled {
		t.Errorf("Bing is %+v, %v", config.Tools, err)
	}
	ask(t, s, http.MethodGet, "config", nil, &after)
	before["tools"].(map[string]any)[bing.ID].(map[string]any)["enabled"] = true
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the settings were %v and are %v", before, after)
	}
	n := writes(s)
	if _, err := c.SwitchTool(ctx, cftest.ZoneID, bing.ID, true); err != nil || writes(s) != n {
		t.Errorf("a tool that is on is written again: %v", err)
	}
	if _, err := c.SwitchTool(ctx, cftest.ZoneID, "gone", true); !errors.Is(err, zaraz.ErrNoTool) {
		t.Errorf("a tool that is gone fails with %v", err)
	}
}

// TestSwitchToolSecret writes nothing that would take the value of a secret away.
func TestSwitchToolSecret(t *testing.T) {
	s := cftest.Demo()
	withSecret(t, s)
	c, ctx := zaraz.NewClient(s.Session()), t.Context()
	config, err := c.Config(ctx, cftest.ZoneID)
	if err != nil || !config.Secret() {
		t.Fatalf("there is no secret in %+v, %v", config, err)
	}
	n := writes(s)
	if _, err := c.SwitchTool(ctx, cftest.ZoneID, tool(t, config, "Bing Ads").ID, true); !errors.Is(err, zaraz.ErrSecrets) || writes(s) != n {
		t.Errorf("it writes beside a secret: %v", err)
	}
}

func TestVersions(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zaraz.NewClient(s.Session()), t.Context()
	first, err := c.History(ctx, cftest.ZoneID, 0)
	if err != nil || len(first) != zaraz.HistoryPage || first[0].Description != "Server events, Bing off" || first[0].Created.IsZero() {
		t.Fatalf("the versions are %+v, %v", first, err)
	}
	rest, err := c.History(ctx, cftest.ZoneID, len(first))
	if err != nil || len(rest) != 2 {
		t.Fatalf("the older ones are %+v, %v", rest, err)
	}
	if err := c.Restore(ctx, cftest.ZoneID, rest[0].ID); err != nil {
		t.Fatal(err)
	}
	if config, err := c.Config(ctx, cftest.ZoneID); err != nil || len(config.Tools) != 1 {
		t.Errorf("restored, the tools are %+v, %v", config.Tools, err)
	}
	if data, err := c.Export(ctx, cftest.ZoneID); err != nil || !strings.Contains(string(data), "Facebook Pixel") {
		t.Errorf("visitors have %s, %v", data, err)
	}
	if err := c.Publish(ctx, cftest.ZoneID, "Back to one"); err != nil {
		t.Fatal(err)
	}
	if data, err := c.Export(ctx, cftest.ZoneID); err != nil || strings.Contains(string(data), "Facebook Pixel") {
		t.Errorf("published, visitors have %s, %v", data, err)
	}
	if now, err := c.History(ctx, cftest.ZoneID, 0); err != nil || now[0].Description != "Back to one" {
		t.Errorf("the newest is %+v, %v", now, err)
	}
}

func TestView(t *testing.T) {
	s := cftest.Demo()
	app := ready(t, s, 900)
	for _, text := range []string{"google-analytics_v4 · 3 actions", "server-events · 1 action", "The thank-you page of the shop", "EUR", "Worker visitor-segments", "Visitors get changes once you publish."} {
		app.WaitFor("text:"+text, wait)
	}
	app.Press("role:switch Bing Ads")
	app.WaitUntil(wait, func() bool { return app.Find("role:switch Bing Ads").Props.Checked })
	app.Press("id:publish")
	app.Type("id:publish-note", "Bing is back")
	app.Press("id:publish-form-submit")
	app.WaitForGone("id:publish-form", wait)
	app.Press("id:more")
	app.Press("id:history")
	app.WaitFor("text:Bing is back", wait)
	app.ScrollIntoView("id:older")
	app.Press("id:older")
	app.WaitForGone("id:older", wait)
	app.ScrollIntoView("id:restore >> nth=12")
	app.Press("id:restore >> nth=12")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:zaraz-history", wait)
	app.WaitForGone("text:Facebook Pixel", wait)
	if !app.Exists("text:Google Analytics 4") {
		t.Error("the first version has no tool")
	}
}

// TestExport saves what is published once the user knows of the secrets in it.
func TestExport(t *testing.T) {
	app := ready(t, cftest.Demo(), 900)
	var saved nsgotest.FileSave
	app.SaveFile = func(f nsgotest.FileSave) string { saved = f; return filepath.Join(t.TempDir(), f.Name) }
	app.Press("id:more")
	app.Press("id:export")
	app.WaitFor("text:/secret variables/", wait)
	app.Press("id:export-form-submit")
	app.WaitUntil(wait, func() bool { return saved.Name != "" })
	if saved.Name != "zaraz-example.com.json" || !json.Valid(saved.Data) {
		t.Errorf("it saves %s, %s", saved.Name, saved.Data)
	}
}

// TestRealtime has nothing to publish and no history.
func TestRealtime(t *testing.T) {
	s := cftest.Demo()
	ask(t, s, http.MethodPut, "workflow", "realtime", nil)
	app := ready(t, s, 900)
	if app.Exists("id:publish") || app.Exists("text:/once you publish/") {
		t.Error("it asks to publish")
	}
	app.Press("id:more")
	app.WaitFor("id:export", wait)
	if app.Exists("id:history") {
		t.Error("it has a history")
	}
}

func TestLocked(t *testing.T) {
	s := cftest.Demo()
	withSecret(t, s)
	app := ready(t, s, 900)
	app.WaitFor("text:/could lose/", wait)
	app.WaitFor("text:Secret", wait)
	if app.Enabled("role:switch Bing Ads") || app.Exists("text:hush") {
		t.Error("a tool switches beside a secret, or the secret shows")
	}
}

func TestEmpty(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/settings/zaraz/config", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"tools": nil}) })
	app := start(t, s, 900)
	app.WaitFor("id:empty", wait)
}

func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /zones/{zone}/settings/zaraz/config", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10000, "Invalid config")
	})
	s.Handle("POST /zones/{zone}/settings/zaraz/publish", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10000, "Nothing to publish")
	})
	app := ready(t, s, 900)
	app.Press("role:switch Bing Ads")
	app.WaitFor("text:/Invalid config/", wait)
	if app.Find("role:switch Bing Ads").Props.Checked {
		t.Error("the tool looks as if it were on")
	}
	app.Press("id:publish")
	app.WaitFor("id:publish-form", wait)
	app.Press("id:publish-form-submit")
	app.WaitFor("text:/Nothing to publish/", wait)

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/settings/zaraz/config", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	start(t, s, 900).WaitFor("id:failure", wait)
}

func TestPhone(t *testing.T) {
	const width = 360
	app := ready(t, cftest.Demo(), width, nsgotest.Locale("zh-CN"))
	fits := func(selector string) {
		t.Helper()
		app.Advance(time.Second)
		var check func(v *nsgotest.View)
		check = func(v *nsgotest.View) {
			if b := v.Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width+0.5 {
				t.Errorf("%s has %s%q from %v to %v", selector, v.Props.TestID, v.Text, b.Origin.X, b.Origin.X+b.Size.Width)
			}
			for _, c := range v.Children {
				check(c)
			}
		}
		check(app.Find(selector))
	}
	fits("id:zaraz")
	app.Press("id:publish")
	app.WaitFor("id:publish-form", wait)
	fits("id:publish-form")
	if app.FindMounted("id:publish-note").Props.Label != "描述" {
		t.Error("the description has no name")
	}
	app.Press("id:publish-form-cancel")
	app.WaitForGone("id:publish-form", wait)
	app.Press("id:more")
	app.Press("id:history")
	app.WaitFor("text:Segment visitors", wait)
	fits("id:zaraz-history")
	if label := app.FindMounted("id:restore >> nth=0").Props.Label; !strings.HasPrefix(label, "恢复 ") {
		t.Errorf("a version's button is called %q", label)
	}
}

func TestLook(t *testing.T) {
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		var options []nsgotest.Option
		if width == 360 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := ready(t, cftest.Demo(), width, options...)
		look := func(picture string) {
			app.Advance(time.Second)
			app.Screenshot(name + picture)
		}
		look("tools")
		app.Press("id:publish")
		app.WaitFor("id:publish-form", wait)
		look("publish")
		app.Press("id:publish-form-cancel")
		app.WaitForGone("id:publish-form", wait)
		app.Press("id:more")
		app.Press("id:export")
		app.WaitFor("id:export-form", wait)
		look("export")
		app.Press("id:export-form-cancel")
		app.WaitForGone("id:export-form", wait)
		app.Press("id:more")
		app.Press("id:history")
		app.WaitFor("text:Segment visitors", wait)
		look("history")
		app.Press("id:restore >> nth=1")
		app.WaitFor("id:confirm-action", wait)
		look("restore")
	}
	s := cftest.Demo()
	withSecret(t, s)
	app := ready(t, s, 900)
	app.WaitFor("text:/could lose/", wait)
	app.Screenshot("secret")
}
