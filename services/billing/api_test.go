package billing_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	account = cftest.AccountID
	day     = 24 * time.Hour
)

func sum(list []billing.Money) (n int64) {
	for _, m := range list {
		n += m.Nanos
	}
	return n
}

func TestUsage(t *testing.T) {
	s := cftest.Demo()
	c := billing.NewClient(s.Session())
	periods, err := c.Periods(t.Context(), account)
	if err != nil || len(periods) < 5 || !periods[0].End.After(time.Now()) {
		t.Fatalf("Periods = %v, %v", periods, err)
	}
	for i, p := range periods[1:] {
		if !p.End.Equal(periods[i].Start) {
			t.Errorf("period %d ends %v, and the next begins %v", i+1, p.End, periods[i].Start)
		}
	}
	for i, p := range periods[:2] {
		u, err := c.Usage(t.Context(), account, p)
		if err != nil || len(u.Products) != 7 {
			t.Fatalf("Usage = %+v, %v", u, err)
		}
		days := int(p.End.Sub(p.Start) / day)
		if i == 0 {
			days = int(time.Since(p.Start)/day) + 1
		}
		if len(u.Days) != days || !u.Days[0].Equal(p.Start) || len(u.Daily) != days {
			t.Errorf("period %d has %d days from %v, want %d from %v", i, len(u.Days), u.Days[0], days, p.Start)
		}
		var all int64
		for n, product := range u.Products {
			all += product.Total.Nanos
			if sum(product.Daily) != product.Total.Nanos || product.Total.Currency != "USD" || len(product.DailyUsed) != days {
				t.Errorf("%s costs %d on its days and %+v in all", product.Name, sum(product.Daily), product.Total)
			}
			if n > 0 && product.Total.Nanos > u.Products[n-1].Total.Nanos {
				t.Errorf("%s costs more than the one before it", product.Name)
			}
		}
		if all != u.Total.Nanos || sum(u.Daily) != all || all == 0 {
			t.Errorf("the products cost %d, the days %d, all %d", all, sum(u.Daily), u.Total.Nanos)
		}
	}
	// Only a period that is over is asked for by its dates.
	asked := slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.Contains(r, "/billable-usage") || strings.Contains(r, "/info") })
	want := []string{"GET /accounts/" + account + "/billable-usage", "GET /accounts/" + account + "/billable-usage?from=" + periods[1].Start.Format(time.DateOnly) + "&to=" + periods[1].End.Add(-day).Format(time.DateOnly)}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

// answer has s answer a request for the current period with rows.
func answer(s *cftest.Server, rows ...map[string]any) {
	s.Handle("GET /accounts/{account}/billable-usage", func(*cftest.Request) cftest.Response { return cftest.Result(rows) })
}

// row is a day's usage of a product.
func row(name string, start time.Time, used, cost float64, currency string) map[string]any {
	return map[string]any{"ServiceFamilyName": "Workers", "ServiceName": name, "ConsumedUnit": "Requests", "PricingUnit": "Count", "ConsumedQuantity": used, "PricingQuantity": 3, "ContractedCost": cost, "BillingCurrency": currency,
		"ChargePeriodStart": start, "ChargePeriodEnd": start.Add(day)}
}

// TestSums adds what a product cost for each website, without the errors of binary fractions, and keeps a day outside the period that Cloudflare counts in.
func TestSums(t *testing.T) {
	s := cftest.Demo()
	c := billing.NewClient(s.Session())
	periods, err := c.Periods(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	start := periods[0].Start
	answer(s, row("Requests", start, 1, 0.1, "USD"), row("Requests", start, 2, 0.2, "USD"), row("Requests", start.Add(-day), 4, 0.0000004, "USD"), row("CPU", start, 1, 0, "USD"))
	u, err := c.Usage(t.Context(), account, periods[0])
	if err != nil || len(u.Products) != 2 {
		t.Fatalf("Usage = %+v, %v", u, err)
	}
	p := u.Products[0]
	if p.Name != "Requests" || p.Daily[0].Nanos != 400 || p.Daily[1].Nanos != 300_000_000 || p.Total.Nanos != 300_000_400 || p.Used != 7 || p.DailyUsed[1] != 3 || p.Priced != 9 || !u.Days[0].Equal(start.Add(-day)) {
		t.Errorf("the product is %+v from %v", p, u.Days[0])
	}
	answer(s, row("Requests", start, 1, 1, "USD"), row("Requests", start, 1, 1, "EUR"))
	if u, err := c.Usage(t.Context(), account, periods[0]); err == nil {
		t.Errorf("dollars and euros are %+v", u.Total)
	}
	// Taken for the year 1, it would make a list of all the days since.
	answer(s, map[string]any{"ServiceName": "Requests", "BillingCurrency": "USD", "ContractedCost": 1})
	if u, err := c.Usage(t.Context(), account, periods[0]); err == nil {
		t.Errorf("usage without a day has %d days", len(u.Days))
	}
	answer(s)
	if u, err := c.Usage(t.Context(), account, periods[0]); err != nil || len(u.Products) != 0 {
		t.Errorf("nothing used is %+v, %v", u, err)
	}
}

// TestPeriods counts months from the day a subscription was billed first, which not every month has.
func TestPeriods(t *testing.T) {
	date := func(s string) time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	info := func(covered bool, subscriptions ...map[string]any) []billing.Period {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/billable-usage/info", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"covered": covered, "subscriptions": append([]map[string]any{}, subscriptions...)})
		})
		list, err := billing.NewClient(s.Session()).Periods(t.Context(), account)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	cancelled := map[string]any{"id": "old", "billing_cycle_anchor_timestamp": date("2025-01-31").Add(9 * time.Hour), "start_timestamp": date("2024-12-31"), "end_timestamp": date("2025-05-02")}
	var got []string
	for _, p := range info(true, cancelled) {
		got = append(got, p.Start.Format(time.DateOnly)+" "+p.End.Format(time.DateOnly))
	}
	if want := []string{"2025-04-30 2025-05-31", "2025-03-31 2025-04-30", "2025-02-28 2025-03-31", "2025-01-31 2025-02-28", "2024-12-31 2025-01-31"}; !slices.Equal(got, want) {
		t.Errorf("the periods are %q, want %q", got, want)
	}
	active := map[string]any{"id": "new", "billing_cycle_anchor_timestamp": date("2025-05-03"), "start_timestamp": date("2025-05-03")}
	for _, both := range [][]map[string]any{{cancelled, active}, {active, cancelled}} {
		if list := info(true, both...); len(list) != 12 || list[0].Start.Day() != 3 || !list[0].End.After(time.Now()) {
			t.Errorf("after a new subscription the periods are %v", list)
		}
	}
	if list := info(false, active); len(list) != 0 {
		t.Errorf("an account that is not covered has %v", list)
	}
	if list := info(true); len(list) != 1 || list[0] != (billing.Period{}) {
		t.Errorf("an account without subscriptions has %v", list)
	}
}

func TestSubscriptions(t *testing.T) {
	list, err := billing.NewClient(cftest.Demo().Session()).Subscriptions(t.Context(), account)
	if err != nil || len(list) != 7 {
		t.Fatalf("Subscriptions = %+v, %v", list, err)
	}
	i := slices.IndexFunc(list, func(s billing.Subscription) bool { return s.Name == "Pro Plan" })
	if s := list[i]; s.Zone != "example.com" || s.Price != (billing.Money{Nanos: 25e9, Currency: "USD"}) || s.Frequency != "monthly" || s.State != "Paid" || !s.Ends.After(time.Now()) {
		t.Errorf("the plan is %+v", s)
	}
	if last := list[len(list)-1]; last.Name != "Workers Paid" || last.Zone != "" {
		t.Errorf("the last one is %+v", last)
	}
}

// TestManySubscriptions reads every page, as of an account with a plan for each of its websites, and one that names no ID or website.
func TestManySubscriptions(t *testing.T) {
	s := cftest.Demo()
	all := make([]map[string]any, 120)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprint(i), "price": 0, "currency": "USD", "rate_plan": map[string]any{"public_name": "Free Plan"}, "zone": map[string]any{"name": fmt.Sprintf("%03d.example.com", i)}}
	}
	all[60]["id"], all[60]["zone"] = nil, map[string]any{"id": nil, "name": nil}
	s.Handle("GET /accounts/{account}/subscriptions", func(r *cftest.Request) cftest.Response {
		// Cloudflare may give fewer than it is asked for.
		q := r.URL.Query()
		q.Set("per_page", "25")
		r.URL.RawQuery = q.Encode()
		return cftest.Page(r, all)
	})
	list, err := billing.NewClient(s.Session()).Subscriptions(t.Context(), account)
	if err != nil || len(list) != 120 || list[0].Zone != "" || list[119].Zone != "119.example.com" {
		t.Errorf("Subscriptions has %d, %v", len(list), err)
	}
}

// TestHistory reads every page, and amounts to the cent.
func TestHistory(t *testing.T) {
	s := cftest.Demo()
	c := billing.NewClient(s.Session())
	list, err := c.History(t.Context(), account)
	if err != nil || len(list) != 16 || list[0].Due.Nanos != 5e9 || list[0].Invoice == "" {
		t.Fatalf("History = %+v, %v", list, err)
	}
	if !slices.ContainsFunc(list, func(e billing.Entry) bool { return e.Type == "refund" && e.Amount.Nanos == -6_330_000_000 }) {
		t.Errorf("no refund of 6.33 among %+v", list)
	}
	all := make([]map[string]any, 120)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprint(i), "occurred_at": time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC), "amount": 20.99, "currency": "USD"}
	}
	s.Handle("GET /accounts/{account}/billing/history", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	if list, err = c.History(t.Context(), account); err != nil || len(list) != 120 || list[0].ID != "119" || list[0].Amount.Nanos != 20_990_000_000 {
		t.Errorf("History has %d, %v", len(list), err)
	}
}

func TestRefused(t *testing.T) {
	s := cftest.Demo()
	for _, path := range []string{"billable-usage/info", "billable-usage", "subscriptions", "billing/history"} {
		s.Handle("GET /accounts/{account}/"+path, func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
	}
	c, ctx := billing.NewClient(s.Session()), t.Context()
	_, periods := c.Periods(ctx, account)
	_, usage := c.Usage(ctx, account, billing.Period{})
	_, subscriptions := c.Subscriptions(ctx, account)
	_, history := c.History(ctx, account)
	for name, err := range map[string]error{"Periods": periods, "Usage": usage, "Subscriptions": subscriptions, "History": history} {
		if session.KindOf(err) != session.KindForbidden {
			t.Errorf("%s = %v", name, err)
		}
	}
}
