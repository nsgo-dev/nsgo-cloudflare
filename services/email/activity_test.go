package email_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// graphQL answers a query with what the zone has.
func graphQL(zones ...any) cftest.Response {
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": zones}}, "errors": nil})
	return cftest.Raw("application/json", body)
}

// refusedAnalytics is how Cloudflare turns down a token that may not read analytics.
func refusedAnalytics(*cftest.Request) cftest.Response {
	return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account","path":null,"extensions":{"code":"authz"}}]}`))
}

func TestVolume(t *testing.T) {
	c, ctx := email.NewClient(cftest.Demo().Session()), t.Context()
	before := 0.0
	for p, n := range map[email.Period]int{email.Last24Hours: 24, email.Last7Days: 7, email.Last30Days: 30} {
		v, err := c.Volume(ctx, cftest.ZoneID, p)
		if err != nil || len(v.Times) != n || v.Period != p || len(v.Counts) < 3 || v.Counts[0].Status != "forwarded" {
			t.Fatalf("Volume(%d) = %+v, %v", p, v, err)
		}
		for _, c := range v.Counts {
			sum := 0.0
			for _, n := range c.Values {
				sum += n
			}
			if len(c.Values) != n || sum != c.Total || sum == 0 {
				t.Errorf("%s has %v, in all %v", c.Status, c.Values, c.Total)
			}
		}
	}
	for _, p := range []email.Period{email.Last24Hours, email.Last7Days, email.Last30Days} {
		v, err := c.Volume(ctx, cftest.ZoneID, p)
		all := v.Sum(email.OutcomeForwarded, email.OutcomeHandled, email.OutcomeDropped, email.OutcomeRejected, email.OutcomeDeliveryFailed)
		if err != nil || all.Total <= before || v.Sum(email.OutcomeOther).Total != 0 {
			t.Fatalf("period %d has %v messages after %v, %v", p, all.Total, before, err)
		}
		before = all.Total
	}
	if v, err := c.Volume(ctx, "0123456789abcdef0123456789abcdef", email.Last7Days); err != nil || len(v.Counts) != 0 || v.Sum(email.OutcomeForwarded).Total != 0 {
		t.Fatalf("a zone without mail has %+v, %v", v, err)
	}
}

// TestVolumeAnswers reads what Cloudflare may answer: words this package does not know, nothing at all, and no such zone.
func TestVolumeAnswers(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	hour := time.Now().UTC().Truncate(time.Hour).Format(time.RFC3339)
	group := func(at, status string, n int) map[string]any {
		return map[string]any{"count": n, "dimensions": map[string]any{"time": at, "status": status}}
	}
	answer := graphQL(map[string]any{"groups": []any{group(hour, "Delivery Failed", 2), group(hour, "greylisted", 5), group(hour, "deliveryFailed", 1), group("2020-01-01T00:00:00Z", "forwarded", 9)}})
	s.HandleGraphQL("emailRoutingAdaptiveGroups", func(*cftest.Request) cftest.Response { return answer })
	v, err := c.Volume(t.Context(), cftest.ZoneID, email.Last24Hours)
	if err != nil || v.Sum(email.OutcomeDeliveryFailed).Total != 3 || v.Sum(email.OutcomeOther).Total != 5 || v.Sum(email.OutcomeForwarded).Total != 0 || v.Counts[0].Status != "greylisted" || v.Counts[0].Values[23] != 5 {
		t.Fatalf("Volume = %+v, %v", v, err)
	}
	answer = graphQL(map[string]any{"groups": nil})
	if v, err := c.Volume(t.Context(), cftest.ZoneID, email.Last24Hours); err != nil || len(v.Counts) != 0 || len(v.Times) != 24 {
		t.Fatalf("no groups are %+v, %v", v, err)
	}
	answer = graphQL()
	if _, err := c.Volume(t.Context(), cftest.ZoneID, email.Last24Hours); err == nil {
		t.Fatal("no zone reads as no mail")
	}
	answer = graphQL(map[string]any{"groups": []any{map[string]any{"count": 1, "dimensions": nil}}})
	if _, err := c.Volume(t.Context(), cftest.ZoneID, email.Last24Hours); err == nil {
		t.Fatal("a group without a time counts")
	}
}

// everyMessage pages through what q finds.
func everyMessage(t *testing.T, c *email.Client, q email.MessageQuery) (all []email.Message) {
	t.Helper()
	seen := map[string]bool{}
	for range 100 {
		next := q.Older(all)
		list, err := c.Messages(t.Context(), cftest.ZoneID, next)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			if !seen[m.Key()] {
				seen[m.Key()] = true
				all = append(all, m)
			}
		}
		if len(list) < max(next.Limit, email.MessageLimit) {
			return all
		}
	}
	t.Fatal("the messages do not end")
	return nil
}

func TestMessages(t *testing.T) {
	c := email.NewClient(cftest.Demo().Session())
	q := email.MessageQuery{Since: time.Now().AddDate(0, 0, -7), Until: time.Now()}
	first, err := c.Messages(t.Context(), cftest.ZoneID, q)
	if err != nil || len(first) != email.MessageLimit {
		t.Fatalf("%d messages, %v", len(first), err)
	}
	if m := first[0]; m.From == "" || m.To == "" || m.Subject == "" || m.ID == "" || m.SPF == "" || m.Time.IsZero() {
		t.Fatalf("the first is %+v", m)
	}
	all := everyMessage(t, c, q)
	if len(all) < 150 || !slices.IsSortedFunc(all, func(a, b email.Message) int { return b.Time.Compare(a.Time) }) {
		t.Fatalf("%d messages in a week", len(all))
	}
	q.Status = "rejected"
	some := everyMessage(t, c, q)
	if len(some) == 0 || len(some) >= len(all) || slices.ContainsFunc(some, func(m email.Message) bool {
		return email.OutcomeOf(m.Status) != email.OutcomeRejected || m.Reason == ""
	}) {
		t.Fatalf("%d of %d were rejected", len(some), len(all))
	}
}

// TestCrowdedSecond pages through more messages of one second than an answer has.
func TestCrowdedSecond(t *testing.T) {
	s := cftest.Demo()
	now := time.Now().UTC().Truncate(time.Second)
	var all []map[string]any
	for i := range 180 {
		at := now.Add(-time.Duration(i) * time.Second / 150)
		if i >= 170 {
			at = at.Add(-time.Hour)
		}
		all = append(all, map[string]any{"datetime": at, "from": "a@example.net", "to": "b@example.com", "messageId": fmt.Sprint(i), "status": "forwarded"})
	}
	s.HandleGraphQL("emailRoutingAdaptive(limit", func(r *cftest.Request) cftest.Response {
		var in struct {
			Query     string
			Variables struct{ Until time.Time }
		}
		r.Decode(&in)
		limit := 0
		_, _ = fmt.Sscanf(in.Query[strings.Index(in.Query, "(limit: "):], "(limit: %d", &limit)
		found := []map[string]any{}
		for _, m := range all {
			if !m["datetime"].(time.Time).After(in.Variables.Until) && len(found) < limit {
				found = append(found, m)
			}
		}
		return graphQL(map[string]any{"messages": found})
	})
	if got := everyMessage(t, email.NewClient(s.Session()), email.MessageQuery{Since: now.AddDate(0, 0, -1), Until: now}); len(got) != 180 {
		t.Fatalf("%d messages of 180", len(got))
	}
}

func TestMessagesAnswers(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	q := email.MessageQuery{Since: time.Now().AddDate(0, 0, -7), Until: time.Now()}
	s.HandleGraphQL("emailRoutingAdaptive(limit", func(*cftest.Request) cftest.Response {
		return graphQL(map[string]any{"messages": []any{map[string]any{"datetime": time.Now(), "from": nil, "to": nil, "subject": nil, "status": nil, "ruleMatched": nil, "isSpam": nil}}})
	})
	if list, err := c.Messages(t.Context(), cftest.ZoneID, q); err != nil || len(list) != 1 {
		t.Fatalf("Messages = %+v, %v", list, err)
	}
	s.HandleGraphQL("emailRoutingAdaptive", refusedAnalytics)
	if _, err := c.Messages(t.Context(), cftest.ZoneID, q); session.KindOf(err) != session.KindForbidden {
		t.Fatalf("a refusal is %v", err)
	}
}

func TestActivity(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	if slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasSuffix(r, "/graphql") }) {
		t.Fatal("the activity loads before its tab opens")
	}
	app.Press("id:tab-activity")
	app.WaitFor("id:messages", wait)
	app.WaitFor("id:chart", wait)
	label := func(id string) string { return app.Find("id:" + id).Props.Label }
	day := label("metric-passed")
	if !strings.HasPrefix(day, "Forwarded or handled, ") || strings.HasSuffix(day, "—") || app.Exists("id:add") || app.Exists("id:others-count") {
		t.Fatalf("the first number reads %q", day)
	}
	app.Press("id:period-week")
	app.WaitFor("id:load-more", wait)
	app.WaitUntil(wait, func() bool { return label("metric-passed") != day })
	before := len(app.Query("id:message"))
	app.Press("id:load-more")
	app.WaitUntil(wait, func() bool { return len(app.Query("id:message")) > before })

	pick(app, "outcome", "Rejected")
	app.WaitUntil(wait, func() bool {
		all := app.Query("id:message-outcome")
		return len(all) > 0 && !slices.ContainsFunc(all, func(v *nsgotest.View) bool { return !strings.Contains(shown(v), "Rejected") })
	})
}

// TestMessage shows the whole of a message, whose rule goes by its address.
func TestMessage(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-activity")
	app.WaitFor("id:messages", wait)
	pick(app, "outcome", "Delivery failed")
	app.WaitUntil(wait, func() bool {
		all := app.Query("id:message-outcome")
		return len(all) > 0 && !slices.ContainsFunc(all, func(v *nsgotest.View) bool { return !strings.Contains(shown(v), "Delivery failed") })
	})
	row := app.Query("id:message")[0]
	for _, word := range []string{"noreply@tickets.example, to support@example.com, Delivery failed, ", " ago, 452 4.2.2 "} {
		if !strings.Contains(row.Props.Label, word) {
			t.Errorf("a screen reader reads %q without %q", row.Props.Label, word)
		}
	}
	app.Press("id:message >> nth=0")
	app.WaitFor("id:message-info", wait)
	for _, text := range []string{"Ticket 5520 was updated", "Forward", "support@example.com", "DMARC", "Passed", "/over its quota/"} {
		if !app.Exists("id:message-info >> text:" + text) {
			t.Errorf("the message says nothing of %q", text)
		}
	}
	if n := len(app.Query("id:message-info >> text:support@example.com")); n != 2 {
		t.Errorf("the recipient and the rule's address are there %d times", n)
	}
	app.Press("id:message-info-close")
	app.WaitForGone("id:message-info", wait)
}

// shown is the text inside v.
func shown(v *nsgotest.View) string {
	text := v.Text
	for _, c := range v.Children {
		text += shown(c)
	}
	return text
}

// TestUnknownOutcome shows words from the future as they came, among neither the good nor the bad.
func TestUnknownOutcome(t *testing.T) {
	s := cftest.Demo()
	now := time.Now().UTC()
	s.HandleGraphQL("emailRoutingAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return graphQL(map[string]any{"groups": []any{map[string]any{"count": 1204, "dimensions": map[string]any{"time": now.Truncate(time.Hour).Format(time.RFC3339), "status": "greylisted"}}}})
	})
	s.HandleGraphQL("emailRoutingAdaptive(limit", func(*cftest.Request) cftest.Response {
		return graphQL(map[string]any{"messages": []any{map[string]any{"datetime": now, "from": "", "to": "hello@example.com", "status": "greylisted", "action": "defer", "ruleMatched": "r9"}}})
	})
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-activity")
	app.WaitFor("id:messages", wait)
	app.WaitFor("text:greylisted 1,204", wait)
	app.WaitFor("id:no-data", wait)
	app.Press("id:message >> nth=0")
	app.WaitFor("id:message-info", wait)
	for _, text := range []string{"No subject", "No sender", "defer", "r9", "greylisted"} {
		if !app.Exists("id:message-info >> text:" + text) {
			t.Errorf("the message says nothing of %q", text)
		}
	}
}

// TestActivityRefused says what is missing in the place of each, and loads on Retry.
func TestActivityRefused(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.HandleGraphQL("emailRoutingAdaptive(limit", func(r *cftest.Request) cftest.Response {
		if refuse {
			return refusedAnalytics(r)
		}
		return graphQL(map[string]any{"messages": nil})
	})
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-activity")
	app.WaitFor("id:chart", wait)
	app.WaitFor("text:/lacks the permission/", wait)
	refuse = false
	app.Press("id:retry")
	app.WaitFor("id:no-messages", wait)
	if app.Exists("id:failure") || app.Exists("id:load-more") {
		t.Fatal("the refusal stays")
	}
}

// TestActivityPhone fits a phone, down to its last tab.
func TestActivityPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	app.WaitFor("text:hello@example.com", wait)
	app.ScrollIntoView("id:tab-activity")
	app.Press("id:tab-activity")
	app.WaitFor("id:messages", wait)
	app.Advance(time.Second)
	for _, id := range []string{"tab-activity", "metric-passed", "metric-dropped", "outcome", "period-month"} {
		fits(t, app, "id:"+id, 360)
	}
	for _, v := range app.Query("id:message-outcome") {
		if b := v.Bounds(); b.Origin.X+b.Size.Width > 360 {
			t.Fatalf("an outcome is at %v", b)
		}
	}
	app.Press("id:message >> nth=0")
	app.WaitFor("id:message-info", wait)
	fits(t, app, "id:message-info-close", 360)
	app.Press("id:message-info-close")
	app.WaitForGone("id:message-info", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:records", wait)
	app.Advance(time.Second)
	fits(t, app, "id:tab-settings", 360)
}

// fits checks that a view is within a window's width.
func fits(t *testing.T, app *nsgotest.App, selector string, width core.Points) {
	t.Helper()
	if b := app.Find(selector).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
		t.Errorf("%s is at %v in a window of %v", selector, b, width)
	}
}
