package registrar

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	cfregistrar "github.com/cloudflare/cloudflare-go/v7/registrar"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Terms are what an extension asks of a registration.
type Terms struct {
	// MinYears and MaxYears are the terms it takes.
	MinYears, MaxYears int
	// NoPrivacy is an extension whose contacts cannot be kept out of WHOIS.
	NoPrivacy bool
	// More is set when its registry wants to know more than Order holds, such as what the registrant is to the country. Those domains are registered in Cloudflare's dashboard.
	More bool
}

// Terms returns the terms of name's extension.
func (c *Client) Terms(ctx context.Context, accountID, name string) (Terms, error) {
	usual := Terms{MinYears: 1, MaxYears: 10}
	_, extension, _ := strings.Cut(name, ".")
	found, err := c.registrar.Extensions.Get(ctx, extension, cfregistrar.ExtensionGetParams{AccountID: sdk.String(accountID)})
	switch {
	case session.KindOf(err) == session.KindNotFound:
		return usual, nil
	case err != nil:
		return Terms{}, err
	}
	type field struct {
		Minimum, Maximum int
		Required         []string
	}
	var schema struct {
		Properties map[string]field
		Required   []string
	}
	// What cannot be read is as good as not there: Cloudflare checks the order again, and says what is wrong with it.
	if text, err := json.Marshal(found.RegistrationSchema); err != nil || json.Unmarshal(text, &schema) != nil || len(schema.Properties) == 0 {
		return usual, nil
	}
	years := schema.Properties["years"]
	_, privacy := schema.Properties["privacy_mode"]
	more := slices.ContainsFunc(schema.Required, func(key string) bool {
		return !slices.Contains([]string{"domain_name", "years", "auto_renew", "privacy_mode", "contacts"}, key)
	})
	return Terms{MinYears: cmp.Or(years.Minimum, usual.MinYears), MaxYears: cmp.Or(years.Maximum, usual.MaxYears), NoPrivacy: !privacy,
		More: more || len(schema.Properties["contact_extensions"].Required) > 0 || len(schema.Properties["acknowledgements"].Required) > 0}, nil
}

// Order is a domain to register, to the account's default contact and at the cost of its default payment method.
type Order struct {
	// Offer is what the buyer agreed to, as Check returned it: Register buys nothing on other terms.
	Offer Offer
	// Years are 1 to 10.
	Years int
	// AutoRenew has Cloudflare renew the domain, and charge for it, from 30 days before it expires.
	AutoRenew bool
	// Public leaves the contacts in WHOIS, where Cloudflare otherwise redacts them if the extension allows it.
	Public bool
}

// Total is what the order costs in the offer's currency: the first year's price and the renewal's for each year after it. It is empty when Cloudflare gave no price.
func (o Order) Total() string {
	total, ok := new(big.Rat).SetString(o.Offer.Price)
	if !ok || o.Years < 1 {
		return ""
	}
	decimals := func(amount string) int { _, after, _ := strings.Cut(amount, "."); return len(after) }
	places := decimals(o.Offer.Price)
	if o.Years > 1 {
		each, ok := new(big.Rat).SetString(o.Offer.Renewal)
		if !ok {
			return ""
		}
		total.Add(total, each.Mul(each, big.NewRat(int64(o.Years-1), 1)))
		places = max(places, decimals(o.Offer.Renewal))
	}
	return total.FloatString(places)
}

// Stage is how far a registration has come.
type Stage int

const (
	// Working goes on by itself.
	Working Stage = iota
	// Blocked waits for the registry.
	Blocked
	// NeedsYou waits for the buyer: see Action.
	NeedsYou
	// Done is a domain that is the account's.
	Done
)

// ConfirmEmail is the Action of a registration whose registrant is to confirm the address SentTo.
const ConfirmEmail = "registrant_email_confirmation_pending"

// Purchase is a registration that Cloudflare took.
type Purchase struct {
	Stage Stage
	// Action is what the buyer is to do, as Cloudflare names it, and SentTo where it wrote about it, with most of the address left out.
	Action, SentTo string
}

// ChangedError is an order that was not sent, since Offer is what holds now.
type ChangedError struct{ Offer Offer }

func (e *ChangedError) Error() string {
	if !e.Offer.Available {
		return e.Offer.Name + " can no longer be registered"
	}
	return "the price of " + e.Offer.Name + " changed"
}

var (
	// ErrNotRegistered is an order whose answer was lost, for a domain that was not registered.
	ErrNotRegistered = errors.New("the domain is not registered")
	// ErrUnsure is an order whose answer was lost, when Cloudflare did not say either what became of it, or says that it went through and does not have the domain yet. Look tells later; until then the domain may have been bought.
	ErrUnsure = errors.New("Cloudflare did not say whether the domain was registered")
)

// Register buys the domain of o, which cannot be undone. It asks first whether the offer still holds, and returns a *ChangedError without buying when it does not. The order is sent once. When its answer is lost, Register looks for what became of it, and returns ErrNotRegistered or ErrUnsure when it finds nothing. A registration that is under way already is returned and not ordered again, and one that Cloudflare could not make is a *Failure. It takes up to about a minute; a Purchase that is not Done by then goes on without it.
func (c *Client) Register(ctx context.Context, accountID string, o Order) (Purchase, error) {
	before, err := c.registration(ctx, accountID, o.Offer.Name)
	if err != nil {
		return Purchase{}, err
	}
	if before != nil && !over(before) {
		return purchase(before)
	}
	now, err := c.Check(ctx, accountID, o.Offer.Name)
	switch {
	case err != nil:
		return Purchase{}, err
	case len(now) == 0:
		return Purchase{}, &ChangedError{Offer{Name: o.Offer.Name}}
	case now[0] != o.Offer || !o.Offer.Available || o.Total() == "":
		return Purchase{}, &ChangedError{now[0]}
	}
	params := cfregistrar.RegistrationNewParams{AccountID: sdk.String(accountID), DomainName: sdk.String(o.Offer.Name), Years: sdk.Int(int64(o.Years)), AutoRenew: sdk.Bool(o.AutoRenew)}
	if o.Public {
		params.PrivacyMode.Value, params.PrivacyMode.Present = cfregistrar.RegistrationNewParamsPrivacyModeOff, true
	}
	w, err := c.registrar.Registrations.New(ctx, params, session.Once())
	if err == nil {
		w, err = settled(ctx, w, func() (*cfregistrar.WorkflowStatus, error) { return c.registration(ctx, accountID, o.Offer.Name) })
		if err == nil && w != nil {
			return purchase(w)
		}
		// It was taken, and only a look at it failed.
		return Purchase{Stage: Working}, nil
	}
	if e, ok := session.AsAPIError(err); ok && e.Status < http.StatusInternalServerError {
		return Purchase{}, err
	}
	var old time.Time
	if before != nil {
		old = before.CreatedAt
	}
	var found Purchase
	for _, wait := range waits {
		if pause(ctx, wait) != nil {
			return Purchase{}, ErrUnsure
		}
		if found, err = c.look(ctx, accountID, o.Offer.Name, old); err == nil {
			return found, nil
		}
		if _, failed := errors.AsType[*Failure](err); failed {
			return Purchase{}, err
		}
	}
	if !errors.Is(err, ErrNotRegistered) {
		err = ErrUnsure
	}
	return Purchase{}, err
}

// Look says what became of the registration of name: a Purchase, a *Failure, or ErrNotRegistered when there is none.
func (c *Client) Look(ctx context.Context, accountID, name string) (Purchase, error) {
	return c.look(ctx, accountID, name, time.Time{})
}

// look is Look leaving out the registration made at old, which another order was for.
func (c *Client) look(ctx context.Context, accountID, name string, old time.Time) (Purchase, error) {
	w, err := c.registration(ctx, accountID, name)
	if err != nil {
		return Purchase{}, err
	}
	if w != nil && !old.IsZero() && w.CreatedAt.Equal(old) {
		w = nil
	}
	if w != nil && w.State != cfregistrar.WorkflowStatusStateSucceeded {
		return purchase(w)
	}
	// Whether the domain is there says more than an answer that may be of another year.
	switch _, err = c.Get(ctx, accountID, name); {
	case session.KindOf(err) == session.KindNotFound && w != nil:
		return Purchase{}, ErrUnsure
	case session.KindOf(err) == session.KindNotFound:
		return Purchase{}, ErrNotRegistered
	case err != nil:
		return Purchase{}, err
	}
	return Purchase{Stage: Done}, nil
}

// Underway returns the registration of name that is not over yet, nil when there is none.
func (c *Client) Underway(ctx context.Context, accountID, name string) (*Purchase, error) {
	w, err := c.registration(ctx, accountID, name)
	if err != nil || w == nil || over(w) {
		return nil, err
	}
	p, err := purchase(w)
	return &p, err
}

// registration is the last registration of name, nil when there was none.
func (c *Client) registration(ctx context.Context, accountID, name string) (*cfregistrar.WorkflowStatus, error) {
	w, err := c.registrar.RegistrationStatus.Get(ctx, name, cfregistrar.RegistrationStatusGetParams{AccountID: sdk.String(accountID)})
	// The API's reference has the words of this refusal and not its status.
	if e, ok := session.AsAPIError(err); ok && (e.Status == http.StatusNotFound || slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return strings.HasPrefix(p.Message, "No workflow found") })) {
		return nil, nil
	}
	return w, err
}

// over reports whether nothing more comes of w.
func over(w *cfregistrar.WorkflowStatus) bool {
	return w.Completed || w.State == cfregistrar.WorkflowStatusStateSucceeded || w.State == cfregistrar.WorkflowStatusStateFailed
}

func purchase(w *cfregistrar.WorkflowStatus) (Purchase, error) {
	p := Purchase{Stage: Working}
	switch w.State {
	case cfregistrar.WorkflowStatusStateSucceeded:
		p.Stage = Done
	case cfregistrar.WorkflowStatusStateFailed:
		return Purchase{}, &Failure{Code: w.Error.Code, Message: w.Error.Message}
	case cfregistrar.WorkflowStatusStateBlocked:
		p.Stage = Blocked
	case cfregistrar.WorkflowStatusStateActionRequired:
		p.Stage = NeedsYou
		p.Action, _ = w.Context["action"].(string)
		p.SentTo, _ = w.Context["confirmation_sent_to"].(string)
	}
	return p, nil
}
