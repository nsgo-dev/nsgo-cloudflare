// Package members shows who is in an account and what they may do there, invites people, changes their roles and removes them: Client for a program's own use, View for an app's screen.
package members

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/iam"
	"github.com/cloudflare/cloudflare-go/v7/shared"
	"github.com/cloudflare/cloudflare-go/v7/user"
	"github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Status is how far a member has come into the account.
type Status string

const (
	// Pending has an invitation they have not answered yet, and Rejected one they declined: both have no access. Accepted is in.
	Pending  Status = "pending"
	Rejected Status = "rejected"
	Accepted Status = "accepted"
)

// Member is a person in an account, or invited to it.
type Member struct {
	// ID names them in this account alone, and UserID as the same person in every one.
	ID, UserID          string
	Email               string
	FirstName, LastName string
	Status              Status
	// TwoFactor is whether they sign in with a second factor.
	TwoFactor bool
	// Policies are what they may do. An account's user groups may allow them more.
	Policies []Policy
}

// Name is what the member is called, their address when they gave no name.
func (m Member) Name() string {
	if name := strings.TrimSpace(m.FirstName + " " + m.LastName); name != "" {
		return name
	}
	return m.Email
}

// Roles are the member's on anything, each once.
func (m Member) Roles() []Role { return m.roles(func(Policy) bool { return true }) }

// AccountRoles are the member's on the whole account, which Client.SetRoles changes.
func (m Member) AccountRoles() []Role { return m.roles(Policy.Whole) }

func (m Member) roles(on func(Policy) bool) []Role {
	var list []Role
	for _, p := range m.Policies {
		for _, r := range p.Roles {
			if !p.Deny && on(p) && !holds(list, r.ID) {
				list = append(list, r)
			}
		}
	}
	return list
}

// Super reports whether the member can do everything in the account, managing its members included.
func (m Member) Super() bool { return slices.ContainsFunc(m.AccountRoles(), Role.Super) }

// kept are the policies SetRoles leaves as they are.
func (m Member) kept() []Policy {
	return slices.DeleteFunc(slices.Clone(m.Policies), func(p Policy) bool { return !p.Deny && p.Whole() })
}

func holds(roles []Role, id string) bool {
	return slices.ContainsFunc(roles, func(r Role) bool { return r.ID == id })
}

// Policy allows a member some roles on some of the account, or denies them.
type Policy struct {
	ID     string
	Deny   bool
	Roles  []Role
	Scopes []Scope
}

// Whole reports whether the policy is about the whole account.
func (p Policy) Whole() bool {
	return len(p.Scopes) > 0 && !slices.ContainsFunc(p.Scopes, func(s Scope) bool { return !s.whole() })
}

const (
	accountKey = "com.cloudflare.api.account"
	zoneKey    = accountKey + ".zone"
	// everything is the object of a scope that is all of its key.
	everything = "*"
)

// Scope is a named part of an account, which Cloudflare calls a resource group.
type Scope struct {
	ID, Name string
	// Key is what it is a part of, such as com.cloudflare.api.account.023e105f4ecef8ad9ca31a8372d0c353.
	Key string
	// Objects are what is in it: "*" for all of Key, or names such as com.cloudflare.api.account.zone.372e67954025e0ba6aaa6d586b9e0b59.
	Objects []string
}

// whole reports whether s is the account rather than a part of it: a key with more to it than the account's ID names something narrower, all of which is not the account.
func (s Scope) whole() bool {
	id := strings.TrimPrefix(s.Key, accountKey+".")
	return slices.Contains(s.Objects, everything) && (s.Key == "" || id != s.Key && !strings.Contains(id, "."))
}

// Role is what a member can be allowed, which Cloudflare calls a permission group. Its ID is that of the group, not the one the older list of an account's roles has.
type Role struct {
	ID, Name, Description string
	// Label names the role in every account and language, such as "admin_readonly".
	Label string
	// Deprecated is whether Cloudflare gives it to nobody new.
	Deprecated bool
}

// Super reports whether the role is the one that can do everything.
func (r Role) Super() bool {
	return r.Label == "all_privileges" || r.Label == "" && strings.HasPrefix(r.Name, "Super Administrator")
}

// emailLimit is the longest address Cloudflare takes.
const emailLimit = 90

// ValidEmail reports whether address can be invited.
func ValidEmail(address string) bool {
	a, err := mail.ParseAddress(address)
	_, host, _ := strings.Cut(address, "@")
	return err == nil && a.Address == address && strings.Contains(host, ".") && len(address) <= emailLimit
}

// Client reads and changes the members of accounts.
type Client struct {
	s       *session.Session
	members *accounts.MemberService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{s: s, members: accounts.NewMemberService(s.Options()...)}
}

func memberOf(m *shared.Member) Member {
	out := Member{ID: m.ID, UserID: m.User.ID, Email: m.Email, FirstName: m.User.FirstName, LastName: m.User.LastName, Status: Status(m.Status), TwoFactor: m.User.TwoFactorAuthenticationEnabled}
	if out.Email == "" {
		out.Email = m.User.Email
	}
	for _, p := range m.Policies {
		policy := Policy{ID: p.ID, Deny: p.Access == shared.MemberPoliciesAccessDeny}
		for _, g := range p.PermissionGroups {
			policy.Roles = append(policy.Roles, Role{ID: g.ID, Name: g.Name, Description: g.Meta.Description, Label: g.Meta.Label, Deprecated: g.Meta.Deprecated == "true"})
		}
		for _, g := range p.ResourceGroups {
			scope := Scope{ID: g.ID, Name: g.Name, Key: g.Scope.Key}
			for _, o := range g.Scope.Objects {
				scope.Objects = append(scope.Objects, o.Key)
			}
			policy.Scopes = append(policy.Scopes, scope)
		}
		out.Policies = append(out.Policies, policy)
	}
	if len(m.Policies) == 0 && len(m.Roles) > 0 {
		// Cloudflare may answer with the roles alone, which are on the whole account.
		policy := Policy{Scopes: []Scope{{Objects: []string{everything}}}}
		for _, r := range m.Roles {
			policy.Roles = append(policy.Roles, Role{ID: r.ID, Name: r.Name, Description: r.Description})
		}
		out.Policies = []Policy{policy}
	}
	return out
}

// List returns everyone in the account and everyone invited to it, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Member, error) {
	found, err := session.All(ctx, c.members.ListAutoPaging(ctx, accounts.MemberListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(50.0)}))
	if err != nil {
		return nil, err
	}
	list := make([]Member, len(found))
	for i, m := range found {
		list[i] = memberOf(&m)
	}
	slices.SortStableFunc(list, func(a, b Member) int { return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name())) })
	return list, nil
}

// Get returns the member id.
func (c *Client) Get(ctx context.Context, accountID, id string) (Member, error) {
	m, err := c.members.Get(ctx, id, accounts.MemberGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Member{}, err
	}
	return memberOf(m), nil
}

// Me returns the UserID of the person the session signs in as. A token of an account's own is no person's, and one that may not read its user is refused.
func (c *Client) Me(ctx context.Context) (string, error) {
	me, err := user.NewUserService(c.s.Options()...).Get(ctx)
	if err != nil {
		return "", err
	}
	if me.ID == "" {
		return "", errors.New("Cloudflare did not say who the user is")
	}
	return me.ID, nil
}

// Roles returns what a member of the account can be allowed on all of it, by name. Roles that are for single domains or other parts of it, such as an Access application, are not among them: Cloudflare gives a role on its own kind of scope alone.
func (c *Client) Roles(ctx context.Context, accountID string) ([]Role, error) {
	found, err := session.All(ctx, iam.NewPermissionGroupService(c.s.Options()...).ListAutoPaging(ctx, iam.PermissionGroupListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(50.0)}))
	if err != nil {
		return nil, err
	}
	list := make([]Role, 0, len(found))
	for _, g := range found {
		if g.Meta.Scopes == accountKey || g.Meta.Scopes == "" {
			list = append(list, Role{ID: g.ID, Name: g.Name, Description: g.Meta.Description, Label: g.Meta.Label, Deprecated: g.Meta.Deprecated == "true"})
		}
	}
	slices.SortStableFunc(list, func(a, b Role) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list, nil
}

// whole returns the scope that is the whole account, which every account has.
func (c *Client) whole(ctx context.Context, accountID string) (Scope, error) {
	name := accountKey + "." + accountID
	found, err := session.All(ctx, iam.NewResourceGroupService(c.s.Options()...).ListAutoPaging(ctx, iam.ResourceGroupListParams{AccountID: sdk.String(accountID), Name: sdk.String(name)}))
	if err != nil {
		return Scope{}, err
	}
	for _, g := range found {
		if g.Scope.Key == name && slices.ContainsFunc(g.Scope.Objects, func(o iam.ResourceGroupListResponseScopeObject) bool { return o.Key == everything }) {
			return Scope{ID: g.ID, Name: g.Name, Key: name, Objects: []string{everything}}, nil
		}
	}
	return Scope{}, errors.New("Cloudflare names no resource group for the whole account")
}

// body is policies as a request has them.
func body(policies []Policy) []map[string]any {
	type ref = map[string]string
	list := make([]map[string]any, len(policies))
	for i, p := range policies {
		access, roles, scopes := "allow", make([]ref, len(p.Roles)), make([]ref, len(p.Scopes))
		if p.Deny {
			access = "deny"
		}
		for i, r := range p.Roles {
			roles[i] = ref{"id": r.ID}
		}
		for i, s := range p.Scopes {
			scopes[i] = ref{"id": s.ID}
		}
		list[i] = map[string]any{"access": access, "permission_groups": roles, "resource_groups": scopes}
	}
	return list
}

// Invite sends email an invitation to the account, with roles on all of it once accepted. Someone already in it is refused.
func (c *Client) Invite(ctx context.Context, accountID, email string, roles []Role) (Member, error) {
	whole, err := c.whole(ctx, accountID)
	if err != nil {
		return Member{}, err
	}
	return c.invite(ctx, accountID, email, []Policy{{Roles: roles, Scopes: []Scope{whole}}})
}

func (c *Client) invite(ctx context.Context, accountID, email string, policies []Policy) (Member, error) {
	params := accounts.MemberNewParamsBody{Email: sdk.String(email)}
	params.Policies.Value, params.Policies.Present = body(policies), true
	m, err := c.members.New(ctx, accounts.MemberNewParams{AccountID: sdk.String(accountID), Body: params}, session.Once())
	if err != nil {
		return Member{}, err
	}
	return memberOf(m), nil
}

var (
	// ErrAccepted is InviteAgain's for someone who is in the account by now.
	ErrAccepted = errors.New("the invitation has been accepted")
	// ErrWithdrawn is in InviteAgain's error when the old invitation is gone and no new one was sent.
	ErrWithdrawn = errors.New("the old invitation is withdrawn, and sending the new one failed")
	// ErrNoRoles is InviteAgain's for an invitation without roles of its own, as one into a user group: a new one would be refused, and the old one lost.
	ErrNoRoles = errors.New("the invitation has no roles to send again")
)

// InviteAgain sends someone who has not accepted a new invitation, and returns the member they then are, with another ID. Cloudflare has no request that sends one again, so it withdraws the old one first; calling it again after ErrWithdrawn only sends the new one.
func (c *Client) InviteAgain(ctx context.Context, accountID string, m Member) (Member, error) {
	now, err := c.Get(ctx, accountID, m.ID)
	gone := session.KindOf(err) == session.KindNotFound
	switch {
	case gone:
		now = m
	case err != nil:
		return Member{}, err
	case now.Status == Accepted:
		// Withdrawing it would take away the access they have.
		return Member{}, ErrAccepted
	}
	// What the new invitation needs is there before the old one goes.
	if len(now.Policies) == 0 {
		return Member{}, ErrNoRoles
	}
	policies := slices.Clone(now.Policies)
	for i, p := range policies {
		if p.Whole() && p.Scopes[0].ID == "" {
			whole, err := c.whole(ctx, accountID)
			if err != nil {
				return Member{}, err
			}
			policies[i].Scopes = []Scope{whole}
		}
	}
	if !gone {
		if err := c.Remove(ctx, accountID, m.ID); err != nil {
			return Member{}, err
		}
	}
	again, err := c.invite(ctx, accountID, now.Email, policies)
	if err != nil {
		return Member{}, fmt.Errorf("%w: %w", ErrWithdrawn, err)
	}
	return again, nil
}

// SetRoles reads the member again, has change say their roles on the whole account from those they have, and saves them. What they may do on a part of the account only, and what is denied them, stays. An error of change saves nothing.
func (c *Client) SetRoles(ctx context.Context, accountID, id string, change func(now []Role) ([]Role, error)) (Member, error) {
	now, err := c.Get(ctx, accountID, id)
	if err != nil {
		return Member{}, err
	}
	roles, err := change(now.AccountRoles())
	if err != nil {
		return Member{}, err
	}
	// The request replaces all policies.
	policies := now.kept()
	if len(roles) > 0 {
		whole, err := c.whole(ctx, accountID)
		if err != nil {
			return Member{}, err
		}
		policies = append(policies, Policy{Roles: roles, Scopes: []Scope{whole}})
	}
	params := accounts.MemberUpdateParamsBody{}
	params.Policies.Value, params.Policies.Present = body(policies), true
	m, err := c.members.Update(ctx, id, accounts.MemberUpdateParams{AccountID: sdk.String(accountID), Body: params})
	if err != nil {
		return Member{}, err
	}
	return memberOf(m), nil
}

// Remove takes the member out of the account, or withdraws their invitation.
func (c *Client) Remove(ctx context.Context, accountID, id string) error {
	_, err := c.members.Delete(ctx, id, accounts.MemberDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// ZoneName returns what the domain id is called.
func (c *Client) ZoneName(ctx context.Context, id string) (string, error) {
	z, err := zones.NewZoneService(c.s.Options()...).Get(ctx, zones.ZoneGetParams{ZoneID: sdk.String(id)})
	if err != nil {
		return "", err
	}
	return z.Name, nil
}
