// Package account shows and changes an account's own settings, the signed-in user's profile, and which accounts they are in or invited to: Client for a program's own use, View for an app's screen.
package account

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/memberships"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/user"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Account is an account with its settings.
type Account struct {
	ID, Name string
	// Type is "standard" or "enterprise".
	Type    string
	Created time.Time
	// Organization is the name of the organization the account belongs to, empty for one on its own.
	Organization string
	// AbuseContact gets the reports of abuse. Without one a Super Administrator does.
	AbuseContact string
	// TwoFactor is whether every member has to sign in with a second factor.
	TwoFactor bool
}

// nameLimit is the longest name Cloudflare takes for an account, in bytes.
const nameLimit = 65

// ValidName reports whether an account can be called name.
func ValidName(name string) bool { return strings.TrimSpace(name) != "" && len(name) <= nameLimit }

// Profile is what Cloudflare knows of the signed-in user.
type Profile struct {
	ID, Email           string
	FirstName, LastName string
	Country             string
	Phone               string
	PostalCode          string
	// TwoFactor is whether they sign in with a second factor, and Required whether one of their accounts demands it.
	TwoFactor, Required bool
}

// Name is the user's full name, empty when they gave none.
func (p Profile) Name() string { return strings.TrimSpace(p.FirstName + " " + p.LastName) }

// The longest texts Cloudflare takes for a profile.
const (
	maxName    = 60
	maxCountry = 30
	maxPhone   = 20
	maxPostal  = 20
)

// Membership is an account the signed-in user is in.
type Membership struct {
	ID, AccountID, Account string
	// Roles are the names of the user's.
	Roles []string
	// API is whether the user may use the API there, nil where Cloudflare does not say, as outside Enterprise.
	API *bool
}

// Invitation asks the signed-in user into an account.
type Invitation struct {
	AccountID, Account string
	Roles              []string
	// From is the address of who sent it. It is empty, and Sent and Expires zero, where Cloudflare does not say.
	From          string
	Sent, Expires time.Time
	// TwoFactor is whether the account takes only users who sign in with a second factor.
	TwoFactor bool

	// membership and invite are its two IDs, of which it may have one.
	membership, invite string
}

// ID tells the invitation from the others.
func (i Invitation) ID() string { return i.membership + i.invite }

// Client reads and changes an account's settings and the signed-in user.
type Client struct {
	accounts    *accounts.AccountService
	users       *user.UserService
	invites     *user.InviteService
	memberships *memberships.MembershipService
}

// NewClient returns a client sending its requests as s. What is the user's takes a user's token or global key: a token of the account's own is no user.
func NewClient(s *session.Session) *Client {
	return &Client{accounts: accounts.NewAccountService(s.Options()...), users: user.NewUserService(s.Options()...), invites: user.NewInviteService(s.Options()...), memberships: memberships.NewMembershipService(s.Options()...)}
}

func accountOf(a *accounts.Account) Account {
	return Account{ID: a.ID, Name: a.Name, Type: string(a.Type), Created: a.CreatedOn, Organization: a.ManagedBy.ParentOrgName, AbuseContact: a.Settings.AbuseContactEmail, TwoFactor: a.Settings.EnforceTwofactor}
}

// Account returns the account id with its settings.
func (c *Client) Account(ctx context.Context, id string) (Account, error) {
	a, err := c.accounts.Get(ctx, accounts.AccountGetParams{AccountID: sdk.String(id)})
	if err != nil {
		return Account{}, err
	}
	return accountOf(a), nil
}

// UpdateAccount reads the account again, has change edit its name, abuse contact and two-factor rule and saves the result, so what was changed elsewhere in the meantime stays. An error of change saves nothing.
func (c *Client) UpdateAccount(ctx context.Context, id string, change func(*Account) error) (Account, error) {
	old, err := c.Account(ctx, id)
	if err != nil {
		return Account{}, err
	}
	a := old
	if err := change(&a); err != nil {
		return Account{}, err
	}
	// A rule the request leaves out goes back to its default, which is off.
	settings := accounts.AccountSettingsParam{EnforceTwofactor: sdk.Bool(a.TwoFactor)}
	if a.AbuseContact != "" || old.AbuseContact != "" {
		settings.AbuseContactEmail = sdk.String(a.AbuseContact)
	}
	param := accounts.AccountParam{ID: sdk.String(id), Name: sdk.String(a.Name)}
	param.Settings.Value, param.Settings.Present = settings, true
	saved, err := c.accounts.Update(ctx, accounts.AccountUpdateParams{AccountID: sdk.String(id), Account: param})
	if err != nil {
		return Account{}, err
	}
	return accountOf(saved), nil
}

// Profile returns the signed-in user's.
func (c *Client) Profile(ctx context.Context) (Profile, error) {
	u, err := c.users.Get(ctx)
	if err != nil {
		return Profile{}, err
	}
	return Profile{ID: u.ID, Email: u.Email, FirstName: u.FirstName, LastName: u.LastName, Country: u.Country, Phone: u.Telephone, PostalCode: u.Zipcode, TwoFactor: u.TwoFactorAuthenticationEnabled, Required: u.TwoFactorAuthenticationLocked}, nil
}

// UpdateProfile saves what of the name, country, phone number and postal code differs between old and next. The address and the password change only in Cloudflare's dashboard.
func (c *Client) UpdateProfile(ctx context.Context, old, next Profile) (Profile, error) {
	var changes []option.RequestOption
	for _, f := range [][3]string{{"first_name", old.FirstName, next.FirstName}, {"last_name", old.LastName, next.LastName}, {"country", old.Country, next.Country}, {"telephone", old.Phone, next.Phone}, {"zipcode", old.PostalCode, next.PostalCode}} {
		switch field, was, text := f[0], f[1], f[2]; text {
		case was:
		case "":
			changes = append(changes, option.WithJSONSet(field, nil))
		default:
			changes = append(changes, option.WithJSONSet(field, text))
		}
	}
	u, err := c.users.Edit(ctx, user.UserEditParams{}, changes...)
	if err != nil {
		return Profile{}, err
	}
	return Profile{ID: u.ID, Email: u.Email, FirstName: u.FirstName, LastName: u.LastName, Country: u.Country, Phone: u.Telephone, PostalCode: u.Zipcode, TwoFactor: u.TwoFactorAuthenticationEnabled, Required: u.TwoFactorAuthenticationLocked}, nil
}

// Memberships returns the accounts the signed-in user is in, and the invitations they have not answered, both by the accounts' names.
func (c *Client) Memberships(ctx context.Context) ([]Membership, []Invitation, error) {
	found, err := session.All(ctx, c.memberships.ListAutoPaging(ctx, memberships.MembershipListParams{PerPage: sdk.Float(50.0)}))
	if err != nil {
		return nil, nil, err
	}
	invites, err := session.All(ctx, c.invites.ListAutoPaging(ctx))
	if err != nil {
		return nil, nil, err
	}
	var in []Membership
	var asked []Invitation
	for _, m := range found {
		switch m.Status {
		case memberships.MembershipStatusAccepted:
			one := Membership{ID: m.ID, AccountID: m.Account.ID, Account: m.Account.Name, Roles: m.Roles}
			if !m.JSON.APIAccessEnabled.IsNull() {
				one.API = &m.APIAccessEnabled
			}
			in = append(in, one)
		case memberships.MembershipStatusPending:
			asked = append(asked, Invitation{AccountID: m.Account.ID, Account: m.Account.Name, Roles: m.Roles, TwoFactor: m.Account.Settings.EnforceTwofactor, membership: m.ID})
		}
	}
	for _, i := range invites {
		if i.Status != user.InviteStatusPending || slices.ContainsFunc(in, func(m Membership) bool { return m.AccountID == i.OrganizationID }) {
			continue
		}
		// A membership that waits for its answer and an invite are one invitation, told of twice.
		at := slices.IndexFunc(asked, func(o Invitation) bool { return o.AccountID == i.OrganizationID })
		if at < 0 {
			at = len(asked)
			asked = append(asked, Invitation{AccountID: i.OrganizationID, Account: i.OrganizationName, Roles: i.Roles, invite: i.ID})
		}
		asked[at].From, asked[at].Sent, asked[at].Expires = i.InvitedBy, i.InvitedOn, i.ExpiresOn
		asked[at].TwoFactor = asked[at].TwoFactor || i.OrganizationIsEnforcingTwofactor
	}
	slices.SortStableFunc(in, func(a, b Membership) int {
		return strings.Compare(strings.ToLower(a.Account), strings.ToLower(b.Account))
	})
	slices.SortStableFunc(asked, func(a, b Invitation) int {
		return strings.Compare(strings.ToLower(a.Account), strings.ToLower(b.Account))
	})
	return in, asked, nil
}

// Answer accepts the invitation i or declines it.
func (c *Client) Answer(ctx context.Context, i Invitation, accept bool) error {
	if i.membership != "" {
		status := memberships.MembershipUpdateParamsStatusRejected
		if accept {
			status = memberships.MembershipUpdateParamsStatusAccepted
		}
		params := memberships.MembershipUpdateParams{}
		params.Status.Value, params.Status.Present = status, true
		_, err := c.memberships.Update(ctx, i.membership, params)
		return err
	}
	status := user.InviteEditParamsStatusRejected
	if accept {
		status = user.InviteEditParamsStatusAccepted
	}
	req := user.InviteEditParams{}
	req.Status.Value, req.Status.Present = status, true
	_, err := c.invites.Edit(ctx, i.invite, req)
	return err
}

// Leave takes the signed-in user out of the account of the membership id.
func (c *Client) Leave(ctx context.Context, id string) error {
	_, err := c.memberships.Delete(ctx, id)
	return session.Gone(err)
}
