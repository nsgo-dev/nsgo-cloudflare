package access

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Forever is the Duration of a service token that does not expire.
const Forever = "forever"

// ServiceToken is what a program signs in with instead of a person: a client ID, and a secret Cloudflare shows only once.
type ServiceToken struct {
	ID, Name, ClientID string
	// Duration is how long the token is good for from its creation or its last refresh, such as "8760h", or Forever.
	Duration string
	// Expires is zero for a token that lasts Forever.
	Expires time.Time
	Created time.Time
	// Used is when the token last let a program in, zero when it never did.
	Used time.Time
	// Disabled tokens let nobody in, and Leaked says when someone found the secret in public, which disables the token: its secret has to be rotated before EnableToken can take it back.
	Disabled bool
	Leaked   time.Time
}

// Secret is a service token with the secret a program sends along with its client ID. Cloudflare never shows it again.
type Secret struct {
	ServiceToken
	ClientSecret string
}

func tokenOf(raw string) ServiceToken {
	var f fields
	_ = segjson.Unmarshal([]byte(raw), &f)
	enabled := true
	f.get("enabled", &enabled)
	t := ServiceToken{Expires: f.time("expires_at"), Created: f.time("created_at"), Used: f.time("last_seen_at"), Leaked: f.time("leak_reported_at"), Disabled: !enabled}
	f.get("id", &t.ID)
	f.get("name", &t.Name)
	f.get("client_id", &t.ClientID)
	if f.get("duration", &t.Duration); t.Duration == Forever {
		t.Expires = time.Time{}
	}
	return t
}

type tokenJSON struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	ClientID string    `json:"client_id"`
	Duration string    `json:"duration"`
	Enabled  *bool     `json:"enabled"`
	Expires  time.Time `json:"expires_at"`
	Created  time.Time `json:"created_at"`
	Used     time.Time `json:"last_seen_at"`
	Leaked   time.Time `json:"leak_reported_at"`
}

func (j *tokenJSON) token() ServiceToken {
	t := ServiceToken{ID: j.ID, Name: j.Name, ClientID: j.ClientID, Duration: j.Duration,
		Expires: j.Expires, Created: j.Created, Used: j.Used, Leaked: j.Leaked, Disabled: j.Enabled != nil && !*j.Enabled}
	if t.Duration == Forever {
		t.Expires = time.Time{}
	}
	return t
}

// Tokens returns the account's service tokens by name, without their secrets.
func (c *Client) Tokens(ctx context.Context, accountID string) ([]ServiceToken, error) {
	var list []ServiceToken
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		var page struct {
			sdk.Status
			Result []tokenJSON `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.tokens.List(ctx, zero_trust.AccessServiceTokenListParams{AccountID: sdk.String(accountID), Page: sdk.Int(pageNum), PerPage: sdk.Int(int64(pageSize))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]ServiceToken, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			t := page.Result[i].token()
			if seen != nil {
				if _, dup := seen[t.ID]; dup {
					continue
				}
				seen[t.ID] = struct{}{}
			}
			list = append(list, t)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []ServiceToken{}
	}
	return byName(list, func(t ServiceToken) string { return t.Name }), nil
}

var errNoSecret = errors.New("Cloudflare returned no secret")

// CreateToken adds a service token that is good for duration, such as "8760h" or Forever.
func (c *Client) CreateToken(ctx context.Context, accountID, name, duration string) (Secret, error) {
	made, err := c.tokens.New(ctx, zero_trust.AccessServiceTokenNewParams{AccountID: sdk.String(accountID), Name: sdk.String(name), Duration: sdk.String(duration)}, session.Once())
	if err != nil {
		return Secret{}, err
	}
	if made.ClientSecret == "" {
		return Secret{}, errNoSecret
	}
	return Secret{tokenOf(made.JSON.RawJSON()), made.ClientSecret}, nil
}

// RotateToken gives the service token id another secret. The old one works for keep longer, or stops at once when it is 0; Cloudflare refuses to keep one that Leaked.
func (c *Client) RotateToken(ctx context.Context, accountID, id string, keep time.Duration) (Secret, error) {
	p := zero_trust.AccessServiceTokenRotateParams{AccountID: sdk.String(accountID)}
	if keep > 0 {
		p.PreviousClientSecretExpiresAt.Value, p.PreviousClientSecretExpiresAt.Present = time.Now().Add(keep).UTC(), true
	}
	made, err := c.tokens.Rotate(ctx, id, p, session.Once())
	if err != nil {
		return Secret{}, err
	}
	if made.ClientSecret == "" {
		return Secret{}, errNoSecret
	}
	return Secret{tokenOf(made.JSON.RawJSON()), made.ClientSecret}, nil
}

// RefreshToken makes the service token id good for its Duration from now on.
func (c *Client) RefreshToken(ctx context.Context, accountID, id string) (ServiceToken, error) {
	t, err := c.tokens.Refresh(ctx, id, zero_trust.AccessServiceTokenRefreshParams{AccountID: sdk.String(accountID)}, session.Once())
	if err != nil {
		return ServiceToken{}, err
	}
	return tokenOf(t.JSON.RawJSON()), nil
}

// EnableToken lets the service token id in again, or keeps it out while on is false. Cloudflare refuses to enable one that Leaked.
func (c *Client) EnableToken(ctx context.Context, accountID, id string, on bool) (ServiceToken, error) {
	now, err := c.tokens.Get(ctx, id, zero_trust.AccessServiceTokenGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return ServiceToken{}, err
	}
	// Leaving out the name clears it, and sending the duration would make the token last that long from now. The tags let the token into applications.
	p := zero_trust.AccessServiceTokenUpdateParams{AccountID: sdk.String(accountID), Name: sdk.String(now.Name), Enabled: sdk.Bool(on)}
	if len(now.Tags) > 0 {
		p.Tags.Value, p.Tags.Present = now.Tags, true
	}
	t, err := c.tokens.Update(ctx, id, p)
	if err != nil {
		return ServiceToken{}, err
	}
	return tokenOf(t.JSON.RawJSON()), nil
}

// DeleteToken removes the service token id. Cloudflare refuses while a policy names it, see InUse.
func (c *Client) DeleteToken(ctx context.Context, accountID, id string) error {
	_, err := c.tokens.Delete(ctx, id, zero_trust.AccessServiceTokenDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Login is an attempt to get into an application.
type Login struct {
	Time time.Time
	// Action is what happened, such as "login" or "logout".
	Action  string
	Allowed bool
	// Email is empty for a program with a service token.
	Email string
	// App is the application's address, and AppID its ID.
	App, AppID string
	// Method is the type of the login method, as LoginMethod's.
	Method string
	IP     string
	Ray    string
}

// Key tells logins apart, which have no ID.
func (l Login) Key() string {
	return l.Ray + " " + l.Time.Format(time.RFC3339Nano) + " " + l.AppID + " " + l.Action
}

// LoginLimit is how many logins a page of them holds.
const LoginLimit = 50

// LoginQuery chooses logins: those before Until, newest first, by people whose address contains Email.
type LoginQuery struct {
	Email string
	// Until keeps the pages of one list from moving as new logins come; zero is now.
	Until time.Time
	// Page starts at 1.
	Page int
}

// Logins returns a page of the account's login log. Fewer than LoginLimit are the last ones.
func (c *Client) Logins(ctx context.Context, accountID string, q LoginQuery) ([]Login, error) {
	p := zero_trust.AccessLogAccessRequestListParams{AccountID: sdk.String(accountID),
		Page: sdk.Int(int64(max(q.Page, 1))), PerPage: sdk.Int(int64(LoginLimit))}
	p.Direction.Value, p.Direction.Present = zero_trust.AccessLogAccessRequestListParamsDirectionDesc, true
	if q.Email != "" {
		p.Email = sdk.String(q.Email)
		p.EmailOp.Value, p.EmailOp.Present = zero_trust.AccessLogAccessRequestListParamsEmailOpContains, true
	}
	if !q.Until.IsZero() {
		p.Until.Value, p.Until.Present = q.Until.UTC(), true
	}
	var page struct {
		sdk.Status
		Result []struct {
			CreatedAt  time.Time `json:"created_at"`
			Action     string    `json:"action"`
			Allowed    bool      `json:"allowed"`
			UserEmail  string    `json:"user_email"`
			AppDomain  string    `json:"app_domain"`
			AppUID     string    `json:"app_uid"`
			Connection string    `json:"connection"`
			IPAddress  string    `json:"ip_address"`
			RayID      string    `json:"ray_id"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.logs.List(ctx, p, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Login, len(page.Result))
	for i := range page.Result {
		l := &page.Result[i]
		list[i] = Login{Time: l.CreatedAt, Action: l.Action, Allowed: l.Allowed, Email: l.UserEmail, App: l.AppDomain, AppID: l.AppUID, Method: l.Connection, IP: l.IPAddress, Ray: l.RayID}
	}
	return list, nil
}
