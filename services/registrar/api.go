// Package registrar shows the domains an account registered with Cloudflare, says whether they renew by themselves, and finds and registers others: Client for a program's own use, View for an app's screen.
package registrar

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cfregistrar "github.com/cloudflare/cloudflare-go/v7/registrar"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Status is where a registration stands.
type Status string

const (
	Active Status = "active"
	// Registering and Transferring are on their way to the account.
	Registering  Status = "registration_pending"
	Transferring Status = "transfer_pending"
	// Expired can still be renewed as usual, and Suspended is one the registry took off the Internet.
	Expired   Status = "expired"
	Suspended Status = "suspended"
	// Redemption can only be restored, for a fee most registries ask beside the renewal, and Deleting is lost.
	Redemption Status = "redemption_period"
	Deleting   Status = "pending_delete"
)

// Domain is a domain registered with Cloudflare.
type Domain struct {
	Name   string
	Status Status
	// Registered and Expires may be zero while the domain is Registering or Transferring.
	Registered, Expires time.Time
	// AutoRenew has Cloudflare renew the domain, and charge for it, from 30 days before it expires.
	AutoRenew bool
	// Locked keeps the domain from being transferred to another registrar.
	Locked bool
	// Private keeps the contacts out of public WHOIS answers.
	Private bool
}

// Role is what a contact is to a domain.
type Role string

const (
	Registrant    Role = "registrant"
	Administrator Role = "administrator"
	Technical     Role = "technical"
	Billing       Role = "billing"
)

// Contact is who the registry knows a domain by. It is personal: keep it out of logs.
type Contact struct {
	// Roles are all this contact has.
	Roles                                    []Role
	Name, Organization, Email, Phone, Fax    string
	Street, City, State, PostalCode, Country string
}

// Reason is why a domain cannot be registered here.
type Reason string

const (
	// Taken is registered already, or kept back by its registry.
	Taken Reason = "domain_unavailable"
	// Premium costs more than its extension's others, which the API does not sell.
	Premium Reason = "domain_premium"
	// DashboardOnly has an extension that Cloudflare sells in its dashboard alone.
	DashboardOnly Reason = "extension_not_supported_via_api"
	// Unsupported has an extension Cloudflare does not sell.
	Unsupported Reason = "extension_not_supported"
	// Closed has an extension whose registry takes no new domains.
	Closed Reason = "extension_disallows_registration"
)

// Offer is a domain that is for sale, or the Reason it is not.
type Offer struct {
	Name string
	// Available can be registered through the API.
	Available bool
	Reason    Reason
	// Price is what the first year costs and Renewal each one after it, in Currency, such as USD. They are decimals as Cloudflare writes them, and empty for most domains that are not Available.
	Price, Renewal, Currency string
}

// ErrPending is a change that Cloudflare took and is still making.
var ErrPending = errors.New("Cloudflare is still making this change")

// Failure is a change that Cloudflare took and could not make.
type Failure struct{ Code, Message string }

func (f *Failure) Error() string {
	return cmp.Or(f.Message, f.Code, "Cloudflare could not make this change")
}

// Client reads and changes the registrations of accounts, and looks for domains to register.
type Client struct {
	session   *session.Session
	registrar *cfregistrar.RegistrarService
}

// waits are the pauses between looks at a change that takes longer than its request.
var waits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, registrar: cfregistrar.NewRegistrarService(s.Options()...)}
}

func domainOf(r *cfregistrar.Registration) Domain {
	return Domain{Name: r.DomainName, Status: Status(r.Status), Registered: r.CreatedAt, Expires: r.ExpiresAt, AutoRenew: r.AutoRenew, Locked: r.Locked, Private: r.PrivacyMode == cfregistrar.RegistrationPrivacyModeRedaction}
}

// List returns the account's domains, the next to expire first.
func (c *Client) List(ctx context.Context, accountID string) ([]Domain, error) {
	found, err := session.All(ctx, c.registrar.Registrations.ListAutoPaging(ctx, cfregistrar.RegistrationListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(50))}))
	if err != nil {
		return nil, err
	}
	list := make([]Domain, len(found))
	for i := range found {
		list[i] = domainOf(&found[i])
	}
	slices.SortStableFunc(list, func(a, b Domain) int { return cmp.Or(a.Expires.Compare(b.Expires), strings.Compare(a.Name, b.Name)) })
	return list, nil
}

// Get returns the domain name.
func (c *Client) Get(ctx context.Context, accountID, name string) (Domain, error) {
	r, err := c.registrar.Registrations.Get(ctx, name, cfregistrar.RegistrationGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Domain{}, err
	}
	return domainOf(r), nil
}

// SetAutoRenew has Cloudflare renew the domain by itself, or not, and returns the domain once that is so. Turning it on lets Cloudflare charge the account, at the price of that day. A change that takes longer than about half a minute returns ErrPending, and one Cloudflare could not make a *Failure.
func (c *Client) SetAutoRenew(ctx context.Context, accountID, name string, on bool) (Domain, error) {
	w, err := c.registrar.Registrations.Edit(ctx, name, cfregistrar.RegistrationEditParams{AccountID: sdk.String(accountID), AutoRenew: sdk.Bool(on)})
	if err == nil {
		w, err = settled(ctx, w, func() (*cfregistrar.WorkflowStatus, error) {
			return c.registrar.UpdateStatus.Get(ctx, name, cfregistrar.UpdateStatusGetParams{AccountID: sdk.String(accountID)})
		})
	}
	switch {
	case err != nil:
		return Domain{}, err
	case w.State == cfregistrar.WorkflowStatusStateFailed:
		return Domain{}, &Failure{Code: w.Error.Code, Message: w.Error.Message}
	case w.State != cfregistrar.WorkflowStatusStateSucceeded:
		return Domain{}, ErrPending
	}
	return c.Get(ctx, accountID, name)
}

// settled is w once it no longer goes on by itself, or as look last found it after all waits.
func settled(ctx context.Context, w *cfregistrar.WorkflowStatus, look func() (*cfregistrar.WorkflowStatus, error)) (*cfregistrar.WorkflowStatus, error) {
	var err error
	for _, wait := range waits {
		if err != nil || w == nil || w.State != cfregistrar.WorkflowStatusStatePending && w.State != cfregistrar.WorkflowStatusStateInProgress && w.State != cfregistrar.WorkflowStatusStateBlocked {
			break
		}
		if err = pause(ctx, wait); err == nil {
			w, err = look()
		}
	}
	return w, err
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// card is a contact as Cloudflare answers it.
type card struct {
	Email, Phone, Fax string
	Postal            struct {
		Name, Organization string
		Address            struct {
			Street, City, State string
			PostalCode          string `json:"postal_code"`
			Country             string `json:"country_code"`
		}
	} `json:"postal_info"`
}

// Contacts returns who the domain is registered to, the registrant first. One that has several roles is there once.
func (c *Client) Contacts(ctx context.Context, accountID, name string) ([]Contact, error) {
	var found struct{ Contacts map[Role]card }
	// The API's reference has this request, and the SDK does not yet.
	if err := c.session.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/registrar/registrations/"+url.PathEscape(name)+"/contacts", nil, nil, &found); err != nil {
		return nil, err
	}
	var cards []card
	var list []Contact
	for _, role := range []Role{Registrant, Administrator, Technical, Billing} {
		of := found.Contacts[role]
		if of == (card{}) {
			continue
		}
		i := slices.Index(cards, of)
		if i < 0 {
			i = len(cards)
			cards = append(cards, of)
			p, a := of.Postal, of.Postal.Address
			list = append(list, Contact{Name: p.Name, Organization: p.Organization, Email: of.Email, Phone: of.Phone, Fax: of.Fax, Street: a.Street, City: a.City, State: a.State, PostalCode: a.PostalCode, Country: a.Country})
		}
		list[i].Roles = append(list[i].Roles, role)
	}
	return list, nil
}

// MaxQuery is how many characters Search takes, and MaxCheck how many domains Check does.
const (
	MaxQuery = 100
	MaxCheck = 20
)

// Search suggests up to 50 domains for a word, a phrase or a domain, the best first. Cloudflare answers from what it knew a while ago, and leaves out the extensions its API does not sell: Check says what holds now.
func (c *Client) Search(ctx context.Context, accountID, query string) ([]Offer, error) {
	found, err := c.registrar.Search(ctx, cfregistrar.RegistrarSearchParams{AccountID: sdk.String(accountID), Q: sdk.String(query), Limit: sdk.Int(int64(50))})
	if err != nil {
		return nil, err
	}
	list := make([]Offer, len(found.Domains))
	for i, d := range found.Domains {
		list[i] = offer(d.Name, d.Registrable, string(d.Tier), string(d.Reason), d.Pricing.RegistrationCost, d.Pricing.RenewalCost, d.Pricing.Currency)
	}
	return list, nil
}

// codeNoDomains is the code of Cloudflare's refusal to check names none of which is a domain's. One among others is left out of the answer instead.
const codeNoDomains = 1008

// Check asks the registries whether up to MaxCheck domains can be registered now, and for how much. It registers none. A name that is no domain's is missing from the answer.
func (c *Client) Check(ctx context.Context, accountID string, names ...string) ([]Offer, error) {
	params := cfregistrar.RegistrarCheckParams{AccountID: sdk.String(accountID)}
	params.Domains.Value, params.Domains.Present = names, true
	found, err := c.registrar.Check(ctx, params)
	if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == codeNoDomains }) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list := make([]Offer, len(found.Domains))
	for i, d := range found.Domains {
		list[i] = offer(d.Name, d.Registrable, string(d.Tier), string(d.Reason), d.Pricing.RegistrationCost, d.Pricing.RenewalCost, d.Pricing.Currency)
	}
	return list, nil
}

func offer(name string, registrable bool, tier, reason, price, renewal, currency string) Offer {
	o := Offer{Name: name, Available: registrable, Reason: Reason(reason), Price: price, Renewal: renewal, Currency: currency}
	if tier == string(cfregistrar.RegistrarCheckResponseDomainsTierPremium) {
		// Cloudflare can call one registrable, and asks not to register it all the same.
		o.Available, o.Reason = false, Premium
	}
	return o
}
