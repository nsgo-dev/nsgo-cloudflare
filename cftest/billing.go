package cftest

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func init() { services = append(services, billingData) }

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
		rows := []map[string]any{}
		// Cloudflare answers nothing for dates without the day the cycle begins on.
		begins := false
		for d := from; !d.After(to); d = d.Add(day) {
			begins = begins || d.Day() == anchor.Day() || d.Day() < anchor.Day() && d.Add(day).Day() == 1
		}
		if !begins || r.PathValue("account") != AccountID {
			return Result(rows)
		}
		for n, p := range billedProducts {
			used, priced, cost := 0.0, 0.0, 0.0
			for i, d := 0, from; !d.After(to) && !d.After(today); i, d = i+1, d.Add(day) {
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
		return Result(rows)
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
