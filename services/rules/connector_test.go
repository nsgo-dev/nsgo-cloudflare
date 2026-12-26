package rules_test

import (
	"encoding/json"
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

func connectorRules(t *testing.T, s *cftest.Server) []rules.ConnectorRule {
	t.Helper()
	list, err := rules.NewClient(s.Session()).ConnectorRules(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func connectorHosts(list []rules.ConnectorRule) []string {
	var hosts []string
	for _, r := range list {
		host, _, _ := strings.Cut(r.Host, ".")
		if !r.Enabled {
			host += " off"
		}
		hosts = append(hosts, host)
	}
	return hosts
}

func TestConnectorClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := rules.NewClient(s.Session()), t.Context()
	want := func(got []rules.ConnectorRule, err error, hosts ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if h := connectorHosts(got); !slices.Equal(h, hosts) {
			t.Fatalf("returned %v, want %v", h, hosts)
		}
		if h := connectorHosts(connectorRules(t, s)); !slices.Equal(h, hosts) {
			t.Fatalf("the rules are %v, want %v", h, hosts)
		}
	}
	was, err := c.ConnectorRules(ctx, cftest.ZoneID)
	want(was, err, "acme-photos", "files", "acme-archive off")
	if was[0] != (rules.ConnectorRule{ID: was[0].ID, Description: "Product photos", Expression: `http.request.uri.path wildcard "/photos/*"`, Enabled: true, Provider: rules.ProviderS3, Host: "acme-photos.s3.eu-west-1.amazonaws.com"}) {
		t.Fatalf("the first rule is %+v", was[0])
	}
	all, err := c.AddConnectorRule(ctx, cftest.ZoneID, rules.ConnectorRule{Expression: "ssl", Enabled: true, Provider: rules.ProviderAzure, Host: "acmevideo.blob.core.windows.net"})
	want(all, err, "acme-photos", "files", "acme-archive off", "acmevideo")
	made := all[3].ID
	all, err = c.MoveConnectorRule(ctx, cftest.ZoneID, made, was[0].ID)
	want(all, err, "acmevideo", "acme-photos", "files", "acme-archive off")
	all, err = c.MoveConnectorRule(ctx, cftest.ZoneID, made, "")
	want(all, err, "acme-photos", "files", "acme-archive off", "acmevideo")
	all, err = c.EditConnectorRule(ctx, cftest.ZoneID, made, func(r *rules.ConnectorRule) error { r.Enabled = false; return nil })
	want(all, err, "acme-photos", "files", "acme-archive off", "acmevideo off")
	for range 2 {
		all, err = c.DeleteConnectorRule(ctx, cftest.ZoneID, made)
		want(all, err, "acme-photos", "files", "acme-archive off")
	}
	if _, err := c.EditConnectorRule(ctx, cftest.ZoneID, made, func(*rules.ConnectorRule) error { return nil }); !errors.Is(err, rules.ErrGone) {
		t.Fatalf("editing a rule that is gone: %v", err)
	}
	if _, err := c.MoveConnectorRule(ctx, cftest.ZoneID, was[0].ID, made); !errors.Is(err, rules.ErrGone) {
		t.Fatalf("moving before a rule that is gone: %v", err)
	}
	stop := errors.New("stop")
	if _, err := c.EditConnectorRule(ctx, cftest.ZoneID, was[0].ID, func(r *rules.ConnectorRule) error { r.Host = ""; return stop }); !errors.Is(err, stop) {
		t.Fatalf("an edit given up: %v", err)
	}
	for _, r := range was {
		if _, err := c.DeleteConnectorRule(ctx, cftest.ZoneID, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	want(nil, nil)
}

// TestConnectorKeeps writes back the rules and the parts of them that the client does not know.
func TestConnectorKeeps(t *testing.T) {
	const path = "/zones/{zone}/cloud_connector/rules"
	s := cftest.Demo()
	stored := `[{"id":"a","provider":"moon_storage","expression":"ssl","weight":7,"parameters":{"host":"a.example.com","class":"cold"}},null,{"id":"b","enabled":true,"provider":"aws_s3","expression":"true","description":"B","ref":"b1","parameters":{"host":"b.s3.amazonaws.com","class":"hot"}}]`
	var wrote string
	s.Handle("GET "+path, func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(stored)) })
	s.Handle("PUT "+path, func(r *cftest.Request) cftest.Response {
		wrote = string(r.Body)
		return cftest.Result(json.RawMessage(wrote))
	})
	c := rules.NewClient(s.Session())
	if _, err := c.EditConnectorRule(t.Context(), cftest.ZoneID, "b", func(r *rules.ConnectorRule) error { r.Host = "c.s3.amazonaws.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(wrote), &got); err != nil || len(got) != 2 {
		t.Fatalf("wrote %s, %v", wrote, err)
	}
	if _, set := got[0]["enabled"]; set || got[0]["weight"] != 7.0 || got[0]["provider"] != "moon_storage" || got[0]["parameters"].(map[string]any)["class"] != "cold" {
		t.Errorf("the other rule became %v", got[0])
	}
	if p := got[1]["parameters"].(map[string]any); got[1]["ref"] != "b1" || p["class"] != "hot" || p["host"] != "c.s3.amazonaws.com" {
		t.Errorf("the edited rule became %v", got[1])
	}
	wrote = ""
	if _, err := c.EditConnectorRule(t.Context(), cftest.ZoneID, "b", func(*rules.ConnectorRule) error { return nil }); err != nil || wrote != "" {
		t.Errorf("an edit of nothing wrote %q, %v", wrote, err)
	}
	stored = "null"
	if list := connectorRules(t, s); len(list) != 0 {
		t.Errorf("without rules the list is %v", list)
	}
}

func TestAddConnectorRule(t *testing.T) {
	for _, width := range []core.Points{desk, 360} {
		s := cftest.Demo()
		app := openConnector(t, s, width)
		app.Press("id:add")
		app.WaitFor("id:connector-form", wait)
		if app.Enabled("id:connector-form-submit") {
			t.Error("a rule without an expression can be saved")
		}
		app.Type("id:connector-name", "Videos")
		app.Type("id:connector-expression", `starts_with(http.request.uri.path, "/videos/")`)
		app.Type("id:connector-host", "pub-1234.r2.dev")
		app.WaitFor("text:/not its r2.dev address/", wait)
		if app.Enabled("id:connector-form-submit") {
			t.Error("an r2.dev address can be saved")
		}
		choose(app, "connector-provider", "Amazon S3")
		app.Clear("id:connector-host")
		app.Type("id:connector-host", "https://acme-videos.s3.amazonaws.com/intro.mp4")
		app.Press("id:connector-form-submit")
		app.WaitForGone("id:connector-form", wait)
		app.WaitFor("text:Videos", wait)
		list := connectorRules(t, s)
		made := list[len(list)-1]
		if made.ID = ""; len(list) != 4 || made != (rules.ConnectorRule{Description: "Videos", Expression: `starts_with(http.request.uri.path, "/videos/")`, Enabled: true, Provider: rules.ProviderS3, Host: "acme-videos.s3.amazonaws.com"}) {
			t.Errorf("made %+v", made)
		}
	}
}

func openConnector(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := show(t, s.Session(), cftest.ZoneID, width, mac("en-US", false))
	if width < desk {
		choose(app, "kind", "Cloud Connector")
	} else {
		app.Press("id:tab-connector")
	}
	app.WaitFor("text:Product photos", wait)
	return app
}

// TestEditConnectorRule changes a rule while others change too, and says so when what it changes was changed elsewhere or is gone.
func TestEditConnectorRule(t *testing.T) {
	s := cftest.Demo()
	c := rules.NewClient(s.Session())
	app := openConnector(t, s, desk)
	first := connectorRules(t, s)[0]
	elsewhere := func(change func(*rules.ConnectorRule)) {
		t.Helper()
		if _, err := c.EditConnectorRule(t.Context(), cftest.ZoneID, first.ID, func(r *rules.ConnectorRule) error { change(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("text:Product photos")
	app.WaitFor("id:connector-form", wait)
	if app.Enabled("id:connector-form-submit") {
		t.Error("a rule that nobody changed can be saved")
	}
	elsewhere(func(r *rules.ConnectorRule) { r.Enabled = false })
	if _, err := c.AddConnectorRule(t.Context(), cftest.ZoneID, rules.ConnectorRule{Expression: "ssl", Provider: rules.ProviderGoogle, Host: "late.storage.googleapis.com"}); err != nil {
		t.Fatal(err)
	}
	app.Type("id:connector-name", " and videos")
	app.Press("id:connector-form-submit")
	app.WaitForGone("id:connector-form", wait)
	app.WaitFor("text:late.storage.googleapis.com", wait)
	list := connectorRules(t, s)
	if len(list) != 4 || list[0].Enabled || list[0].Description != "Product photos and videos" {
		t.Errorf("after the edit the rules are %+v", list)
	}
	app.Press("text:Product photos and videos")
	app.WaitFor("id:connector-form", wait)
	app.Clear("id:connector-host")
	app.Type("id:connector-host", "mine.s3.amazonaws.com")
	elsewhere(func(r *rules.ConnectorRule) { r.Host = "theirs.s3.amazonaws.com" })
	app.Press("id:connector-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if _, err := c.DeleteConnectorRule(t.Context(), cftest.ZoneID, first.ID); err != nil {
		t.Fatal(err)
	}
	app.Press("id:connector-form-submit")
	app.WaitFor("text:/deleted elsewhere/", wait)
	if len(connectorRules(t, s)) != 3 {
		t.Error("a rule that is gone came back")
	}
}

func TestConnectorList(t *testing.T) {
	for _, width := range []core.Points{desk, 360} {
		s := cftest.Demo()
		app := openConnector(t, s, width)
		first := "id:connector-rule-" + connectorRules(t, s)[0].ID
		free := func() {
			t.Helper()
			app.WaitUntil(wait, func() bool { return app.Enabled(first + " >> id:connector-rule-enabled") })
		}
		is := func(hosts ...string) {
			t.Helper()
			app.WaitUntil(wait, func() bool { return slices.Equal(connectorHosts(connectorRules(t, s)), hosts) })
		}
		app.Press(first + " >> label:Enable Product photos")
		is("acme-photos off", "files", "acme-archive off")
		free()
		app.Press(first + " >> id:connector-rule-menu")
		app.WaitFor("id:connector-rule-down", wait)
		if app.Enabled("id:connector-rule-up") {
			t.Error("the first rule can move up")
		}
		app.Press("id:connector-rule-down")
		is("files", "acme-photos off", "acme-archive off")
		free()
		s.Handle("PUT /zones/{zone}/cloud_connector/rules", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		app.Press(first + " >> id:connector-rule-enabled")
		app.WaitFor("text:/Authentication error/", wait)
		app.WaitUntil(wait, func() bool { return !app.Find(first + " >> id:connector-rule-enabled").Props.Checked })
	}
}

func TestDeleteConnectorRule(t *testing.T) {
	s := cftest.Demo()
	app := openConnector(t, s, desk)
	first := "id:connector-rule-" + connectorRules(t, s)[0].ID
	app.Press(first + " >> id:connector-rule-menu")
	app.WaitFor("id:connector-rule-delete", wait)
	app.Press("id:connector-rule-delete")
	app.WaitFor("text:Delete Product photos?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone(first, wait)
	if h := connectorHosts(connectorRules(t, s)); !slices.Equal(h, []string{"files", "acme-archive off"}) {
		t.Errorf("left %v", h)
	}
}

// TestConnectorRefused shows what Cloudflare says of a host it does not take.
func TestConnectorRefused(t *testing.T) {
	app := openConnector(t, cftest.Demo(), desk)
	app.Press("id:add")
	app.WaitFor("id:connector-form", wait)
	app.Type("id:connector-expression", "ssl")
	choose(app, "connector-provider", "Amazon S3")
	app.Type("id:connector-host", "bucket.example.com")
	app.Press("id:connector-form-submit")
	app.WaitFor("text:/not a valid host/", wait)
}

func TestLookConnector(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		env   core.Environment
	}{"": {desk, mac("en-US", false)}, "phone-": {360, mac("en-US", false)}, "zh-phone-": {360, mac("zh-Hans", false)}} {
		t.Run(name, func(t *testing.T) {
			app := show(t, cftest.Demo().Session(), cftest.ZoneID, look.width, look.env)
			if look.width < desk {
				choose(app, "kind", "Cloud Connector")
			} else {
				app.Press("id:tab-connector")
			}
			app.WaitFor("text:Product photos", wait)
			app.Settle()
			app.Screenshot(name + "connector")
			app.Press("text:Product photos")
			app.WaitFor("id:connector-form", wait)
			app.Settle()
			app.Screenshot(name + "connector-form")
		})
	}
}
