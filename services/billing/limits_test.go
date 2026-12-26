package billing_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func usd(cents int64) billing.Money { return billing.Money{Nanos: cents * 1e7, Currency: "USD"} }

// limit is the account's limit with that name.
func limit(t *testing.T, s *cftest.Server, name string) billing.Limit {
	t.Helper()
	list, err := billing.NewClient(s.Session()).Limits(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(l billing.Limit) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("no limit %q in %+v", name, list)
	}
	return list[i]
}

func budget(t *testing.T, s *cftest.Server, name string) billing.Budget {
	t.Helper()
	list, err := billing.NewClient(s.Session()).Budgets(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(b billing.Budget) bool { return b.Name == name })
	if i < 0 {
		t.Fatalf("no budget %q in %+v", name, list)
	}
	return list[i]
}

func TestLimits(t *testing.T) {
	s := cftest.Demo()
	c, ctx := billing.NewClient(s.Session()), t.Context()
	was := limit(t, s, "Workers cap")
	if was.Product != billing.Workers || !was.Stop || was.Amount != usd(2500) || was.Email != "" || !was.Enabled || was.Version != 1 || was.Spent == nil || was.Spent.Nanos <= 0 || !was.Ends.After(time.Now()) {
		t.Errorf("the limit is %+v", was)
	}
	if off := limit(t, s, "Workers launch week"); off.Enabled || off.Stop || off.Spent != nil || !off.Ends.IsZero() {
		t.Errorf("the alert that is off is %+v", off)
	}
	next := was
	next.Name, next.Amount, next.Email = "Workers cap, raised", usd(4050), "ops@example.com"
	if err := c.UpdateLimit(ctx, account, next); err != nil {
		t.Fatal(err)
	}
	if now := limit(t, s, next.Name); now.ID != was.ID || now.Amount != next.Amount || now.Email != next.Email || !now.Stop || now.Version != 2 {
		t.Errorf("the changed limit is %+v", now)
	}
	// What was read before the change neither overwrites nor deletes it.
	if err := c.UpdateLimit(ctx, account, was); !errors.Is(err, billing.ErrChanged) {
		t.Errorf("an outdated change ends with %v", err)
	}
	if err := c.DeleteLimit(ctx, account, was); !errors.Is(err, billing.ErrChanged) {
		t.Errorf("an outdated deletion ends with %v", err)
	}
	second := billing.Limit{Name: "Another", Product: billing.Workers, Amount: usd(100), Stop: true, Enabled: true}
	if err := c.CreateLimit(ctx, account, second); session.Message(err) == "" {
		t.Errorf("a second limit that stops ends with %v", err)
	}
	second.Enabled = false
	if err := c.CreateLimit(ctx, account, second); err != nil {
		t.Error(err)
	}
	before := len(s.Requests())
	for _, amount := range []billing.Money{{}, {Nanos: -1e7}, {Nanos: 15e6}} {
		second.Amount = amount
		if err := c.CreateLimit(ctx, account, second); err == nil {
			t.Errorf("a limit of %d is taken", amount.Nanos)
		}
	}
	if n := len(s.Requests()); n != before {
		t.Errorf("sent %d amounts that are none", n-before)
	}
	if err := c.DeleteLimit(ctx, account, limit(t, s, "Another")); err != nil {
		t.Error(err)
	}
	if err := c.DeleteLimit(ctx, account, billing.Limit{ID: "gone"}); err != nil {
		t.Errorf("deleting nothing ends with %v", err)
	}
}

// TestUnknownSpending does not take a balance Cloudflare leaves out for none.
func TestUnknownSpending(t *testing.T) {
	for name, state := range map[string]any{
		"no state":    nil,
		"no balance":  map[string]any{"status": "below_limit", "balance_cents": nil},
		"unavailable": map[string]any{"status": "unavailable", "balance_cents": 0},
		"no period":   map[string]any{"status": "no_current_period", "balance_cents": 0},
	} {
		s := cftest.Demo()
		s.Handle("GET /accounts/{account}/billing/spend-policies", func(*cftest.Request) cftest.Response {
			return cftest.Result([]map[string]any{{"id": "a", "name": "cap", "product_id": "workers", "action": "usage_block", "threshold_cents": 100, "enabled": true, "version": 1, "current_state": state}})
		})
		if l := limit(t, s, "cap"); l.Spent != nil {
			t.Errorf("%s: spent %+v", name, *l.Spent)
		}
		app := start(t, s, 900, "en-US", false)
		app.WaitFor("id:tab-limits", wait)
		app.Press("id:tab-limits")
		app.WaitFor("text:Cost so far unavailable", wait)
	}
}

// TestLimitRow fills the bar by how much of the limit is spent, and says when the period ends in UTC.
func TestLimitRow(t *testing.T) {
	west(t)
	s := cftest.Demo()
	app := openLimits(t, s, 900, "en-US")
	one := limit(t, s, "Durable Objects cap")
	want := float64(one.Spent.Nanos) / float64(one.Amount.Nanos) * 100
	if got := float64(app.Find("id:limit-" + one.ID + " >> role:progressbar").Props.Value.Now); want < 80 || got < want-0.1 || got > want+0.1 {
		t.Errorf("the bar is at %v of 100, want %v", got, want)
	}
	if !app.Exists("text:/ so far, resets " + renewal() + "$/") {
		t.Errorf("no limit resets on %s: %q", renewal(), app.Texts())
	}
}

// TestNotOffered says so of an account that Cloudflare gives no limits, and shows its budget alerts all the same.
func TestNotOffered(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/billing/spend-policies", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 1003, "not found")
	})
	app := start(t, s, 360, "en-US", false)
	app.WaitFor("id:tab-limits", wait)
	app.Press("id:tab-limits")
	app.WaitFor("id:not-offered", wait)
	app.WaitFor("id:add-budget", wait)
	if app.Exists("id:add-limit") || app.Exists("id:retry") {
		t.Error("offers what the account cannot have")
	}
}

// TestBudgetKept leaves what the view does not show of an alert as it was, and lets one be turned off that tells no address.
func TestBudgetKept(t *testing.T) {
	s := cftest.Demo()
	b := budget(t, s, "Runaway usage")
	path := "accounts/" + account + "/alerting/v3/policies/" + b.ID
	type alert struct {
		Name        string              `json:"name"`
		Description string              `json:"description"`
		Interval    string              `json:"alert_interval"`
		Kind        string              `json:"alert_type"`
		Enabled     bool                `json:"enabled"`
		Filters     map[string][]string `json:"filters"`
		Mechanisms  map[string][]struct {
			ID string `json:"id"`
		} `json:"mechanisms"`
	}
	read := func() (a alert) {
		t.Helper()
		if err := s.Session().JSON(t.Context(), http.MethodGet, path, nil, nil, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	was := read()
	was.Description, was.Interval = "Call somebody", "30m"
	delete(was.Mechanisms, "email")
	if err := s.Session().JSON(t.Context(), http.MethodPut, path, nil, was, nil); err != nil {
		t.Fatal(err)
	}
	app := openLimits(t, s, 900, "en-US")
	app.Press("id:budget-" + b.ID)
	app.WaitFor("id:budget-form", wait)
	app.Press("id:limit-enabled")
	app.Press("id:budget-form-submit")
	app.WaitForGone("id:budget-form", wait)
	now := read()
	if now.Enabled || now.Description != was.Description || now.Interval != was.Interval || len(now.Mechanisms["webhooks"]) != 1 || len(now.Mechanisms["email"]) != 0 {
		t.Errorf("the alert that was turned off is %+v, and was %+v", now, was)
	}
}

func TestBudgets(t *testing.T) {
	s := cftest.Demo()
	c, ctx := billing.NewClient(s.Session()), t.Context()
	list, err := c.Budgets(ctx, account)
	if err != nil || len(list) != 2 || list[0].Name != "Monthly budget" || list[0].Amount != usd(5000) || !slices.Equal(list[0].Emails, []string{"finance@example.com", "dana@example.com"}) {
		t.Fatalf("Budgets = %+v, %v", list, err)
	}
	old := list[1]
	next := old
	next.Amount, next.Emails, next.Enabled = usd(30050), []string{"dana@example.com"}, false
	if err := c.UpdateBudget(ctx, account, old, next); err != nil {
		t.Fatal(err)
	}
	now := budget(t, s, old.Name)
	if now.Amount != next.Amount || now.Enabled || !slices.Equal(now.Emails, next.Emails) {
		t.Errorf("the changed budget is %+v", now)
	}
	// What the view does not show stays, and the amount is written as people would.
	var raw struct {
		Filters struct {
			Dollars []string `json:"total_spend_dollars"`
		}
		Mechanisms struct{ Webhooks []struct{ ID string } }
	}
	if err := s.Session().JSON(ctx, http.MethodGet, "accounts/"+account+"/alerting/v3/policies/"+old.ID, nil, nil, &raw); err != nil || len(raw.Mechanisms.Webhooks) != 1 || !slices.Equal(raw.Filters.Dollars, []string{"300.50"}) {
		t.Errorf("the alert is %+v, %v", raw, err)
	}
	if err := c.UpdateBudget(ctx, account, old, next); !errors.Is(err, billing.ErrChanged) {
		t.Errorf("an outdated change ends with %v", err)
	}
	if err := c.CreateBudget(ctx, account, billing.Budget{Name: "Small", Amount: usd(7), Emails: []string{"ops@example.com"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	small := budget(t, s, "Small")
	if small.Amount != usd(7) {
		t.Errorf("a budget of seven cents is %+v", small.Amount)
	}
	for range 2 {
		if err := c.DeleteBudget(ctx, account, small.ID); err != nil {
			t.Error(err)
		}
	}
}

func openLimits(t *testing.T, s *cftest.Server, width core.Points, locale string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, locale, false)
	app.WaitFor("id:tab-limits", wait)
	app.Press("id:tab-limits")
	app.WaitFor("id:add-limit", wait)
	app.WaitFor("id:add-budget", wait)
	return app
}

// TestLimitForm makes, changes and deletes a limit, and takes no amount that is none.
func TestLimitForm(t *testing.T) {
	s := cftest.Demo()
	app := openLimits(t, s, 900, "en-US")
	if !app.Exists("text:Nearly reached") || !app.Exists("text:Reached") || !app.Exists("text:Off") {
		t.Errorf("the limits do not say where they stand: %q", app.Texts())
	}
	if label := app.Find("id:limit-" + limit(t, s, "Durable Objects cap").ID).Props.Label; !strings.HasPrefix(label, "Durable Objects cap, Durable Objects · Stops at $8.00, Nearly reached, $") || !strings.Contains(label, " so far, resets ") {
		t.Errorf("the limit is called %q", label)
	}
	app.Press("id:add-limit")
	app.WaitFor("id:limit-form", wait)
	if !app.Exists("text:/^Workers stops in the whole account/") {
		t.Error("the form does not say what stopping means")
	}
	if !app.Exists("text:/What this period has cost already counts/") {
		t.Error("the form does not say that a limit below the cost so far stops at once")
	}
	app.Type("id:limit-name", "Second")
	for text, ok := range map[string]bool{"": false, "0": false, "0.00": false, "12.345": false, "1,50": false, "-3": false, "1e3": false, "ten": false, "9999999999": false, "12.5": true, "$3": true, "０．５０": true, " 40 ": true} {
		app.Clear("id:limit-amount")
		if text != "" {
			app.Type("id:limit-amount", text)
		}
		if app.Enabled("id:limit-form-submit") != ok {
			t.Errorf("the amount %q: taken %v, want %v", text, !ok, ok)
		}
		if app.Exists("text:/^An amount above zero/") != (!ok && text != "") {
			t.Errorf("the amount %q: the rule shows wrongly", text)
		}
	}
	app.Clear("id:limit-amount")
	app.Type("id:limit-amount", "40.10")
	app.Press("id:limit-form-submit")
	app.WaitFor("id:limit-form-error", wait)
	if !app.Exists("text:/already exists for this product/") {
		t.Errorf("a second limit that stops: %q", text(app, "id:limit-form-error"))
	}
	// An alert has to have somebody to tell.
	app.Press("id:limit-notify")
	if app.Enabled("id:limit-form-submit") || app.Exists("id:stop-text") {
		t.Error("an alert can go without an email")
	}
	app.Type("id:limit-email", "Ops <ops@example.com>")
	if app.Enabled("id:limit-form-submit") {
		t.Error("an address with a name before it is taken")
	}
	app.Clear("id:limit-email")
	app.Type("id:limit-email", "ops@example.com")
	app.Press("id:limit-form-submit")
	app.WaitForGone("id:limit-form", wait)
	app.WaitFor("text:Workers · Email at $40.10", wait)
	made := limit(t, s, "Second")
	if made.Stop || made.Amount != usd(4010) || made.Email != "ops@example.com" || !made.Enabled {
		t.Errorf("the new limit is %+v", made)
	}

	app.Press("id:limit-" + made.ID)
	app.WaitFor("id:limit-form", wait)
	if got := app.Find("id:limit-amount").Text; got != "40.10" {
		t.Errorf("the amount to edit is %q", got)
	}
	app.Press("id:limit-enabled")
	app.Press("id:limit-form-submit")
	app.WaitForGone("id:limit-form", wait)
	if now := limit(t, s, "Second"); now.Enabled || now.Amount != made.Amount || now.Version != 2 {
		t.Errorf("the limit that was turned off is %+v", now)
	}
	app.WaitUntil(wait, func() bool { return len(app.Query("text:Off")) == 2 })

	app.Press("id:limit-" + limit(t, s, "Workers cap").ID)
	app.WaitFor("id:limit-delete", wait)
	app.Press("id:limit-delete")
	app.WaitFor("text:Workers then runs without this limit, whatever it costs.", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:Workers cap", wait)
}

// TestChangedElsewhere says so rather than overwrite what somebody else saved meanwhile, and saves after a refresh.
func TestChangedElsewhere(t *testing.T) {
	s := cftest.Demo()
	app := openLimits(t, s, 900, "en-US")
	was := limit(t, s, "Workers cap")
	other := was
	other.Amount = usd(9900)
	if err := billing.NewClient(s.Session()).UpdateLimit(t.Context(), account, other); err != nil {
		t.Fatal(err)
	}
	app.Press("id:limit-" + was.ID)
	app.WaitFor("id:limit-form", wait)
	app.Press("id:limit-form-submit")
	app.WaitFor("text:This was changed elsewhere. Refresh, then try again.", wait)
	app.Press("id:limit-form-cancel")
	app.WaitForGone("id:limit-form", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:Workers · Stops at $99.00", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:limit-" + was.ID)
	app.WaitFor("id:limit-form", wait)
	app.Press("id:limit-form-submit")
	app.WaitForGone("id:limit-form", wait)
}

func TestBudgetForm(t *testing.T) {
	s := cftest.Demo()
	app := openLimits(t, s, 900, "en-US")
	app.Press("id:add-budget")
	app.WaitFor("id:budget-form", wait)
	app.Type("id:limit-name", "Quarter")
	app.Type("id:limit-amount", "99.5")
	if app.Enabled("id:budget-form-submit") {
		t.Error("a budget can go without an address")
	}
	app.Type("id:budget-emails", "nobody,")
	if app.Exists("label:Remove nobody") {
		t.Error("what is no address is taken")
	}
	app.Clear("id:budget-emails")
	app.Type("id:budget-emails", "finance@example.com,ops@example.com")
	app.WaitFor("label:Remove finance@example.com", wait)
	app.Press("id:budget-form-submit")
	app.WaitForGone("id:budget-form", wait)
	app.WaitFor("text:Email at $99.50 · finance@example.com, ops@example.com", wait)
	app.Press("id:budget-" + budget(t, s, "Quarter").ID)
	app.WaitFor("id:limit-delete", wait)
	app.Press("id:limit-delete")
	app.WaitFor("text:Delete Quarter?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:Quarter", wait)
}

// TestLimitsAlone shows the limits to a token that may not read notifications, and says what the budget alerts lack.
func TestLimitsAlone(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/alerting/v3/policies", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900, "en-US", false)
	app.WaitFor("id:tab-limits", wait)
	app.Press("id:tab-limits")
	app.WaitFor("text:Workers cap", wait)
	app.WaitFor("text:/lacks the permission/", wait)
	if app.Exists("id:add-budget") {
		t.Error("offers to add what the token cannot")
	}
}

// TestLimitsPhone fits a narrow window, the dialogs too.
func TestLimitsPhone(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-Hans"} {
		app := openLimits(t, cftest.Demo(), 360, locale)
		fits := func(selector string) {
			t.Helper()
			for _, v := range app.Query(selector) {
				if f := v.Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
					t.Errorf("%s: %q lies from %v to %v", locale, v.Text, f.Origin.X, f.Origin.X+f.Size.Width)
				}
			}
		}
		fits("id:tab-history")
		fits("text:/\\$/")
		bars := app.Query("role:progressbar")
		for _, bar := range bars {
			if bar.Frame.Size.Width != bars[0].Frame.Size.Width {
				t.Errorf("%s: a bar is %v wide beside one of %v", locale, bar.Frame.Size.Width, bars[0].Frame.Size.Width)
			}
		}
		if len(bars) < 3 {
			t.Errorf("%s: %d bars", locale, len(bars))
		} else if width := bars[0].Frame.Size.Width; width < 250 {
			t.Errorf("%s: a bar has only %v of the row", locale, width)
		}
		app.Press("id:add-limit")
		app.WaitFor("id:limit-form", wait)
		app.Settle()
		for _, id := range []string{"id:limit-form", "id:limit-name", "id:limit-amount", "id:limit-email", "id:stop-text", "id:limit-form-submit"} {
			fits(id)
		}
		app.Press("id:limit-form-cancel")
		app.WaitForGone("id:limit-form", wait)
		app.ScrollIntoView("id:add-budget")
		app.Press("id:add-budget")
		app.WaitFor("id:budget-form", wait)
		app.Settle()
		fits("id:budget-emails")
		fits("id:budget-form-submit")
	}
}
