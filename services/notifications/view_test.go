package notifications_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/alerting"
	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications"
)

func TestMain(m *testing.M) {
	// Without an app's catalog the environment's language is not used.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func start(t *testing.T, s *cftest.Server, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return notifications.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(width, 760), nsgotest.Environment(env))
}

func desktop(t *testing.T, s *cftest.Server) *nsgotest.App {
	t.Helper()
	app := start(t, s, 900, core.Environment{})
	app.WaitFor("text:Certificates", wait)
	return app
}

// press waits for each selector to be pressable, and presses it.
func press(app *nsgotest.App, selectors ...string) {
	for _, s := range selectors {
		app.WaitUntil(wait, func() bool { return len(app.Query(s)) == 1 && app.Enabled(s) })
		app.Press(s)
	}
}

// choose opens the form of a new notification about what is called name.
func choose(app *nsgotest.App, name string) {
	press(app, "id:add", "text:"+name)
	app.WaitFor("id:policy-form", wait)
	app.WaitForGone("id:types", wait)
}

// TestCreate adds a notification with filters of each kind: one that takes the account's websites, and one of a few levels.
func TestCreate(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	choose(app, "Origin Error Rate Alert")
	app.Type("id:form-name", "Errors")
	app.Type("id:form-emails", "dana@example.com")
	if app.Enabled("id:form-save") {
		t.Fatal("it can be saved without the website it needs")
	}
	app.Type("id:filter-zones >> role:combobox", "exam")
	press(app, `text:"example.com"`)
	app.WaitFor("label:Remove example.com", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	press(app, "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	app.WaitFor("text:Errors", wait)
	if app.Exists("id:types") {
		t.Error("the choice of what about is still there")
	}
	p := named(t, notifications.NewClient(s.Session()), "Errors")
	if !p.Enabled || p.Type != "http_alert_origin_error" || !slices.Equal(p.Filters["zones"], []string{cftest.ZoneID}) || p.Filters["slo"] != nil || !slices.Equal(p.To.Emails, []string{"dana@example.com"}) {
		t.Errorf("made %+v", p)
	}
}

// TestCreateChoices adds one with a choice, a number, a webhook and a PagerDuty service.
func TestCreateChoices(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	choose(app, "Usage Based Billing")
	app.Type("id:form-name", "R2 usage")
	press(app, "id:filter-product", "text:R2 Storage")
	app.Type("id:filter-limit", " 500 ")
	if app.Enabled("id:form-save") {
		t.Fatal("it can be saved with nobody to tell")
	}
	press(app, "id:form-webhook >> text:Ops chat", "text:Website on call")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	press(app, "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	p := named(t, notifications.NewClient(s.Session()), "R2 usage")
	if !slices.Equal(p.Filters["product"], []string{"r2_storage"}) || !slices.Equal(p.Filters["limit"], []string{"500"}) || len(p.To.Webhooks) != 1 || len(p.To.PagerDuty) != 1 || p.To.Emails != nil {
		t.Errorf("made %+v", p)
	}
}

// TestWideInput takes a number and commas as a Chinese or Japanese input method writes them.
func TestWideInput(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	choose(app, "Usage Based Billing")
	app.Type("id:form-name", "R2 usage")
	press(app, "id:filter-product", "text:R2 Storage")
	app.Type("id:filter-limit", "５００")
	app.Type("id:form-emails", "dana@example.com，ops@example.com； ｌｅｅ@example.net、,")
	app.WaitFor("label:Remove lee@example.net", wait)
	press(app, "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	p := named(t, notifications.NewClient(s.Session()), "R2 usage")
	if !slices.Equal(p.Filters["limit"], []string{"500"}) || !slices.Equal(p.To.Emails, []string{"dana@example.com", "ops@example.com", "lee@example.net"}) {
		t.Errorf("made %+v", p)
	}
}

// TestOrder takes filters and recipients in another order for the same ones: neither ticking one again nor Cloudflare's order is a change.
func TestOrder(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	app := desktop(t, s)
	press(app, "text:Major incidents")
	app.WaitFor("id:form-webhook >> text:Ops chat", wait)
	press(app, "id:form-webhook >> text:Ops chat", "id:filter-incident_impact >> text:Major", "id:form-webhook >> text:Ops chat", "id:filter-incident_impact >> text:Major")
	if app.Enabled("id:form-save") {
		t.Error("it can be saved without a change")
	}
	id := named(t, c, "Major incidents").ID
	if _, err := c.Update(t.Context(), cftest.AccountID, id, func(p *notifications.Policy) error {
		slices.Reverse(p.To.Webhooks)
		slices.Reverse(p.Filters["incident_impact"])
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	press(app, "id:form-webhook >> text:Status page", "id:filter-incident_impact >> text:Minor", "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if p := named(t, c, "Major incidents"); len(p.To.Webhooks) != 1 || len(p.Filters["incident_impact"]) != 3 {
		t.Errorf("it is %+v", p)
	}
}

// TestFilterWords has a Chinese name for each filter of the API's.
func TestFilterWords(t *testing.T) {
	s := cftest.Demo()
	var keys []string
	var filters []any
	for f := range reflect.TypeFor[alerting.PolicyFilter]().Fields() {
		if key := f.Tag.Get("json"); key != "-" {
			keys = append(keys, key)
			filters = append(filters, map[string]any{"Key": key, "Range": "0-n"})
		}
	}
	s.Handle("GET "+base+"available_alerts", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"All": []any{map[string]any{"type": "all", "display_name": "Everything", "filter_options": filters}}})
	})
	app := start(t, s, 900, core.Environment{Locale: "zh-Hans"})
	press(app, "id:add", "text:Everything")
	for _, key := range keys {
		app.WaitFor("id:filter-"+key, wait)
		if plain := strings.ReplaceAll(key[1:], "_", " "); app.Exists("text:/^." + plain + "（可选）/") {
			t.Errorf("%s has no name in Chinese", key)
		}
	}
	if len(keys) < 40 {
		t.Errorf("the SDK has %d filters", len(keys))
	}
}

func TestSearchTypes(t *testing.T) {
	app := desktop(t, cftest.Demo())
	press(app, "id:add")
	app.WaitFor("text:Tunnel Health Alert", wait)
	app.Type("id:types >> id:search", "ddos")
	app.WaitForGone("text:Tunnel Health Alert", wait)
	app.WaitFor("text:HTTP DDoS Attack Alert", wait)
	app.Type("id:types >> id:search", "zz")
	app.WaitFor("id:no-match", wait)
}

// TestEdit changes a notification while another change of it is made elsewhere, which stays.
func TestEdit(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	app := desktop(t, s)
	press(app, "text:Major incidents")
	app.WaitFor("id:filter-incident_impact >> nth=0", wait)
	app.WaitFor("text:Status page", wait)
	id := named(t, c, "Major incidents").ID
	if _, err := c.Update(t.Context(), cftest.AccountID, id, func(p *notifications.Policy) error { p.Description = "From elsewhere"; return nil }); err != nil {
		t.Fatal(err)
	}
	if app.Enabled("id:form-save") {
		t.Error("it can be saved without a change")
	}
	press(app, "id:form-webhook >> text:Status page", "id:filter-incident_impact >> text:Minor")
	press(app, "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	p := named(t, c, "Major incidents")
	if p.Description != "From elsewhere" || len(p.To.Webhooks) != 1 || p.Enabled || !slices.Equal(p.Filters["incident_impact"], []string{"INCIDENT_IMPACT_MAJOR", "INCIDENT_IMPACT_CRITICAL", "INCIDENT_IMPACT_MINOR"}) {
		t.Errorf("it is %+v", p)
	}
}

// TestEditConflict keeps the form and what was typed when the same field was changed elsewhere.
func TestEditConflict(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	app := desktop(t, s)
	press(app, "text:Certificates")
	app.WaitFor("id:form-name", wait)
	if _, err := c.Update(t.Context(), cftest.AccountID, named(t, c, "Certificates").ID, func(p *notifications.Policy) error { p.Name = "Theirs"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Type("id:form-name", " mine")
	press(app, "id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	named(t, c, "Theirs")
	app.Key("Escape")
	press(app, "id:confirm-action")
	app.WaitForGone("id:policy-form", wait)
}

// TestRefused shows Cloudflare's own words over the fields.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	choose(app, "HTTP DDoS Attack Alert")
	app.Type("id:form-name", "Attacks")
	app.Type("id:form-emails", "ops@example,ops@example.com,")
	app.WaitFor("text:/ops@example is not an email address/", wait)
	press(app, "label:Remove ops@example")
	app.WaitForGone("id:bad-email", wait)
	s.Handle("POST "+base+"policies", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 17000, "Your plan does not include this notification.")
	})
	press(app, "id:form-save")
	app.WaitFor("text:/Your plan does not include this notification/", wait)
	if app.Find("id:form-name").Text != "Attacks" {
		t.Error("what was typed is gone")
	}
}

func TestSwitch(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	app := desktop(t, s)
	press(app, "label:Turn on Certificates")
	app.WaitUntil(wait, func() bool { return !named(t, c, "Certificates").Enabled && app.Enabled("label:Turn on Certificates") })
	row := "id:policy-" + named(t, c, "Certificates").ID
	if label := app.Find(row).Props.Label; !strings.Contains(label, "Off") || !strings.Contains(label, "dana@example.com") {
		t.Errorf("the row reads %q", label)
	}
	app.AccessibilityAction(row, "Turn on")
	app.WaitUntil(wait, func() bool { return named(t, c, "Certificates").Enabled })
	s.Handle("PUT "+base+"policies/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 17000, "Not on this plan")
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("label:Turn on Certificates") })
	press(app, "label:Turn on Certificates")
	app.WaitFor("text:/Not on this plan/", wait)
}

func TestDeleteAndTest(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	press(app, "text:Certificates", "id:form-test")
	app.WaitFor("text:Test sent", wait)
	if !slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, "POST ") && strings.HasSuffix(r, "/test") }) {
		t.Errorf("no test among %v", s.Requests())
	}
	app.Type("id:form-name", "!")
	if app.Enabled("id:form-test") {
		t.Error("a test can be sent of what is not saved")
	}
	press(app, "id:form-delete", "id:confirm-action")
	app.WaitForGone("id:policy-form", wait)
	app.WaitForGone("text:Certificates", wait)
}

// TestUnknownType edits a notification of a type the account may use no more: its filters show, and stay.
func TestUnknownType(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+base+"available_alerts", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"Empty": nil}) })
	c := notifications.NewClient(s.Session())
	app := desktop(t, s)
	press(app, "text:Tunnel down")
	app.WaitFor("text:Tunnel health event", wait)
	app.WaitFor("id:other-filter >> text:TUNNEL_STATUS_TYPE_DOWN", wait)
	app.Type("id:form-description", "Office")
	press(app, "id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if p := named(t, c, "Tunnel down"); p.Description != "Office" || !slices.Equal(p.Filters["new_status"], []string{"TUNNEL_STATUS_TYPE_DOWN"}) {
		t.Errorf("it is %+v", p)
	}
}

// TestUnreadList takes the IDs of tunnels where the session may not list them, and brings the list once it may.
func TestUnreadList(t *testing.T) {
	s := cftest.Demo()
	tunnels, err := notifications.NewClient(s.Session()).Choices(t.Context(), cftest.AccountID, notifications.FilterTunnels)
	if err != nil {
		t.Fatal(err)
	}
	may := false
	s.Handle("GET /accounts/{account}/cfd_tunnel", func(r *cftest.Request) cftest.Response {
		if !may {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Page(r, []any{map[string]any{"id": tunnels[0].ID, "name": "allowed-now"}})
	})
	app := desktop(t, s)
	press(app, "text:Tunnel down")
	app.WaitFor("id:trouble", wait)
	app.Type("id:filter-tunnel_id", tunnels[0].ID+",")
	app.WaitFor("label:Remove "+tunnels[0].ID, wait)
	app.PostTest(func() { may = true })
	press(app, "id:try-again")
	app.WaitFor("label:Remove allowed-now", wait)
}

func TestWebhookForms(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	press(app, "id:tab-webhooks")
	app.WaitFor("text:Failing", wait)
	press(app, "id:add")
	app.Type("id:webhook-name", "Relay")
	app.Type("id:webhook-address", "nowhere.invalid")
	app.WaitFor("text:/A web address/", wait)
	app.Clear("id:webhook-address")
	app.Type("id:webhook-address", "https://nowhere.invalid/x")
	app.Type("id:webhook-secret", "s3cret")
	press(app, "id:webhook-form-submit")
	app.WaitFor("text:/Webhook test failed with status code 400/", wait)
	app.Clear("id:webhook-address")
	app.Type("id:webhook-address", "https://pager.example.com/x")
	press(app, "id:webhook-form-submit")
	app.WaitForGone("id:webhook-form", wait)
	app.WaitFor("text:https://pager.example.com/...", wait)
	press(app, "id:add")
	if text := app.Find("id:webhook-secret").Text; text != "" {
		t.Errorf("the dialog still has the secret, %q", text)
	}
	press(app, "id:webhook-form-cancel")
	app.WaitForGone("id:webhook-form", wait)

	press(app, "text:Relay")
	app.Type("id:webhook-rename", " 2")
	press(app, "id:webhook-info-submit")
	app.WaitForGone("id:webhook-info", wait)
	press(app, "text:Relay 2", "id:webhook-delete", "id:confirm-action")
	app.WaitForGone("text:Relay 2", wait)
}

func TestDisconnectPagerDuty(t *testing.T) {
	app := desktop(t, cftest.Demo())
	press(app, "id:tab-pagerduty")
	app.WaitFor("text:Website on call", wait)
	press(app, "id:disconnect", "id:confirm-action")
	app.WaitFor("id:no-pagerduty", wait)
	app.WaitForGone("id:disconnect", wait)
	press(app, "id:connect")
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != "https://dash.cloudflare.com/"+cftest.AccountID+"/notifications" {
		t.Errorf("opened %v", app.OpenedURLs)
	}
}

// TestPlan says in Cloudflare's words what a plan without PagerDuty lacks.
func TestPlan(t *testing.T) {
	s := cftest.Demo()
	noPagerDuty(s)
	app := desktop(t, s)
	press(app, "id:tab-pagerduty")
	app.WaitFor("text:/at least one zone on a Business or Enterprise plan/", wait)
	if app.Exists("id:connect") {
		t.Error("it can be connected")
	}
}

func noPagerDuty(s *cftest.Server) {
	s.Handle("GET "+base+"destinations/pagerduty", func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	s.Handle("GET "+base+"destinations/eligible", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"PagerDuty": []any{map[string]any{"type": "pagerduty", "eligible": false, "ready": false}}})
	})
}

// TestHistoryPages reads the pages after the first as the list comes to its end, and after one of them failed.
func TestHistoryPages(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	press(app, "id:tab-history")
	app.WaitFor("id:record >> text:ops@example.com", wait)
	fail := true
	pages := 0
	s.Handle("GET "+base+"history", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("page") == "2" {
			pages++
			if fail {
				return cftest.Refuse(http.StatusInternalServerError, 1000, "Out of order")
			}
			return cftest.Result([]any{map[string]any{"id": "last", "name": "The oldest", "alert_type": "x", "mechanism": "m", "mechanism_type": "email", "sent": time.Now().AddDate(0, 0, -29)}})
		}
		list := make([]any, notifications.HistoryPage)
		for i := range list {
			list[i] = map[string]any{"id": "r" + strings.Repeat("x", i), "name": "One", "alert_type": "x", "mechanism": "m", "mechanism_type": "email", "sent": time.Now().Add(-time.Duration(i) * time.Hour)}
		}
		return cftest.Result(list)
	})
	press(app, "id:period", "text:Last 30 days")
	app.WaitUntil(wait, func() bool { return len(app.Query("id:record >> text:One")) > 0 })
	app.Scroll("id:record", 20000)
	app.WaitFor("text:/Out of order/", wait)
	app.PostTest(func() { fail = false })
	press(app, "id:try-again")
	app.WaitForGone("id:trouble", wait)
	// The list stands at its end until the row comes under it.
	app.WaitUntil(wait, func() bool { return len(app.QueryMounted("text:The oldest")) == 1 })
	app.Scroll("id:record", 20000)
	app.WaitFor("text:The oldest", wait)
	if pages != 2 {
		t.Errorf("the second page was asked for %d times", pages)
	}
}

func TestRecord(t *testing.T) {
	app := desktop(t, cftest.Demo())
	press(app, "id:tab-history")
	app.WaitFor("id:record >> text:ops@example.com", wait)
	app.WaitFor("id:record >> text:Website on call", wait)
	app.Press("id:record >> text:ops@example.com")
	app.WaitFor("id:record-body", wait)
	if body := app.Find("id:record-body").Text; !strings.Contains(body, "4.1% of requests") {
		t.Errorf("the body is %q", body)
	}
	app.Key("Escape")
	app.WaitForGone("id:record-page", wait)
}

func TestEmpty(t *testing.T) {
	s := cftest.Demo()
	none := func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) }
	for _, path := range []string{"policies", "destinations/webhooks", "history"} {
		s.Handle("GET "+base+path, none)
	}
	app := start(t, s, 360, core.Environment{})
	app.WaitFor("id:empty", wait)
	press(app, "id:tab-webhooks")
	app.WaitFor("id:no-webhooks", wait)
	press(app, "id:tab-history")
	app.WaitFor("id:no-history", wait)
}

// look walks through the pages, saving each.
func look(t *testing.T, app *nsgotest.App, prefix string) {
	shot := func(name string) {
		app.Advance(time.Second)
		app.WaitForGone("id:loading", wait)
		app.Screenshot(prefix + name)
	}
	back := func(page string) {
		app.Key("Escape")
		app.WaitForGone("id:"+page, wait)
	}
	app.WaitFor("text:Certificates", wait)
	shot("list")
	press(app, "id:add")
	app.WaitFor("text:Universal SSL Alert", wait)
	shot("types")
	press(app, "text:Origin Error Rate Alert")
	app.WaitFor("id:filter-zones", wait)
	app.WaitForGone("id:types", wait)
	shot("new")
	back("policy-form")
	back("types")
	press(app, "text:Major incidents")
	app.WaitFor("id:filter-incident_impact >> nth=0", wait)
	app.WaitFor("text:Status page", wait)
	shot("form")
	back("policy-form")
	press(app, "id:tab-webhooks")
	app.WaitFor("text:Ops chat", wait)
	shot("webhooks")
	press(app, "id:add")
	app.WaitFor("id:webhook-form", wait)
	shot("webhook-new")
	press(app, "id:webhook-form-cancel")
	app.WaitForGone("id:webhook-form", wait)
	press(app, "text:Status page")
	app.WaitFor("id:webhook-info", wait)
	shot("webhook")
	press(app, "id:webhook-info-cancel")
	app.WaitForGone("id:webhook-info", wait)
	press(app, "id:tab-pagerduty")
	app.WaitFor("text:Website on call", wait)
	shot("pagerduty")
	press(app, "id:tab-history")
	app.WaitFor("id:record >> text:ops@example.com", wait)
	shot("history")
	app.Press("id:record >> text:ops@example.com")
	app.WaitFor("id:record-body", wait)
	shot("record")
}

func TestLook(t *testing.T) {
	for _, c := range []struct {
		prefix string
		width  core.Points
		env    core.Environment
	}{{"", 900, core.Environment{}}, {"phone-", 360, core.Environment{}}, {"dark-", 900, core.Environment{Dark: true}}, {"zh-", 900, core.Environment{Locale: "zh-Hans"}}, {"zh-phone-", 360, core.Environment{Locale: "zh-Hans"}}} {
		t.Run(c.prefix+"all", func(t *testing.T) { look(t, start(t, cftest.Demo(), c.width, c.env), c.prefix) })
	}
	s := cftest.Demo()
	noPagerDuty(s)
	app := start(t, s, 360, core.Environment{})
	press(app, "id:tab-pagerduty")
	app.WaitFor("id:pagerduty-plan", wait)
	app.Advance(time.Second)
	app.Screenshot("phone-plan")
}

// TestPhone keeps every control of the form inside a phone's width.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360, core.Environment{})
	press(app, "text:Major incidents")
	app.WaitFor("text:Status page", wait)
	app.WaitFor("id:filter-affected_components", wait)
	app.Advance(time.Second)
	for _, id := range []string{"form-save", "form-delete", "form-test", "form-name", "filter-affected_components", "form-emails"} {
		if f := app.Find("id:" + id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s stands at %v, past a window 360 points wide", id, f)
		}
	}
	for _, label := range []string{"Send a test", "Delete", "Email addresses"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %q", label)
		}
	}
}
