package gateway_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
)

const dataset = "gatewayResolverQueriesAdaptiveGroups"

// answer has the dataset give groups, whatever is asked.
func answer(s *cftest.Server, groups ...map[string]any) {
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}})
		return cftest.Raw("application/json", body)
	})
}

func group(count int, dimensions map[string]any) map[string]any {
	return map[string]any{"count": count, "dimensions": dimensions}
}

func TestQueries(t *testing.T) {
	c := gateway.NewClient(cftest.Demo().Session())
	for period, points := range map[gateway.Period]int{gateway.Last24Hours: 24, gateway.Last7Days: 7, gateway.Last30Days: 30} {
		q, err := c.Queries(t.Context(), cftest.AccountID, period)
		if err != nil || len(q.All.Values) != points || len(q.Blocked.Times) != points || slices.Contains(q.All.Values, 0) || q.Blocked.Total <= 0 || q.Blocked.Total >= q.All.Total {
			t.Fatalf("period %d: got %+v, %v", period, q, err)
		}
		decided, blocked := 0.0, 0.0
		for i, d := range q.Decisions {
			decided += d.Count
			if d.Decision.Blocked() {
				blocked += d.Count
			}
			if i > 0 && d.Count > q.Decisions[i-1].Count {
				t.Errorf("period %d: %+v stand in no order", period, q.Decisions)
			}
		}
		if decided != q.All.Total || blocked != q.Blocked.Total {
			t.Errorf("period %d: the decisions are of %v queries, %v blocked, of %v and %v", period, decided, blocked, q.All.Total, q.Blocked.Total)
		}
	}
}

func TestTop(t *testing.T) {
	c := gateway.NewClient(cftest.Demo().Session())
	domains := func(o gateway.Outcome) []gateway.Asked {
		t.Helper()
		list, err := c.TopDomains(t.Context(), cftest.AccountID, gateway.Last24Hours, o)
		if err != nil || len(list) == 0 || !slices.IsSortedFunc(list, func(a, b gateway.Asked) int { return int(b.Count - a.Count) }) {
			t.Fatalf("got %+v, %v", list, err)
		}
		return list
	}
	if all := domains(gateway.AnyOutcome); len(all) != gateway.TopLimit || all[0].Domain != "app.example.com" {
		t.Errorf("all are %+v", all)
	}
	if blocked := domains(gateway.OnlyBlocked); blocked[0].Domain != "tracker-007.example.net" || slices.ContainsFunc(blocked, func(a gateway.Asked) bool { return a.Domain == "app.example.com" }) {
		t.Errorf("the blocked ones are %+v", blocked)
	}
	if rest := domains(gateway.NotBlocked); slices.ContainsFunc(rest, func(a gateway.Asked) bool { return strings.HasPrefix(a.Domain, "tracker") }) {
		t.Errorf("the others are %+v", rest)
	}
	policies, err := c.TopPolicies(t.Context(), cftest.AccountID, gateway.Last24Hours, gateway.OnlyBlocked)
	if err != nil || len(policies) < 3 || policies[0].Name != "Blocked domains" || policies[0].PolicyID == "" {
		t.Errorf("got %+v, %v", policies, err)
	}
}

// TestQueriesRead reads what else may come: an hour outside the period, a decision without words, a policy under two names and an account without an answer.
func TestQueriesRead(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	at := func(ago int, decision int) map[string]any {
		return map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339), "resolverDecision": decision}
	}
	answer(s, group(5, at(1, 9)), group(7, at(1, 42)), group(9, at(30, 5)))
	c := gateway.NewClient(s.Session())
	q, err := c.Queries(t.Context(), "a", gateway.Last24Hours)
	if err != nil || q.All.Total != 12 || q.Blocked.Total != 5 || len(q.Decisions) != 2 || q.Decisions[0].Decision != 42 {
		t.Errorf("got %+v, %v", q, err)
	}
	answer(s, group(6, map[string]any{"policyId": "p", "policyName": "New"}), group(5, map[string]any{"policyId": "", "policyName": ""}), group(4, map[string]any{"policyId": "p", "policyName": "Old"}))
	top, err := c.TopPolicies(t.Context(), "a", gateway.Last7Days, gateway.AnyOutcome)
	if err != nil || !slices.Equal(top, []gateway.Applied{{PolicyID: "p", Name: "New", Count: 10}, {Count: 5}}) {
		t.Errorf("got %+v, %v", top, err)
	}
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}},"errors":null}`))
	})
	if _, err := c.Queries(t.Context(), "a", gateway.Last24Hours); err == nil {
		t.Error("no answer reads as no queries")
	}
}

func activity(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := show(t, s.Session(), width, core.Environment{})
	app.Press("id:tab-activity")
	app.WaitFor("id:rank-1", wait)
	return app
}

// first reports whether the first row says name, and a number after it.
func first(app *nsgotest.App, name string) bool {
	return app.Exists("id:rank-1 >> text:"+name) && app.Exists("id:rank-1 >> text:/^[0-9,]+ · [0-9.]+%$/")
}

func TestActivity(t *testing.T) {
	s := cftest.Demo()
	app := activity(t, s, 1000)
	app.WaitFor("id:chart", wait)
	if label := app.Find("id:chart").Props.Label; !strings.HasPrefix(label, "DNS queries, highest ") {
		t.Errorf("the chart is %q", label)
	}
	app.WaitUntil(wait, func() bool { return first(app, "app.example.com") })
	app.Press("id:by-decision")
	app.WaitFor("text:/^[0-9,]+ · <0\\.1%$/", wait)
	app.Press("id:by-domain")
	app.WaitUntil(wait, func() bool { return first(app, "app.example.com") })
	app.Press("id:metric-blocked")
	app.WaitUntil(wait, func() bool { return strings.HasPrefix(app.Find("id:chart").Props.Label, "Blocked, highest ") })

	choose(app, "id:outcome", "id:outcome-blocked")
	app.WaitUntil(wait, func() bool { return first(app, "tracker-007.example.net") })
	app.Press("id:by-decision")
	app.WaitUntil(wait, func() bool { return first(app, "Blocked by a policy") })
	if app.Exists("text:/^Allowed/") {
		t.Error("the blocked ones count allowed ones too")
	}
	app.Press("id:by-policy")
	app.WaitUntil(wait, func() bool { return first(app, "Blocked domains") })
	number := func() string { return app.Find("id:rank-1 >> text:/%$/").Text }
	before := number()
	app.Press("id:period-week")
	app.WaitUntil(wait, func() bool { return first(app, "Blocked domains") && number() != before })

	// A policy opens, one of another account to read.
	app.Press("id:rank-1")
	app.WaitFor("id:policy-form", wait)
	app.Press("label:Back")
	app.WaitForGone("id:policy-form", wait)
	app.Press("id:ranking >> text:Acme Group baseline")
	app.WaitFor("id:policy-info", wait)
}

// TestActivityWaits asks for no query before the tab is open.
func TestActivityWaits(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	asked := func() bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, http.MethodPost+" /graphql") })
	}
	if asked() {
		t.Fatal("the policies count queries")
	}
	app.Press("id:tab-activity")
	app.WaitFor("id:rank-1", wait)
	if !asked() {
		t.Fatal("nothing counted them")
	}
}

// TestActivityRefused says why once, and not for each list again.
func TestActivityRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account","extensions":{"code":"authz"}}]}`))
	})
	app := desktop(t, s)
	app.Press("id:tab-activity")
	app.WaitFor("text:/not authorized for that account|permission/", wait)
	if n := len(app.Query("id:retry")); n != 1 {
		t.Errorf("there are %d buttons to try again", n)
	}
	answer(s)
	app.Press("id:retry")
	app.WaitFor("id:no-data", wait)
	if app.Exists("id:outcome") {
		t.Error("no queries are counted by domain")
	}
}
