// Package session holds what every Cloudflare service view needs: who is signed in, how requests are sent and which accounts the credentials reach. It has no views, so a program without a UI can use it too.
package session

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zones"
)

// DefaultBaseURL is Cloudflare's API.
const DefaultBaseURL = "https://api.cloudflare.com/client/v4/"

// Credentials sign requests: an API token, or the older global API key with the email of its user. A token wins when both are set.
type Credentials struct {
	Token string `json:"token,omitempty"`
	Email string `json:"email,omitempty"`
	Key   string `json:"key,omitempty"`
}

// Valid reports whether there is something to sign requests with.
func (c Credentials) Valid() bool { return c.Token != "" || c.Email != "" && c.Key != "" }

// Trimmed is c without the spaces and line breaks a paste often brings.
func (c Credentials) Trimmed() Credentials {
	return Credentials{Token: strings.TrimSpace(c.Token), Email: strings.TrimSpace(c.Email), Key: strings.TrimSpace(c.Key)}
}

// apply signs req, as the SDK's options do for its own requests.
func (c Credentials) apply(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
		return
	}
	req.Header.Set("X-Auth-Email", c.Email)
	req.Header.Set("X-Auth-Key", c.Key)
}

// Config changes how a Session sends requests. The zero value talks to Cloudflare over http.DefaultClient.
type Config struct {
	// BaseURL replaces DefaultBaseURL, as for a proxy that adds the credentials itself.
	BaseURL string
	// HTTPClient sends the requests, http.DefaultClient when nil. cftest's answers them in the process.
	HTTPClient *http.Client
	// Options are added to every SDK request after the session's own.
	Options []option.RequestOption
}

// Session is one signed-in user. It never changes once made, so any goroutine may use it; signing in as someone else makes another Session.
type Session struct {
	credentials Credentials
	baseURL     string
	http        *http.Client
	options     []option.RequestOption
}

// New returns a session signing requests with c. It sends nothing: Accounts is the usual first request, and fails when Cloudflare refuses c.
func New(c Credentials, config Config) *Session {
	c = c.Trimmed()
	s := &Session{credentials: c, baseURL: cmp.Or(config.BaseURL, DefaultBaseURL), http: config.HTTPClient}
	if !strings.HasSuffix(s.baseURL, "/") {
		s.baseURL += "/"
	}
	if s.http == nil {
		s.http = http.DefaultClient
	}
	s.options = []option.RequestOption{option.WithBaseURL(s.baseURL), option.WithHTTPClient(s.http)}
	if c.Token != "" {
		s.options = append(s.options, option.WithAPIToken(c.Token))
	} else if c.Key != "" {
		s.options = append(s.options, option.WithAPIKey(c.Key), option.WithAPIEmail(c.Email))
	}
	s.options = append(s.options, config.Options...)
	return s
}

// Options are what to make one of the SDK's services with, so it sends requests as this session: dns.NewRecordService(s.Options()...).
func (s *Session) Options() []option.RequestOption { return slices.Clone(s.options) }

// WithToken returns a session that signs its requests with token instead, as the short-lived ones Cloudflare gives out for uploads.
func (s *Session) WithToken(token string) *Session {
	return New(Credentials{Token: token}, Config{BaseURL: s.baseURL, HTTPClient: s.http})
}

// HTTPClient is the client the session sends requests with, for what goes past the SDK, such as a WebSocket's handshake.
func (s *Session) HTTPClient() *http.Client { return s.http }

// Account is an account the session can reach.
type Account struct {
	ID, Name string
}

// Accounts returns the accounts the credentials reach, by name.
func (s *Session) Accounts(ctx context.Context) ([]Account, error) {
	found, err := All(ctx, accounts.NewAccountService(s.options...).ListAutoPaging(ctx, accounts.AccountListParams{PerPage: cloudflare.F(50.0)}))
	if err != nil {
		return nil, err
	}
	var list []Account
	for _, a := range found {
		list = append(list, Account{ID: a.ID, Name: a.Name})
	}
	if len(list) == 0 {
		// A token for zones alone lists no account, yet each zone names its own.
		reached, err := All(ctx, zones.NewZoneService(s.options...).ListAutoPaging(ctx, zones.ZoneListParams{PerPage: cloudflare.F(50.0)}))
		if err != nil && KindOf(err) != KindForbidden {
			return nil, err
		}
		for _, z := range reached {
			if a := z.Account; a.ID != "" && !slices.ContainsFunc(list, func(known Account) bool { return known.ID == a.ID }) {
				list = append(list, Account{ID: a.ID, Name: cmp.Or(a.Name, a.ID)})
			}
		}
	}
	slices.SortFunc(list, func(a, b Account) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}
