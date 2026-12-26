package cftest

import (
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, billingData, spendData) }

// sized is r asking for as many items a page as it gets: usual unless it says, and never more than most.
func sized(r *Request, usual string, most int) *Request {
	q := r.URL.Query()
	if n := q.Get("per_page"); n == "" {
		q.Set("per_page", usual)
	} else if asked, _ := strconv.Atoi(n); asked > most {
		q.Set("per_page", strconv.Itoa(most))
	}
	r.URL.RawQuery = q.Encode()
	return r
}

// billedProduct is something with a price: what is used of it on an ordinary day, how much of that a day or a period includes, and what a million of it costs beyond.
type billedProduct struct {
	family, name, unit, pricingUnit string
	daily, freeDaily, free, million float64
}

var billedProducts = []billedProduct{
	{"Workers", "Workers Standard Requests", "Requests", "Count", 940_000, 0, 10e6, 0.30},
	{"Workers", "Workers Standard CPU Time", "ms", "ms", 5.1e6, 0, 30e6, 0.02},
	{"Workers AI", "Workers AI Neurons", "Neurons", "Neurons", 41_000, 10_000, 0, 11},
	{"Durable Objects", "Durable Objects Duration", "GB-seconds", "GB-seconds", 52_000, 0, 400_000, 12.5},
	{"R2", "R2 Class A Operations", "Operations", "Count", 118_000, 0, 1e6, 4.5},
	{"R2", "R2 Data Stored", "GB-months", "GB-months", 2.4, 0, 10, 15_000},
	{"Workers KV", "Workers KV Reads", "Operations", "Count", 83_000, 0, 10e6, 0.5},
}

// billedUsage is what the first account used on each day of a period that has come, as Cloudflare lists it.
func billedUsage(from, to time.Time) []map[string]any {
	const day = 24 * time.Hour
	rows, today := []map[string]any{}, time.Now().UTC().Truncate(day)
	for n, p := range billedProducts {
		used, priced, cost := 0.0, 0.0, 0.0
		for d := from; !d.After(to) && !d.After(today); d = d.Add(day) {
			amount := math.Round(p.daily*(0.7+0.12*float64((d.YearDay()*7+n*3)%6))*100) / 100
			before := max(used-p.free, 0)
			used += amount
			billed := math.Round(max(used-p.free, 0) - before)
			if p.freeDaily > 0 {
				billed = math.Round(max(amount-p.freeDaily, 0))
			}
			charge := math.Round(billed*p.million) / 1e6
			priced, cost = priced+billed, cost+charge
			rows = append(rows, map[string]any{"BillingAccountId": AccountID, "BillingAccountName": "Acme Labs", "BillingCurrency": "USD", "BillingPeriodStart": from, "ChargeCategory": "Usage", "ChargeClass": nil,
				"ChargeDescription": p.name + " usage measured in " + p.pricingUnit, "ChargePeriodStart": d, "ChargePeriodEnd": d.Add(day), "ConsumedQuantity": amount, "ConsumedUnit": p.unit,
				"BilledCost": charge, "ContractedCost": charge, "EffectiveCost": charge, "ListCost": charge, "CumulatedContractedCost": cost, "PricingQuantity": billed, "CumulatedPricingQuantity": priced, "PricingUnit": p.pricingUnit,
				"HostProviderName": "Cloudflare, Inc.", "InvoiceIssuerName": "Cloudflare, Inc.", "ServiceProviderName": "Cloudflare, Inc.", "ServiceFamilyName": p.family, "ServiceName": p.name,
				"SubscriptionId": "3F3CD4CQ6N7FXO7IK6NVFJBOYA", "ZoneId": nil, "ZoneName": nil})
		}
	}
	return rows
}

// billingData answers what the first account costs: its usage, in a billing period that began seventeen days ago, its subscriptions and its billing history. Of the other account Cloudflare reports no usage, as of one with a contract.
func billingData(s *Server) {
	const day = 24 * time.Hour
	today := time.Now().UTC().Truncate(day)
	anchor := today.AddDate(0, 0, -17)

	s.Handle("GET /accounts/{account}/billable-usage/info", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Result(map[string]any{"covered": false, "subscriptions": []any{}})
		}
		return Result(map[string]any{"covered": true, "subscriptions": []map[string]any{{"id": "3F3CD4CQ6N7FXO7IK6NVFJBOYA", "billing_cycle_anchor_timestamp": anchor.Add(14 * time.Hour), "start_timestamp": anchor.AddDate(0, -5, 0).Add(14 * time.Hour)}}})
	})
	s.Handle("GET /accounts/{account}/billable-usage", func(r *Request) Response {
		from, to := anchor, today
		if q := r.URL.Query(); q.Has("from") || q.Has("to") {
			var err, bad error
			from, err = time.Parse(time.DateOnly, q.Get("from"))
			to, bad = time.Parse(time.DateOnly, q.Get("to"))
			if err != nil || bad != nil || to.Before(from) {
				return Refuse(http.StatusBadRequest, 1183, "Invalid request parameters: Please ensure all required parameters are included and correctly formatted.")
			}
		}
		// Cloudflare answers nothing for dates without the day the cycle begins on.
		begins := false
		for d := from; !d.After(to); d = d.Add(day) {
			begins = begins || d.Day() == anchor.Day() || d.Day() < anchor.Day() && d.Add(day).Day() == 1
		}
		if !begins || r.PathValue("account") != AccountID {
			return Result([]any{})
		}
		return Result(billedUsage(from, to))
	})

	next := anchor.AddDate(0, 1, 0)
	subscription := func(plan, name, zone, state string, price float64, frequency string, ends any) map[string]any {
		scope, of := "account", any(nil)
		if zone != "" {
			scope, of = "zone", map[string]any{"id": s.ID(), "name": zone}
		}
		return map[string]any{"id": s.ID(), "currency": "USD", "price": price, "frequency": frequency, "state": state, "current_period_start": anchor, "current_period_end": ends, "zone": of,
			"rate_plan": map[string]any{"id": plan, "public_name": name, "currency": "USD", "scope": scope, "sets": []any{}, "is_contract": false, "externally_managed": false}}
	}
	subscriptions := []map[string]any{
		subscription("workers_paid", "Workers Paid", "", "Paid", 5, "monthly", next),
		subscription("pro", "Pro Plan", "example.com", "Paid", 25, "monthly", next),
		subscription("free", "Free Plan", "acme-shop.example", "Provisioned", 0, "monthly", nil),
		subscription("free", "Free Plan", "status.example.net", "Provisioned", 0, "monthly", nil),
		subscription("load_balancing", "Load Balancing", "example.com", "AwaitingPayment", 5, "monthly", next),
		subscription("advanced_certificate_manager", "Advanced Certificate Manager", "example.com", "Cancelled", 10, "monthly", next),
		subscription("stream", "Stream", "", "Paid", 60, "yearly", today.AddDate(0, 4, 3)),
	}
	s.Handle("GET /accounts/{account}/subscriptions", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []map[string]any{})
		}
		return Page(sized(r, "25", 50), subscriptions)
	})

	var history []map[string]any
	entry := func(at time.Time, action, kind, description, status string, amount, due float64) {
		n := len(history)
		history = append(history, map[string]any{"id": s.ID(), "occurred_at": at.Add(14 * time.Hour), "action": action, "type": kind, "description": description, "status": status, "amount": amount, "amount_to_pay": due, "currency": "USD",
			"invoice_id": fmt.Sprintf("IN-%d", 62358374-n*41), "receipt_id": s.ID(), "source": "stripe", "external_invoice_id": nil, "hosted_invoice_url": nil, "source_invoice_id": nil})
	}
	entry(today.AddDate(0, 0, -3), "subscription", "charge", "Load Balancing", "open", 5, 5)
	entry(today.AddDate(0, 0, -9), "subscription", "refund", "Advanced Certificate Manager", "paid", -6.33, 0)
	for i := range 14 {
		entry(anchor.AddDate(0, -i, 0), "subscription", "charge", "Monthly subscriptions and usage", "paid", 40+math.Round(900*math.Abs(math.Sin(float64(i+1))))/100, 0)
	}
	slices.SortStableFunc(history, func(a, b map[string]any) int {
		return b["occurred_at"].(time.Time).Compare(a["occurred_at"].(time.Time))
	})
	s.Handle("GET /accounts/{account}/billing/history", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []map[string]any{})
		}
		return Page(sized(r, "50", 50), history)
	})
}

// spendData answers the first account's limits on its spending: spend policies, one of them near its threshold and one past it. Its budget alerts are notifications.
func spendData(s *Server) {
	anchor := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -17)
	products := map[string]string{"workers": "Workers", "durable_objects": "Durable Objects"}
	cost := map[string]int{}
	for _, row := range billedUsage(anchor, anchor.AddDate(0, 1, -1)) {
		for id, family := range products {
			if row["ServiceFamilyName"] == family {
				cost[id] += int(math.Round(row["ContractedCost"].(float64) * 1e6))
			}
		}
	}
	ids := 0
	policy := func(name, product, action, email string, cents int, enabled bool) map[string]any {
		ids++
		return map[string]any{"id": fmt.Sprintf("5f0c1a52-7d1e-4b0b-9c39-%012d", ids), "account_id": 4021337, "name": name, "product_id": product, "action": action, "notification_email": email, "threshold_cents": cents, "enabled": enabled, "version": 1}
	}
	policies := []map[string]any{
		policy("Durable Objects cap", "durable_objects", "usage_block", "ops@example.com", 800, true),
		policy("Durable Objects heads-up", "durable_objects", "notification", "ops@example.com", 500, true),
		policy("Workers cap", "workers", "usage_block", "", 2500, true),
		policy("Workers launch week", "workers", "notification", "dana@example.com", 1250, false),
	}
	// The codes are those of Cloudflare's reference, which leaves the words out.
	refuse := func(status, code int, message string) *Response {
		r := Refuse(status, code, message)
		return &r
	}
	// read is the policy a request sends, checked; at is the place of the one it replaces, or -1.
	read := func(r *Request, at int) (map[string]any, *Response) {
		var p struct {
			Name, Action string
			Product      string  `json:"product_id"`
			Notify       string  `json:"notification_email"`
			Cents        float64 `json:"threshold_cents"`
			Enabled      *bool
		}
		r.Decode(&p)
		name := strings.TrimSpace(p.Name)
		_, err := mail.ParseAddress(p.Notify)
		switch {
		case name == "" || len(name) > 200:
			return nil, refuse(http.StatusBadRequest, 1005, "name must be between 1 and 200 bytes")
		case products[p.Product] == "":
			return nil, refuse(http.StatusBadRequest, 1005, "product_id must be one of workers, durable_objects")
		case p.Action != "notification" && p.Action != "usage_block":
			return nil, refuse(http.StatusBadRequest, 1005, "action must be one of notification, usage_block")
		case p.Cents < 1 || p.Cents != math.Trunc(p.Cents):
			return nil, refuse(http.StatusBadRequest, 1005, "threshold_cents must be greater than zero")
		case p.Enabled == nil:
			return nil, refuse(http.StatusBadRequest, 1005, "enabled is required")
		case p.Notify == "" && p.Action == "notification":
			return nil, refuse(http.StatusBadRequest, 1005, "notification_email is required for notification policies")
		case p.Notify != "" && (err != nil || strings.Contains(p.Notify, "<")):
			return nil, refuse(http.StatusBadRequest, 1005, "notification_email must be a valid email address")
		}
		if *p.Enabled && p.Action == "usage_block" && slices.ContainsFunc(policies, func(o map[string]any) bool {
			return (at < 0 || o["id"] != policies[at]["id"]) && o["enabled"] == true && o["action"] == "usage_block" && o["product_id"] == p.Product
		}) {
			return nil, refuse(http.StatusConflict, 1009, "an enabled usage_block policy already exists for this product")
		}
		return policy(p.Name, p.Product, p.Action, p.Notify, int(p.Cents), *p.Enabled), nil
	}
	// find is the place of the policy a request changes, whose version it has to know.
	find := func(r *Request) (int, *Response) {
		at := slices.IndexFunc(policies, func(p map[string]any) bool { return p["id"] == r.PathValue("policy") })
		switch match := strings.Trim(r.Header.Get("If-Match"), `"`); {
		case at < 0 || r.PathValue("account") != AccountID:
			return 0, refuse(http.StatusNotFound, 1003, "spend policy not found")
		case match == "":
			return 0, refuse(http.StatusPreconditionRequired, 1007, "If-Match header is required")
		case match != fmt.Sprint(policies[at]["version"]):
			return 0, refuse(http.StatusPreconditionFailed, 1008, "version mismatch")
		}
		return at, nil
	}
	s.Handle("GET /accounts/{account}/billing/spend-policies", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			// So it is for an account that has not been given them.
			return *refuse(http.StatusNotFound, 1003, "spend policy not found")
		}
		list := make([]map[string]any, len(policies))
		for i, p := range policies {
			balance := cost[p["product_id"].(string)] / 1e4
			state := map[string]any{"balance_cents": balance, "billing_period_start": anchor, "billing_period_end": anchor.AddDate(0, 1, 0), "enforcement": nil, "evaluated_at": time.Now().UTC(), "status": "below_limit"}
			if balance >= p["threshold_cents"].(int) {
				state["status"] = "limit_reached"
			}
			if p["enabled"] == false {
				state["status"], state["balance_cents"], state["billing_period_start"], state["billing_period_end"] = "disabled", nil, nil, nil
			}
			list[i] = maps.Clone(p)
			list[i]["current_state"] = state
		}
		slices.SortStableFunc(list, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
		return Result(list)
	})
	s.Handle("POST /accounts/{account}/billing/spend-policies", func(r *Request) Response {
		p, refused := read(r, -1)
		if refused != nil {
			return *refused
		}
		policies = append(policies, p)
		return Result(p)
	})
	s.Handle("PUT /accounts/{account}/billing/spend-policies/{policy}", func(r *Request) Response {
		at, refused := find(r)
		if refused != nil {
			return *refused
		}
		p, refused := read(r, at)
		if refused != nil {
			return *refused
		}
		p["id"], p["version"] = policies[at]["id"], policies[at]["version"].(int)+1
		policies[at] = p
		return Result(p)
	})
	s.Handle("DELETE /accounts/{account}/billing/spend-policies/{policy}", func(r *Request) Response {
		at, refused := find(r)
		if refused != nil {
			return *refused
		}
		id := policies[at]["id"]
		policies = slices.Delete(policies, at, at+1)
		return Result(map[string]any{"id": id})
	})
}
