package notifications_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const base = "/accounts/{account}/alerting/v3/"

// named is the policy of that name.
func named(t *testing.T, c *notifications.Client, name string) notifications.Policy {
	t.Helper()
	list, err := c.Policies(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(p notifications.Policy) bool { return p.Name == name })
	if err != nil || i < 0 {
		t.Fatalf("no policy %q in %+v, %v", name, list, err)
	}
	return list[i]
}

func TestPolicies(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	ctx := t.Context()
	p := named(t, c, "Origin errors on example.com")
	if p.Type != "http_alert_origin_error" || !p.Enabled || !slices.Equal(p.Filters["zones"], []string{cftest.ZoneID}) || len(p.To.Emails) != 2 || len(p.To.PagerDuty) != 1 || p.To.Webhooks != nil {
		t.Errorf("policy = %+v", p)
	}
	id, err := c.Create(ctx, cftest.AccountID, notifications.Policy{Name: "Attacks", Type: "dos_attack_l7", Enabled: true, To: notifications.Recipients{Emails: []string{"ops@example.com"}}})
	if err != nil || id == "" {
		t.Fatalf("Create = %q, %v", id, err)
	}
	if p := named(t, c, "Attacks"); p.ID != id || p.Filters == nil || len(p.Filters) != 0 || p.To.Emails[0] != "ops@example.com" {
		t.Errorf("made %+v", p)
	}
	if err := c.Test(ctx, cftest.AccountID, id); err != nil {
		t.Error(err)
	}
	if p, err := c.Update(ctx, cftest.AccountID, id, func(p *notifications.Policy) error { p.Enabled = false; return nil }); err != nil || p.Enabled || named(t, c, "Attacks").Enabled {
		t.Errorf("Update = %+v, %v", p, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, id); err != nil {
		t.Error(err)
	}
	if err := c.Delete(ctx, cftest.AccountID, id); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	_, err = c.Create(ctx, cftest.AccountID, notifications.Policy{Name: "Errors", Type: "http_alert_origin_error"})
	if e, ok := session.AsAPIError(err); !ok || !strings.Contains(e.Error(), "Filters selection must be provided") {
		t.Errorf("a missing filter: %v", err)
	}
}

// TestUpdateKeeps sends back what Policy has no fields for: Cloudflare's own dashboard knows ways of sending that its API's reference does not.
func TestUpdateKeeps(t *testing.T) {
	s := cftest.Demo()
	var sent map[string]any
	s.Handle("GET "+base+"policies/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "p", "name": "P", "alert_type": "new", "enabled": true, "alert_interval": "30m", "filters": map[string]any{"brand_new": []string{"a"}, "zones": nil},
			"mechanisms": map[string]any{"email": []any{map[string]any{"id": "dana@example.com"}}, "connections": []any{map[string]any{"id": "c1", "channel": "#ops"}}, "pagerduty": nil}})
	})
	s.Handle("PUT "+base+"policies/{id}", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(map[string]any{"id": "p"})
	})
	c := notifications.NewClient(s.Session())
	p, err := c.Update(t.Context(), cftest.AccountID, "p", func(p *notifications.Policy) error {
		p.To.Emails = nil
		return nil
	})
	if err != nil || !slices.Equal(p.Others, []string{"connections"}) {
		t.Fatalf("Update = %+v, %v", p, err)
	}
	want := map[string]any{"name": "P", "description": "", "alert_type": "new", "enabled": true, "alert_interval": "30m", "filters": map[string]any{"brand_new": []any{"a"}}, "mechanisms": map[string]any{"connections": []any{map[string]any{"id": "c1", "channel": "#ops"}}}}
	got, _ := json.Marshal(sent)
	wanted, _ := json.Marshal(want)
	if string(got) != string(wanted) {
		t.Errorf("sent %s\nwant %s", got, wanted)
	}
	if _, err := c.Update(t.Context(), cftest.AccountID, "p", func(p *notifications.Policy) error { p.Filters = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if filters, there := sent["filters"].(map[string]any); !there || len(filters) != 0 {
		t.Errorf("the filters are taken away with %v", sent["filters"])
	}
	sent = nil
	stop := errors.New("stop")
	if _, err := c.Update(t.Context(), cftest.AccountID, "p", func(*notifications.Policy) error { return stop }); !errors.Is(err, stop) || sent != nil {
		t.Errorf("a refused change sent %v, %v", sent, err)
	}
}

func TestTypes(t *testing.T) {
	c := notifications.NewClient(cftest.Demo().Session())
	list, err := c.Types(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(a notifications.AlertType) bool { return a.ID == "http_alert_origin_error" })
	if err != nil || i < 0 || list[0].Group != "Billing" {
		t.Fatalf("Types = %+v, %v", list, err)
	}
	got := list[i]
	if got.Name != "Origin Error Rate Alert" || got.Group != "Origin Monitoring" || len(got.Filters) != 2 {
		t.Fatalf("type = %+v", got)
	}
	if z := got.Filters[0]; z.Key != notifications.FilterZones || z.Min != 1 || z.Max != 0 || z.Values != nil {
		t.Errorf("zones = %+v", z)
	}
	if s := got.Filters[1]; s.Min != 0 || s.Max != 1 || len(s.Values) != 3 || s.Values[0].ID != "99.7" {
		t.Errorf("slo = %+v", s)
	}
}

// TestEligible reads both forms the API's reference gives.
func TestEligible(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	for _, body := range []any{
		map[string]any{"Email": map[string]any{"type": "email", "eligible": true, "ready": true}, "PagerDuty": map[string]any{"type": "pagerduty", "eligible": false}},
		map[string]any{"All": []any{map[string]any{"type": "email", "eligible": true}, map[string]any{"type": "pagerduty", "eligible": false}}, "None": nil},
	} {
		s.Handle("GET "+base+"destinations/eligible", func(*cftest.Request) cftest.Response { return cftest.Result(body) })
		may, err := c.Eligible(t.Context(), cftest.AccountID)
		if pager, known := may[notifications.ByPagerDuty]; err != nil || !may[notifications.ByEmail] || pager || !known || len(may) != 2 {
			t.Errorf("Eligible = %v, %v", may, err)
		}
	}
}

func TestWebhooks(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	ctx := t.Context()
	list, err := c.Webhooks(ctx, cftest.AccountID)
	if err != nil || len(list) != 2 || list[0].Name != "Ops chat" || list[0].Kind != "slack" || list[0].Failing() || !list[1].Failing() {
		t.Fatalf("Webhooks = %+v, %v", list, err)
	}
	var secret any
	s.Handle("POST "+base+"destinations/webhooks", func(r *cftest.Request) cftest.Response {
		var in map[string]any
		r.Decode(&in)
		secret = in["secret"]
		return cftest.Result(map[string]any{"id": "w"})
	})
	if id, err := c.AddWebhook(ctx, cftest.AccountID, "New", "https://example.com/alerts", ""); err != nil || id != "w" || secret != nil {
		t.Errorf("AddWebhook = %q, %v with the secret %v", id, err, secret)
	}
	if _, err := c.AddWebhook(ctx, cftest.AccountID, "New", "https://example.com/alerts", "s3cret"); err != nil || secret != "s3cret" {
		t.Errorf("AddWebhook sent the secret %v, %v", secret, err)
	}
	if err := c.RenameWebhook(ctx, cftest.AccountID, list[0].ID, "Chat"); err != nil {
		t.Error(err)
	}
	if err := c.DeleteWebhook(ctx, cftest.AccountID, list[1].ID); err != nil {
		t.Error(err)
	}
	if list, err = c.Webhooks(ctx, cftest.AccountID); err != nil || len(list) != 1 || list[0].Name != "Chat" {
		t.Errorf("Webhooks = %+v, %v", list, err)
	}
	if _, err := notifications.NewClient(cftest.Demo().Session()).AddWebhook(ctx, cftest.AccountID, "New", "https://nowhere.invalid/x", ""); err == nil || !strings.Contains(err.Error(), "Webhook test failed") {
		t.Errorf("an address that does not answer: %v", err)
	}
}

func TestPagerDuty(t *testing.T) {
	c := notifications.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	if list, err := c.PagerDuty(ctx, cftest.AccountID); err != nil || len(list) != 1 || list[0].Name != "Website on call" {
		t.Fatalf("PagerDuty = %+v, %v", list, err)
	}
	if err := c.DisconnectPagerDuty(ctx, cftest.AccountID); err != nil {
		t.Fatal(err)
	}
	if list, err := c.PagerDuty(ctx, cftest.AccountID); err != nil || len(list) != 0 {
		t.Errorf("PagerDuty = %+v, %v", list, err)
	}
	if p := named(t, c, "Origin errors on example.com"); p.To.PagerDuty != nil || len(p.To.Emails) != 2 {
		t.Errorf("it still tells %+v", p.To)
	}
}

func TestHistory(t *testing.T) {
	s := cftest.Demo()
	c := notifications.NewClient(s.Session())
	now := time.Now()
	month := now.AddDate(0, 0, -30)
	first, more, err := c.History(t.Context(), cftest.AccountID, month, now, 1)
	if err != nil || !more || len(first) != notifications.HistoryPage {
		t.Fatalf("History = %d, %v, %v", len(first), more, err)
	}
	if r := first[0]; r.Mechanism != notifications.ByEmail || r.Target != "ops@example.com" || r.Type != "http_alert_origin_error" || !strings.Contains(r.Body, "\n  \"account_id\"") || r.Sent.IsZero() {
		t.Errorf("record = %+v", r)
	}
	rest, more, err := c.History(t.Context(), cftest.AccountID, month, now, 2)
	if err != nil || more || len(rest) == 0 || rest[0].ID == first[0].ID {
		t.Errorf("the second page = %d, %v, %v", len(rest), more, err)
	}
	if day, _, err := c.History(t.Context(), cftest.AccountID, now.AddDate(0, 0, -1), now, 1); err != nil || len(day) != 4 {
		t.Errorf("the last day = %d, %v", len(day), err)
	}
	// The API's reference shows an object where it says string.
	s.Handle("GET "+base+"history", func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"id": "a", "alert_body": map[string]any{"data": 1}}, map[string]any{"id": "b", "alert_body": nil}, map[string]any{"id": "c", "alert_body": "{no JSON"}})
	})
	list, _, err := c.History(t.Context(), cftest.AccountID, month, now, 1)
	if err != nil || len(list) != 3 || list[0].Body != "{\n  \"data\": 1\n}" || list[1].Body != "" || list[2].Body != "{no JSON" {
		t.Errorf("History = %+v, %v", list, err)
	}
}

func TestChoices(t *testing.T) {
	c := notifications.NewClient(cftest.Demo().Session())
	for key, name := range map[string]string{notifications.FilterZones: "example.com", notifications.FilterTunnels: "office-gateway", notifications.FilterTokens: "ci-deploy", notifications.FilterProjects: "acme-docs"} {
		list, err := c.Choices(t.Context(), cftest.AccountID, key)
		if i := slices.IndexFunc(list, func(o notifications.Choice) bool { return o.Name == name }); err != nil || i < 0 || list[i].ID == "" || list[i].ID == name || !notifications.Listed(key) {
			t.Errorf("Choices(%s) = %+v, %v", key, list, err)
		}
	}
	if notifications.Listed("event") {
		t.Error("Listed(event) holds")
	}
}

// TestLostAnswer sends no change twice whose answer does not say whether the first worked.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	s.Handle("POST "+base+"policies", lost)
	s.Handle("POST "+base+"policies/{id}/test", lost)
	s.Handle("POST "+base+"destinations/webhooks", lost)
	c := notifications.NewClient(s.Session())
	for name, do := range map[string]func() error{
		"Create": func() error { _, err := c.Create(t.Context(), cftest.AccountID, notifications.Policy{}); return err },
		"Test":   func() error { return c.Test(t.Context(), cftest.AccountID, "p") },
		"AddWebhook": func() error {
			_, err := c.AddWebhook(t.Context(), cftest.AccountID, "a", "https://example.com", "")
			return err
		},
	} {
		asked = 0
		if err := do(); err == nil || asked != 1 {
			t.Errorf("%s sent %d requests, %v", name, asked, err)
		}
	}
}
