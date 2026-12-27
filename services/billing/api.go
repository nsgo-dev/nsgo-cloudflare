// Package billing shows what an account costs: its usage by product and day, its subscriptions and its billing history, and keeps the limits and alerts on its spending. Client is for a program's own use, View for an app's screen. Neither reads how the account pays, nor whom Cloudflare bills.
package billing

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/alerting"
	cfbilling "github.com/cloudflare/cloudflare-go/v7/billing"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Money is an amount in billionths of a currency's unit, so that sums are exact: a day's usage often costs less than a cent.
type Money struct {
	Nanos int64
	// Currency is its code, such as "USD".
	Currency string
}

// moneyOf is the amount v, a number out of JSON. It is exact up to nine decimals for millions.
func moneyOf(v float64, currency string) Money {
	return Money{Nanos: int64(math.Round(v * 1e9)), Currency: currency}
}

// Period is a billing period: the days from Start up to End, in UTC. Cloudflare counts them from the day of the account's first purchase, not by the calendar month.
type Period struct{ Start, End time.Time }

// maxPeriods is how many billing periods Periods goes back.
const maxPeriods = 12

const day = 24 * time.Hour

// Usage is what was used in a billing period and what that costs. The prices of plans are not in it.
type Usage struct {
	// Days are the period's so far, the first one first; none when nothing was used.
	Days []time.Time
	// Daily is the cost of each of Days, and Total their sum.
	Daily []Money
	Total Money
	// Products are what was used, those that cost the most first.
	Products []Product
}

// Product is something Cloudflare measures and prices, such as the requests to Workers.
type Product struct {
	// Family is what Name belongs to, such as "Workers".
	Name, Family string
	// Daily and Total are what it cost.
	Daily []Money
	Total Money
	// DailyUsed and Used are how much of it was used, in Unit, what is included in a plan among it.
	DailyUsed []float64
	Used      float64
	Unit      string
	// Priced is how much of it has a price, in PricedUnit: what is beyond the amount included.
	Priced     int64
	PricedUnit string
}

// Subscription is a plan or an add-on, of the account or of one of its websites.
type Subscription struct {
	ID, Name string
	// Zone is the website's name, empty for the account's own.
	Zone string
	// Price is for each Frequency: "weekly", "monthly", "quarterly" or "yearly".
	Price     Money
	Frequency string
	// Contract is whether a contract sets the price instead.
	Contract bool
	// State is "Trial", "Provisioned", "Paid", "AwaitingPayment", "Cancelled", "Failed" or "Expired".
	State string
	// Ends is when the current period does, and the next one is billed. Cloudflare's billing dates are in UTC.
	Ends time.Time
}

// Entry is an item of the billing history.
type Entry struct {
	ID          string
	Time        time.Time
	Description string
	// Type and Action are Cloudflare's words for what it is, such as "charge" and "subscription", and Status for what became of it.
	Type, Action, Status string
	// Due is how much of Amount is still to be paid.
	Amount, Due Money
	// Invoice is the ID of the invoice it is on, if any.
	Invoice string
}

// Client reads what accounts cost, and changes the limits and alerts on it.
type Client struct {
	usage         *cfbilling.UsageService
	history       *cfbilling.HistoryService
	subscriptions *accounts.SubscriptionService
	limits        *cfbilling.SpendPolicyService
	alerts        *alerting.PolicyService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{usage: cfbilling.NewUsageService(s.Options()...), history: cfbilling.NewHistoryService(s.Options()...), subscriptions: accounts.NewSubscriptionService(s.Options()...),
		limits: cfbilling.NewSpendPolicyService(s.Options()...), alerts: alerting.NewPolicyService(s.Options()...)}
}

// Periods returns the billing periods to read Usage of, the current one first, or none for an account whose usage Cloudflare does not report, such as one with an Enterprise contract. Of an account that replaced its subscription they are the newer one's.
func (c *Client) Periods(ctx context.Context, accountID string) ([]Period, error) {
	info, err := c.usage.GetAccountUsageInfoV1(ctx, cfbilling.UsageGetAccountUsageInfoV1Params{AccountID: sdk.String(accountID)})
	if err != nil {
		return nil, err
	}
	if !info.Covered {
		return nil, nil
	}
	if len(info.Subscriptions) == 0 {
		return []Period{{}}, nil
	}
	now := time.Now()
	// The end is left out while the subscription lasts.
	end := func(s cfbilling.UsageGetAccountUsageInfoV1ResponseSubscription) time.Time {
		if s.EndTimestamp.IsZero() {
			return now
		}
		return s.EndTimestamp
	}
	newest := info.Subscriptions[0]
	for _, s := range info.Subscriptions[1:] {
		if cmp.Or(end(s).Compare(end(newest)), s.StartTimestamp.Compare(newest.StartTimestamp)) > 0 {
			newest = s
		}
	}
	return periods(newest.BillingCycleAnchorTimestamp, newest.StartTimestamp, end(newest)), nil
}

// periods are the months that begin on anchor's day, back from the one with last to the one with first.
func periods(anchor, first, last time.Time) []Period {
	anchor, first, last = anchor.UTC(), first.UTC(), last.UTC()
	start := func(n int) time.Time {
		month := time.Date(anchor.Year(), anchor.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
		// A cycle from the 31st begins on the last day of a shorter month.
		return month.AddDate(0, 0, min(anchor.Day(), month.AddDate(0, 1, -1).Day())-1)
	}
	n := (last.Year()-anchor.Year())*12 + int(last.Month()-anchor.Month())
	if start(n).After(last) {
		n--
	}
	list := []Period{{start(n), start(n + 1)}}
	for len(list) < maxPeriods && start(n).After(first) {
		n--
		list = append(list, Period{start(n), start(n + 1)})
	}
	return list
}

// Usage returns what was used in p, one of Periods.
func (c *Client) Usage(ctx context.Context, accountID string, p Period) (Usage, error) {
	params := cfbilling.UsageGetAccountUsageV1Params{AccountID: sdk.String(accountID)}
	now := time.Now().UTC()
	last := now.Truncate(day)
	// Without dates it is the current period, by Cloudflare's own count.
	if !p.Start.IsZero() && !p.End.After(now) {
		last = p.End.Add(-day)
		params.From.Value, params.From.Present = p.Start, true
		params.To.Value, params.To.Present = last, true
	}
	rows, err := c.usage.GetAccountUsageV1(ctx, params)
	if err != nil {
		return Usage{}, err
	}
	return usageOf(*rows, p.Start, last)
}

// usageOf sums rows, each a product's on one day and perhaps for one website, over the days from first to last and those of rows outside them.
func usageOf(rows []cfbilling.UsageGetAccountUsageV1Response, first, last time.Time) (Usage, error) {
	if len(rows) == 0 {
		return Usage{}, nil
	}
	if first.IsZero() {
		first = last
	}
	days := make([]time.Time, len(rows))
	for i := range rows {
		if rows[i].ChargePeriodStart.IsZero() {
			return Usage{}, errors.New("Cloudflare returned usage without its day")
		}
		days[i] = rows[i].ChargePeriodStart.UTC().Truncate(day)
		if days[i].Before(first) {
			first = days[i]
		} else if days[i].After(last) {
			last = days[i]
		}
	}
	var u Usage
	for d := first; !d.After(last); d = d.Add(day) {
		u.Days = append(u.Days, d)
	}
	currency := rows[0].BillingCurrency
	none := func() []Money { return slices.Repeat([]Money{{Currency: currency}}, len(u.Days)) }
	u.Daily, u.Total.Currency = none(), currency
	type key struct{ family, name, unit string }
	index := map[key]int{}
	for i := range rows {
		r := &rows[i]
		if r.BillingCurrency != currency {
			return Usage{}, errors.New("Cloudflare returned usage in more than one currency")
		}
		k := key{r.ServiceFamilyName, r.ServiceName, r.ConsumedUnit}
		at, known := index[k]
		if !known {
			at = len(u.Products)
			index[k] = at
			u.Products = append(u.Products, Product{Name: k.name, Family: k.family, Unit: k.unit, PricedUnit: r.PricingUnit, Daily: none(), Total: Money{Currency: currency}, DailyUsed: make([]float64, len(u.Days))})
		}
		p, d, cost := &u.Products[at], int(days[i].Sub(first)/day), moneyOf(r.ContractedCost, currency).Nanos
		p.Daily[d].Nanos += cost
		p.Total.Nanos += cost
		u.Daily[d].Nanos += cost
		u.Total.Nanos += cost
		p.DailyUsed[d] += r.ConsumedQuantity
		p.Used += r.ConsumedQuantity
		p.Priced += r.PricingQuantity
	}
	slices.SortStableFunc(u.Products, func(a, b Product) int {
		return cmp.Or(cmp.Compare(b.Total.Nanos, a.Total.Nanos), strings.Compare(a.Family, b.Family), strings.Compare(a.Name, b.Name))
	})
	return u, nil
}

// subscriptionsPage is the most subscriptions Cloudflare gives at once.
const subscriptionsPage = 50

// Subscriptions returns the plans and add-ons of the account and its websites, by name.
func (c *Client) Subscriptions(ctx context.Context, accountID string) ([]Subscription, error) {
	list, seen := []Subscription{}, map[string]bool{}
	for page := 1; ; page++ {
		// The SDK takes the list for one without pages, which has 25 unless asked for more: fewer than an account has with a plan for each website.
		found, err := c.subscriptions.Get(ctx, accounts.SubscriptionGetParams{AccountID: sdk.String(accountID)}, option.WithQuery("page", strconv.Itoa(page)), option.WithQuery("per_page", strconv.Itoa(subscriptionsPage)))
		if err != nil {
			return nil, err
		}
		fresh := false
		for i := range found.Result {
			s := &found.Result[i]
			raw := s.JSON.RawJSON()
			key := cmp.Or(s.ID, raw)
			if seen[key] {
				continue
			}
			seen[key], fresh = true, true
			// The SDK leaves the website out.
			var of struct {
				Zone struct {
					Name string `json:"name"`
				} `json:"zone"`
			}
			_ = json.Unmarshal([]byte(raw), &of)
			list = append(list, Subscription{ID: s.ID, Name: cmp.Or(s.RatePlan.PublicName, string(s.RatePlan.ID)), Zone: of.Zone.Name, Price: moneyOf(s.Price, s.Currency), Frequency: string(s.Frequency),
				Contract: s.RatePlan.IsContract, State: string(s.State), Ends: s.CurrentPeriodEnd})
		}
		// The API may give fewer than were asked for, so only a page with nothing new is known to be past the last.
		if !fresh {
			break
		}
	}
	slices.SortStableFunc(list, func(a, b Subscription) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Zone, b.Zone))
	})
	return list, nil
}

// historyPage is the most entries Cloudflare gives at once.
const historyPage = 50

// History returns the account's whole billing history, the latest entry first.
func (c *Client) History(ctx context.Context, accountID string) ([]Entry, error) {
	found, err := session.All(ctx, c.history.ListAutoPaging(ctx, cfbilling.HistoryListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(historyPage)}))
	if err != nil {
		return nil, err
	}
	list := make([]Entry, len(found))
	for i := range found {
		e := &found[i]
		list[i] = Entry{ID: e.ID, Time: e.OccurredAt, Description: e.Description, Type: e.Type, Action: e.Action, Status: e.Status, Amount: moneyOf(e.Amount, e.Currency), Due: moneyOf(e.AmountToPay, e.Currency), Invoice: e.InvoiceID}
	}
	slices.SortStableFunc(list, func(a, b Entry) int { return b.Time.Compare(a.Time) })
	return list, nil
}
