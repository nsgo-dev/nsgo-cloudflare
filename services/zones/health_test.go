package zones_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
)

func checkNamed(t *testing.T, c *zones.Client, name string) zones.HealthCheck {
	t.Helper()
	list, err := c.HealthChecks(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(h zones.HealthCheck) bool { return h.Name == name })
	if i < 0 {
		t.Fatalf("no check %s in %+v", name, list)
	}
	return list[i]
}

func TestHealthClient(t *testing.T) {
	c, ctx := zones.NewClient(cftest.Demo().Session()), t.Context()
	list, err := c.HealthChecks(ctx, cftest.ZoneID)
	if err != nil || len(list) != 4 || list[0].Name != "api-origin" || list[0].Status != zones.Unhealthy || list[0].Failure == "" || list[0].HTTP.Path != "/healthz" || list[0].HTTP.Host != "example.com" || list[2].Type != zones.CheckTCP || list[2].Port != 22 {
		t.Fatalf("HealthChecks = %+v, %v", list, err)
	}
	want := zones.HealthCheck{Name: "new", Address: "192.0.2.77", Type: zones.CheckHTTP, Port: 8080, Interval: 30, Timeout: 4, Retries: 1, Fails: 2, Successes: 3, Regions: []string{"OC", "WEU"}, HTTP: zones.HTTPCheck{Method: "HEAD", Path: "/up", Host: "example.com", Codes: []string{"2xx", "304"}, Redirects: true}}
	made, err := c.CreateHealthCheck(ctx, cftest.ZoneID, want)
	if err != nil || made.ID == "" {
		t.Fatalf("CreateHealthCheck = %+v, %v", made, err)
	}
	if made.Port != 8080 || made.HTTP.Method != "HEAD" || !slices.Equal(made.HTTP.Codes, want.HTTP.Codes) || !slices.Equal(made.Regions, want.Regions) || made.Fails != 2 || made.Successes != 3 || !made.HTTP.Redirects {
		t.Errorf("made %+v", made)
	}
	saved, err := c.UpdateHealthCheck(ctx, cftest.ZoneID, made.ID, func(h *zones.HealthCheck) error { h.Type, h.Port, h.Suspended = zones.CheckTCP, 22, true; return nil })
	if err != nil || saved.Port != 22 || saved.Status != zones.Suspended || saved.HTTP.Path != "" || saved.Interval != 30 {
		t.Errorf("UpdateHealthCheck = %+v, %v", saved, err)
	}
	for range 2 {
		if err := c.DeleteHealthCheck(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.CreateHealthCheck(ctx, cftest.ZoneID, zones.HealthCheck{Name: "bad name", Address: "192.0.2.1", Type: zones.CheckTCP}); err == nil || !strings.Contains(err.Error(), "invalid name") {
		t.Errorf("a bad name answers %v", err)
	}
}

// TestHealthKept sends back what a check has that HealthCheck does not, other headers among it, and reads a check with parts missing.
func TestHealthKept(t *testing.T) {
	s := cftest.New()
	now := `{"id":"x","name":"web","address":"192.0.2.1","type":"HTTPS","status":"healthy","failure_reason":"","future":{"a":1},"http_config":{"method":"GET","path":"/","port":443,"expected_codes":null,"header":{"host":["a.example.com"],"X-Probe":["1"]},"later":true},"tcp_config":null}`
	s.Handle("GET /zones/{zone}/healthchecks/{check}", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(now)) })
	var sent map[string]any
	s.Handle("PUT /zones/{zone}/healthchecks/{check}", func(r *cftest.Request) cftest.Response {
		sent = nil
		r.Decode(&sent)
		return cftest.Result(json.RawMessage(`null`))
	})
	c := zones.NewClient(s.Session())
	if _, err := c.UpdateHealthCheck(t.Context(), "z", "x", func(h *zones.HealthCheck) error { h.HTTP.Host = "b.example.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	ask, _ := sent["http_config"].(map[string]any)
	header, _ := json.Marshal(ask["header"])
	if string(header) != `{"Host":["b.example.com"],"X-Probe":["1"]}` || ask["later"] != true || sent["future"] == nil || sent["status"] != nil || sent["id"] != nil {
		t.Errorf("sent %+v", sent)
	}
	s.Handle("GET /zones/{zone}/healthchecks", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []any{map[string]any{"id": "x"}, map[string]any{"id": "y", "type": "TCP", "tcp_config": nil, "http_config": nil, "check_regions": nil}})
	})
	if list, err := c.HealthChecks(t.Context(), "z"); err != nil || len(list) != 2 {
		t.Errorf("HealthChecks = %+v, %v", list, err)
	}
	s.Handle("GET /zones/{zone}/healthchecks", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if list, err := c.HealthChecks(t.Context(), "z"); err != nil || len(list) != 0 {
		t.Errorf("null is %+v, %v", list, err)
	}
}

func health(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	app := show(t, zones.HealthChecks{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}, width, append([]nsgotest.Option{nsgotest.Size(width, 1500)}, options...)...)
	app.WaitFor("text:api-origin", 5*time.Second)
	return app
}

// TestHealthPage adds a check, changes it, and deletes it.
func TestHealthPage(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := health(t, s, 900)
	for _, text := range []string{"text:Unhealthy", "text:Paused", "text:tcp://192.0.2.24:22"} {
		app.WaitFor(text, 5*time.Second)
	}
	app.Press("id:add")
	app.WaitFor("id:check-form", 5*time.Second)
	if app.Enabled("id:check-form-submit") || app.Exists("id:check-status") {
		t.Fatal("an empty check can be saved, or has a status")
	}
	app.Type("id:check-name", "my server")
	app.WaitFor("text:/^Letters, digits/", 5*time.Second)
	app.Clear("id:check-name")
	app.Type("id:check-name", "my-server")
	app.Type("id:check-address", "origin。example.com")
	app.Type("id:check-codes", "30x")
	if app.Enabled("id:check-form-submit") {
		t.Fatal("30x passes for a status")
	}
	app.Clear("id:check-codes")
	app.Type("id:check-codes", "2XX")
	app.Press("id:region-WEU")
	app.Press("id:check-form-submit")
	app.WaitForGone("id:check-form", 5*time.Second)
	h := checkNamed(t, c, "my-server")
	if h.Address != "origin.example.com" || h.Type != zones.CheckHTTPS || h.HTTP.Host != "example.com" || !slices.Equal(h.HTTP.Codes, []string{"200", "2xx"}) || !slices.Equal(h.Regions, []string{"WEU"}) || h.Interval != 60 || h.Suspended {
		t.Fatalf("made %+v", h)
	}
	app.WaitFor("text:my-server", 5*time.Second)
	app.Press("text:my-server")
	app.WaitFor("id:check-status", 5*time.Second)
	app.Press("id:check-runs")
	app.Clear("id:check-interval")
	app.Type("id:check-interval", "１２０")
	app.Press("id:check-form-submit")
	app.WaitForGone("id:check-form", 5*time.Second)
	if h := checkNamed(t, c, "my-server"); !h.Suspended || h.Interval != 120 || !slices.Equal(h.HTTP.Codes, []string{"200", "2xx"}) {
		t.Fatalf("saved %+v", h)
	}
	app.WaitFor("text:my-server", 5*time.Second)
	app.Press("text:my-server")
	app.Press("id:check-delete")
	app.WaitFor("text:Delete my-server?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("text:my-server", 5*time.Second)
}

// TestHealthStale does not overwrite a change made elsewhere, and shows what Cloudflare refuses and why a server is unhealthy.
func TestHealthStale(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := health(t, s, 900)
	id := checkNamed(t, c, "api-origin").ID
	app.Press("text:api-origin")
	app.WaitFor("text:Response code mismatch error", 5*time.Second)
	if _, err := c.UpdateHealthCheck(t.Context(), cftest.ZoneID, id, func(h *zones.HealthCheck) error { h.Interval = 90; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Type("id:check-note", "!")
	app.Press("id:check-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	app.Press("id:check-form-cancel")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:check-form", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.Advance(time.Second)
	app.Press("text:api-origin")
	app.Clear("id:check-name")
	app.Type("id:check-name", "web-origin")
	app.Press("id:check-form-submit")
	app.WaitFor("text:/already exists/", 5*time.Second)
	if h := checkNamed(t, c, "api-origin"); h.Interval != 90 || h.ID != id {
		t.Errorf("the check is %+v", h)
	}
}

// TestHealthProtocol moves a check from the usual port of one protocol to that of the next, keeps any other port, and asks before it drops what was changed.
func TestHealthProtocol(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	if _, err := c.UpdateHealthCheck(t.Context(), cftest.ZoneID, checkNamed(t, c, "api-origin").ID, func(h *zones.HealthCheck) error { h.HTTP.AnyCertificate = true; return nil }); err != nil {
		t.Fatal(err)
	}
	app := health(t, s, 900)
	for _, untouched := range []string{"id:add", "text:api-origin", "text:bastion"} {
		app.Press(untouched)
		app.WaitFor("id:check-form", 5*time.Second)
		app.Press("id:check-form-cancel")
		app.WaitForGone("id:check-form", 5*time.Second)
	}
	app.Press("text:api-origin")
	app.WaitFor("id:check-form", 5*time.Second)
	app.Press("id:check-type")
	app.Press("role:option /^HTTP$/")
	app.Press("id:check-form-cancel")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	app.Press("id:check-form-submit")
	app.WaitForGone("id:check-form", 5*time.Second)
	if h := checkNamed(t, c, "api-origin"); h.Type != zones.CheckHTTP || h.Port != 80 || !h.HTTP.AnyCertificate {
		t.Errorf("the check asks at %s, port %d, with any certificate %v", h.Type, h.Port, h.HTTP.AnyCertificate)
	}
	app.Press("text:bastion")
	app.WaitFor("id:check-form", 5*time.Second)
	app.Press("id:check-type")
	app.Press("role:option HTTPS")
	app.Press("id:check-form-submit")
	app.WaitForGone("id:check-form", 5*time.Second)
	if h := checkNamed(t, c, "bastion"); h.Type != zones.CheckHTTPS || h.Port != 22 {
		t.Errorf("the check asks at %s, port %d", h.Type, h.Port)
	}
}

// TestHealthEmpty tells the free plan from a zone without checks, and a failure from both.
func TestHealthEmpty(t *testing.T) {
	s := cftest.Demo()
	view := zones.HealthChecks{Session: s.Session(), ZoneID: "9a7806061c88ada191ed06f989cc3dac", ZoneName: "acme-shop.example", Free: true}
	app := show(t, view, 900)
	app.WaitFor("text:Health checks need a paid plan", 5*time.Second)
	if app.Exists("id:add") {
		t.Error("the free plan can add a check")
	}
	view.Free = false
	app = show(t, view, 900)
	app.WaitFor("text:No health checks", 5*time.Second)
	s.Handle("GET /zones/{zone}/healthchecks", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = show(t, view, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
}

// TestHealthPhone has the list and the dialog within a phone's width, in both languages, every control with a name.
func TestHealthPhone(t *testing.T) {
	for locale, codes := range map[string]string{"en-US": "Expected status codes", "zh-CN": "预期状态码"} {
		app := health(t, cftest.Demo(), 360, nsgotest.Locale(locale))
		fits(t, app, "id:health", 360)
		app.Press("text:api-origin")
		app.WaitFor("id:check-form", 5*time.Second)
		app.Advance(time.Second)
		fits(t, app, "id:check-form", 360)
		for _, id := range []string{"check-runs", "check-name", "check-note", "check-type", "check-address", "check-port", "check-method", "check-path", "check-host", "check-body", "check-redirects", "check-any-certificate", "check-interval", "check-timeout", "check-retries", "check-fails", "check-successes"} {
			if app.Find("id:"+id).Props.Label == "" {
				t.Errorf("%s: %s has no name", locale, id)
			}
		}
		// The name of a field with tags is on the input inside it.
		if !app.Exists("id:check-codes >> label:" + codes) {
			t.Errorf("%s: check-codes has no name", locale)
		}
	}
}
