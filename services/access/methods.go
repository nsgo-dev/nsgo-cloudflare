package access

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The types of login methods CreateLoginMethod and UpdateLoginMethod take. Those of the other types list, show and delete, but are edited in Cloudflare's dashboard.
const (
	// OneTimePIN emails a code to the visitor.
	OneTimePIN = "onetimepin"
	Google     = "google"
	GitHub     = "github"
	// OpenID is any provider that speaks OpenID Connect.
	OpenID = "oidc"
	// GoogleWorkspace is of the other types. Rules can be about its groups.
	GoogleWorkspace = "google-apps"
)

// LoginMethod is an identity provider of the account.
type LoginMethod struct {
	ID string
	// Name is what the login page calls it. The code by email may have none.
	Name string
	// Type is one of the types above or another of Cloudflare's names, such as GoogleWorkspace.
	Type string
	// ReadOnly is a method that comes from another account, which nobody can change or delete here.
	ReadOnly bool
	// ClientID is what the provider knows Access by. OneTimePIN has none. The secret that goes with it is only ever written: CreateLoginMethod and UpdateLoginMethod take it.
	ClientID string
	// The rest is of OpenID alone. AuthURL, TokenURL and KeysURL are the provider's addresses to sign in at, for tokens and for the keys they are signed with.
	AuthURL, TokenURL, KeysURL string
	// PKCE protects the exchange of the code for a token.
	PKCE bool
	// EmailClaim is the claim with the visitor's address, empty for "email".
	EmailClaim string
	// Claims are passed on to applications and rules, and Scopes are asked for. Their order means nothing.
	Claims, Scopes []string
	fields         fields
}

// Editable reports whether UpdateLoginMethod takes the method.
func (m LoginMethod) Editable() bool {
	return !m.ReadOnly && slices.Contains([]string{OneTimePIN, Google, GitHub, OpenID}, m.Type)
}

// openIDConfig are the settings LoginMethod holds for OpenID alone.
var openIDConfig = []string{"auth_url", "token_url", "certs_url", "pkce_enabled", "email_claim_name", "claims", "scopes"}

// Settings returns what LoginMethod has no field for, such as the domain of a Google Workspace, by name. UpdateLoginMethod keeps them.
func (m LoginMethod) Settings() []Setting {
	held := []string{"client_id"}
	if m.Type == OpenID {
		held = append(held, openIDConfig...)
	}
	return append(m.config().settings(held...), m.fields.settings("id", "uid", "name", "type", "read_only", "config", "created_at", "updated_at")...)
}

// public reports whether the provider knows Access by the client ID alone: such a client proves itself with PKCE, and Cloudflare takes no secret for it.
func (m LoginMethod) public() bool {
	public := false
	m.config().get("public_client", &public)
	return public
}

func (m LoginMethod) config() fields {
	var config fields
	m.fields.get("config", &config)
	return config
}

func loginMethodOf(f fields) LoginMethod {
	m := LoginMethod{fields: f}
	f.get("id", &m.ID)
	f.get("name", &m.Name)
	f.get("type", &m.Type)
	f.get("read_only", &m.ReadOnly)
	config := m.config()
	config.get("client_id", &m.ClientID)
	if m.Type == OpenID {
		config.get("auth_url", &m.AuthURL)
		config.get("token_url", &m.TokenURL)
		config.get("certs_url", &m.KeysURL)
		config.get("pkce_enabled", &m.PKCE)
		config.get("email_claim_name", &m.EmailClaim)
		config.get("claims", &m.Claims)
		config.get("scopes", &m.Scopes)
	}
	return m
}

// body is m as Cloudflare takes it. Without a secret it has none, not even what an answer holds in its place: Cloudflare then keeps the one it has.
func (m LoginMethod) body(secret string) fields {
	f := m.fields.writable("id", "uid", "read_only", "created_at", "updated_at", "scim_config", "saml_certificate_set")
	f.set("name", m.Name)
	f.set("type", m.Type)
	config := m.config().writable("client_secret", "redirect_url")
	if m.Type != OneTimePIN {
		config.set("client_id", m.ClientID)
	}
	if secret != "" {
		config.set("client_secret", secret)
	}
	if m.Type == OpenID {
		config.set("auth_url", m.AuthURL)
		config.set("token_url", m.TokenURL)
		config.set("certs_url", m.KeysURL)
		config.set("pkce_enabled", m.PKCE)
		config.setOrDrop("email_claim_name", m.EmailClaim)
		config.set("claims", append([]string{}, m.Claims...))
		config.set("scopes", append([]string{}, m.Scopes...))
	}
	f.set("config", config)
	var scim fields
	if m.fields.get("scim_config", &scim); len(scim) > 0 {
		// Its address and its token are Cloudflare's own to set.
		f.set("scim_config", scim.writable("secret", "scim_base_url"))
	}
	return f
}

// LoginMethods returns the account's identity providers by name.
func (c *Client) LoginMethods(ctx context.Context, accountID string) ([]LoginMethod, error) {
	found, err := allFields(ctx, func(page int64) (*http.Response, error) {
		var resp *http.Response
		_, err := c.providers.List(ctx, zero_trust.IdentityProviderListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(pageSize)), Page: sdk.Int(page)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		return resp, err
	})
	if err != nil {
		return nil, err
	}
	list := make([]LoginMethod, len(found))
	for i, f := range found {
		list[i] = loginMethodOf(f)
	}
	return byName(list, func(m LoginMethod) string { return cmp.Or(m.Name, m.Type) }), nil
}

// LoginMethod returns the identity provider id.
func (c *Client) LoginMethod(ctx context.Context, accountID, id string) (LoginMethod, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "identity_providers", id), nil, nil, &f); err != nil {
		return LoginMethod{}, err
	}
	return loginMethodOf(f), nil
}

// CreateLoginMethod adds an identity provider with the client secret it gave, which OneTimePIN has none of. The provider has to send people back to Organization.Callback.
func (c *Client) CreateLoginMethod(ctx context.Context, accountID string, m LoginMethod, secret string) (LoginMethod, error) {
	m.fields = nil
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "identity_providers"), nil, m.body(secret), &f); err != nil {
		return LoginMethod{}, err
	}
	return loginMethodOf(f), nil
}

// UpdateLoginMethod reads the identity provider id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting LoginMethod does not hold. An empty secret leaves the one Cloudflare has, which it refuses when SecretNeeded says so. An error of change saves nothing, and neither does a method that is not Editable.
func (c *Client) UpdateLoginMethod(ctx context.Context, accountID, id, secret string, change func(*LoginMethod) error) (LoginMethod, error) {
	m, err := c.LoginMethod(ctx, accountID, id)
	if err != nil {
		return LoginMethod{}, err
	}
	if !m.Editable() {
		return LoginMethod{}, fmt.Errorf("access: %s is a login method of the type %s that cannot be edited here", cmp.Or(m.Name, m.ID), m.Type)
	}
	if err := change(&m); err != nil {
		return LoginMethod{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "identity_providers", id), nil, m.body(secret), &f); err != nil {
		return LoginMethod{}, err
	}
	return loginMethodOf(f), nil
}

// SecretNeeded reports whether changing old to next takes the client secret again: Cloudflare does not send the one it keeps to another server. A client that has none never does.
func SecretNeeded(old, next LoginMethod) bool {
	return next.Type == OpenID && !old.public() && origin(old.TokenURL) != origin(next.TokenURL)
}

// origin is an address without its path, with the port that goes without saying.
func origin(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[scheme]
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// DeleteLoginMethod removes the identity provider id. Nobody can sign in with it any more.
func (c *Client) DeleteLoginMethod(ctx context.Context, accountID, id string) error {
	_, err := c.providers.Delete(ctx, id, zero_trust.IdentityProviderDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}
