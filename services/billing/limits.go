package billing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/alerting"
	cfbilling "github.com/cloudflare/cloudflare-go/v7/billing"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The products a Limit can be for.
const (
	Workers        = "workers"
	DurableObjects = "durable_objects"
)

// Limit is what Cloudflare calls a spend policy: what happens once the usage of one product, in the whole account, has cost Amount in a billing period. An account has at most one enabled Limit that stops each product, and any number that send an email.
type Limit struct {
	ID, Name string
	// Product is Workers or DurableObjects.
	Product string
	// Amount is in US dollars, and whole cents.
	Amount Money
	// Stop has Cloudflare refuse the product's work until the billing period ends, not at once and with no promise that the invoice stays below Amount. Without it, reaching Amount only sends an email.
	Stop bool
	// Email is told at 80% and at 100% of Amount. It may be empty for a Limit that stops.
	Email   string
	Enabled bool
	// Spent is an estimate of what the period cost so far, nil when Cloudflare does not say, as of a Limit that is not enabled.
	Spent *Money
	// Ends is when the period does, zero when Cloudflare does not say.
	Ends time.Time
	// Version is the one that UpdateLimit and DeleteLimit change.
	Version int64
}

// Budget is an email Cloudflare sends once in a billing period, when the usage of all products has cost Amount. It stops nothing.
type Budget struct {
	ID, Name string
	// Amount is in US dollars.
	Amount  Money
	Emails  []string
	Enabled bool
	// Services is whether webhooks or PagerDuty are told too, or instead. UpdateBudget leaves them as they are.
	Services bool
}

// ErrChanged is what a change ends with when somebody else changed the Limit or Budget since it was read.
var ErrChanged = errors.New("it was changed elsewhere since it was read")

// nanosPerCent is a cent in Money's unit.
const nanosPerCent = 1e7

func ofCents(n int64) Money { return Money{Nanos: n * nanosPerCent, Currency: "USD"} }

// cents is the amount of m, which a Limit has whole.
func (m Money) cents() (int64, error) {
	if m.Nanos <= 0 || m.Nanos%nanosPerCent != 0 {
		return 0, errors.New("the amount is not a whole number of cents above zero")
	}
	return m.Nanos / nanosPerCent, nil
}

// decimal is the amount of m without its currency, exactly: "50", "12.50" or "0.005".
func (m Money) decimal() string {
	s := strconv.FormatInt(m.Nanos/1e9, 10)
	if rest := strings.TrimRight(fmt.Sprintf("%09d", m.Nanos%1e9), "0"); rest != "" {
		s += "." + rest + strings.Repeat("0", max(2-len(rest), 0))
	}
	return s
}

// dollars reads an amount above zero of up to that many decimals, exactly. It takes no separators of thousands, since a comma ends the dollars in half of the world.
func dollars(s string, decimals int) (Money, bool) {
	whole, rest, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "$"), ".")
	digits := func(s string) bool { return strings.Trim(s, "0123456789") == "" }
	if whole == "" || len(whole) > 9 || len(rest) > decimals || !digits(whole) || !digits(rest) {
		return Money{}, false
	}
	n, err := strconv.ParseInt(whole+rest+strings.Repeat("0", 9-len(rest)), 10, 64)
	return Money{Nanos: n, Currency: "USD"}, err == nil && n > 0
}

// Limits returns the account's limits, by name. Of an account that Cloudflare has not given them yet, it answers as if it asked for one that is not there: session.KindNotFound.
func (c *Client) Limits(ctx context.Context, accountID string) ([]Limit, error) {
	found, err := session.All(ctx, c.limits.ListAutoPaging(ctx, cfbilling.SpendPolicyListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Limit, len(found))
	for i := range found {
		p := &found[i]
		list[i] = Limit{ID: p.ID, Name: p.Name, Product: string(p.ProductID), Amount: ofCents(p.ThresholdCents), Stop: p.Action == cfbilling.SpendPolicyListResponseActionUsageBlock, Email: p.NotificationEmail, Enabled: p.Enabled, Version: p.Version}
		now := &p.CurrentState
		// What is null or left out is not known, rather than nothing.
		if s := now.Status; (s == cfbilling.SpendPolicyListResponseCurrentStateStatusBelowLimit || s == cfbilling.SpendPolicyListResponseCurrentStateStatusLimitReached) && !now.JSON.BalanceCents.IsNull() && !now.JSON.BalanceCents.IsMissing() {
			spent := ofCents(now.BalanceCents)
			list[i].Spent, list[i].Ends = &spent, now.BillingPeriodEnd
		}
	}
	return list, nil
}

func actionOf(l Limit) string {
	if l.Stop {
		return "usage_block"
	}
	return "notification"
}

// CreateLimit makes l, whose ID, Version, Spent and Ends do not matter. It counts what the period has cost already, so one that stops may do so within minutes.
func (c *Client) CreateLimit(ctx context.Context, accountID string, l Limit) error {
	n, err := l.Amount.cents()
	if err != nil {
		return err
	}
	params := cfbilling.SpendPolicyNewParams{AccountID: cloudflare.F(accountID), Action: cloudflare.F(cfbilling.SpendPolicyNewParamsAction(actionOf(l))), Enabled: cloudflare.F(l.Enabled), Name: cloudflare.F(l.Name),
		ProductID: cloudflare.F(cfbilling.SpendPolicyNewParamsProductID(l.Product)), ThresholdCents: cloudflare.F(n)}
	if l.Email != "" {
		params.NotificationEmail = cloudflare.F(l.Email)
	}
	_, err = c.limits.New(ctx, params, session.Once())
	return err
}

// UpdateLimit makes the limit with l's ID the way l is, or returns ErrChanged when Cloudflare has another version of it than l's. More than what the period has cost, or a limit that is not enabled, lets a stopped product work again.
func (c *Client) UpdateLimit(ctx context.Context, accountID string, l Limit) error {
	_, err := c.updateLimit(ctx, accountID, l)
	return err
}

// updateLimit is UpdateLimit, and returns the version it made.
func (c *Client) updateLimit(ctx context.Context, accountID string, l Limit) (int64, error) {
	n, err := l.Amount.cents()
	if err != nil {
		return 0, err
	}
	params := cfbilling.SpendPolicyUpdateParams{AccountID: cloudflare.F(accountID), IfMatch: cloudflare.F(strconv.FormatInt(l.Version, 10)), Action: cloudflare.F(cfbilling.SpendPolicyUpdateParamsAction(actionOf(l))), Enabled: cloudflare.F(l.Enabled), Name: cloudflare.F(l.Name),
		ProductID: cloudflare.F(cfbilling.SpendPolicyUpdateParamsProductID(l.Product)), ThresholdCents: cloudflare.F(n)}
	if l.Email != "" {
		params.NotificationEmail = cloudflare.F(l.Email)
	}
	// Sent again after its answer was lost, it would meet the version it made itself.
	saved, err := c.limits.Update(ctx, l.ID, params, session.Once())
	if err != nil {
		return 0, changed(err)
	}
	return saved.Version, nil
}

// DeleteLimit deletes l, or returns ErrChanged when Cloudflare has another version of it than l's. A product it stopped works again.
func (c *Client) DeleteLimit(ctx context.Context, accountID string, l Limit) error {
	_, err := c.limits.Delete(ctx, l.ID, cfbilling.SpendPolicyDeleteParams{AccountID: cloudflare.F(accountID), IfMatch: cloudflare.F(strconv.FormatInt(l.Version, 10))})
	return changed(session.Gone(err))
}

// changed is err, or ErrChanged for Cloudflare's answer to an outdated version.
func changed(err error) error {
	if refused, ok := errors.AsType[*cloudflare.Error](err); ok && refused.StatusCode == http.StatusPreconditionFailed {
		return ErrChanged
	}
	return err
}

const budgetAlert = "billing_budget_alert"

func budgetOf(p *alerting.Policy) Budget {
	b := Budget{ID: p.ID, Name: p.Name, Enabled: p.Enabled, Services: len(p.Mechanisms.Webhooks)+len(p.Mechanisms.Pagerduty) > 0}
	if len(p.Filters.TotalSpendDollars) > 0 {
		b.Amount, _ = dollars(p.Filters.TotalSpendDollars[0], 9)
	}
	for _, m := range p.Mechanisms.Email {
		b.Emails = append(b.Emails, m.ID)
	}
	return b
}

// Budgets returns the account's budget alerts, by name. They are among its notifications, and need their permission rather than that of billing.
func (c *Client) Budgets(ctx context.Context, accountID string) ([]Budget, error) {
	found, err := session.All(ctx, c.alerts.ListAutoPaging(ctx, alerting.PolicyListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	var list []Budget
	for i := range found {
		if found[i].AlertType == budgetAlert {
			list = append(list, budgetOf(&found[i]))
		}
	}
	slices.SortStableFunc(list, func(a, b Budget) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// filter is b's amount as an alert has it.
func (b Budget) filter() alerting.PolicyFilterParam {
	return alerting.PolicyFilterParam{TotalSpendDollars: cloudflare.F([]string{b.Amount.decimal()})}
}

func (b Budget) emails() []alerting.MechanismEmailParam {
	list := make([]alerting.MechanismEmailParam, len(b.Emails))
	for i, address := range b.Emails {
		list[i].ID = cloudflare.F(address)
	}
	return list
}

// CreateBudget makes b, whose ID does not matter.
func (c *Client) CreateBudget(ctx context.Context, accountID string, b Budget) error {
	_, err := c.alerts.New(ctx, alerting.PolicyNewParams{AccountID: cloudflare.F(accountID), AlertType: cloudflare.F(alerting.PolicyNewParamsAlertType(budgetAlert)), Name: cloudflare.F(b.Name), Enabled: cloudflare.F(b.Enabled),
		Filters: cloudflare.F(b.filter()), Mechanisms: cloudflare.F(alerting.MechanismParam{Email: cloudflare.F(b.emails())})}, session.Once())
	return err
}

// UpdateBudget makes the budget that was old the way next is, or returns ErrChanged when it is not as old anymore. What else the alert has stays, such as its description and the webhooks it calls.
func (c *Client) UpdateBudget(ctx context.Context, accountID string, old, next Budget) error {
	now, err := c.alerts.Get(ctx, old.ID, alerting.PolicyGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return err
	}
	if b := budgetOf(now); b.Name != old.Name || b.Amount != old.Amount || b.Enabled != old.Enabled || !slices.Equal(b.Emails, old.Emails) {
		return ErrChanged
	}
	told := alerting.MechanismParam{Email: cloudflare.F(next.emails())}
	if list := now.Mechanisms.Webhooks; len(list) > 0 {
		hooks := make([]alerting.MechanismWebhookParam, len(list))
		for i := range list {
			hooks[i].ID = cloudflare.F(list[i].ID)
		}
		told.Webhooks = cloudflare.F(hooks)
	}
	if list := now.Mechanisms.Pagerduty; len(list) > 0 {
		services := make([]alerting.MechanismPagerdutyParam, len(list))
		for i := range list {
			services[i].ID = cloudflare.F(list[i].ID)
		}
		told.Pagerduty = cloudflare.F(services)
	}
	params := alerting.PolicyUpdateParams{AccountID: cloudflare.F(accountID), AlertType: cloudflare.F(alerting.PolicyUpdateParamsAlertType(budgetAlert)), Name: cloudflare.F(next.Name), Description: cloudflare.F(now.Description),
		Enabled: cloudflare.F(next.Enabled), Filters: cloudflare.F(next.filter()), Mechanisms: cloudflare.F(told)}
	if now.AlertInterval != "" {
		params.AlertInterval = cloudflare.F(now.AlertInterval)
	}
	_, err = c.alerts.Update(ctx, old.ID, params)
	return err
}

// DeleteBudget deletes a budget.
func (c *Client) DeleteBudget(ctx context.Context, accountID, id string) error {
	_, err := c.alerts.Delete(ctx, id, alerting.PolicyDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}
