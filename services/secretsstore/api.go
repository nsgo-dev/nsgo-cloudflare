// Package secretsstore shows and changes an account's Secrets Store, whose secrets Workers and other services share: Client for a program's own use, View for an app's screen. Cloudflare never gives a secret's value back.
package secretsstore

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/secrets_store"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// MaxValue is the longest value of a secret in bytes.
const MaxValue = 64 << 10

// Services a secret can be for, its Scopes.
const (
	Workers    = "workers"
	AIGateway  = "ai_gateway"
	Containers = "containers"
	Agents     = "agents"
	Access     = "access"
	DEX        = "dex"
	WebSearch  = "websearch"
)

// Scopes are all of those services.
var Scopes = []string{Workers, AIGateway, Containers, Agents, Access, DEX, WebSearch}

// Store holds secrets. An account has one.
type Store struct {
	ID, Name          string
	Created, Modified time.Time
}

// Status is where a secret is on its way to Cloudflare's data centers.
type Status string

const (
	Pending Status = "pending"
	Active  Status = "active"
	Deleted Status = "deleted"
)

// Secret is a secret of a store without its value.
type Secret struct {
	ID      string `json:"id"`
	StoreID string `json:"store_id"`
	Name    string `json:"name"`
	Comment string `json:"comment"`
	// Scopes are the services that can use the secret: the store's own when nil, and none when empty.
	Scopes   []string  `json:"scopes"`
	Status   Status    `json:"status"`
	Created  time.Time `json:"created"`
	Modified time.Time `json:"modified"`
}

// Quota is how many secrets an account has, and how many it may have.
type Quota struct{ Used, Max int }

// ValidName reports whether a secret can have this name: anything without spaces.
func ValidName(name string) bool { return name != "" && !strings.ContainsFunc(name, unicode.IsSpace) }

// SameScopes reports whether a and b let the same services in.
func SameScopes(a, b []string) bool {
	in := func(list []string) func(string) bool {
		return func(s string) bool { return !slices.Contains(list, s) }
	}
	return (a == nil) == (b == nil) && !slices.ContainsFunc(a, in(b)) && !slices.ContainsFunc(b, in(a))
}

// The words of Cloudflare's refusals here, which come with codes that several share.
const (
	saysNameTaken = "secret_name_already_exists"
	saysOneStore  = "maximum_stores_exceeded"
	saysNoStore   = "store_not_found"
	saysNoSecret  = "secret_not_found"
)

func says(err error, word string) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return strings.Contains(p.Message, word) })
}

// NameTaken reports whether err is Cloudflare's refusal of a name another secret of the account has.
func NameTaken(err error) bool { return says(err, saysNameTaken) }

// HasStore reports whether err is Cloudflare's refusal of a second store.
func HasStore(err error) bool { return says(err, saysOneStore) }

// Client reads and changes the secrets of accounts.
type Client struct {
	quota  *secrets_store.QuotaService
	stores *secrets_store.StoreService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{quota: secrets_store.NewQuotaService(s.Options()...), stores: secrets_store.NewStoreService(s.Options()...)}
}

// perPage is the most of a list that Cloudflare answers with at once.
const perPage = 100

// Stores returns the account's stores, oldest first.
func (c *Client) Stores(ctx context.Context, accountID string) ([]Store, error) {
	found, err := session.All(ctx, c.stores.ListAutoPaging(ctx, secrets_store.StoreListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(perPage))}))
	if err != nil {
		return nil, err
	}
	list := make([]Store, len(found))
	for i, s := range found {
		list[i] = Store{ID: s.ID, Name: s.Name, Created: s.Created, Modified: s.Modified}
	}
	slices.SortStableFunc(list, func(a, b Store) int { return a.Created.Compare(b.Created) })
	return list, nil
}

// CreateStore adds a store. Cloudflare refuses a second one, see HasStore.
func (c *Client) CreateStore(ctx context.Context, accountID, name string) (Store, error) {
	s, err := c.stores.New(ctx, secrets_store.StoreNewParams{AccountID: sdk.String(accountID), Name: sdk.String(name)}, session.Once())
	if err != nil {
		return Store{}, err
	}
	return Store{ID: s.ID, Name: s.Name, Created: s.Created, Modified: s.Modified}, nil
}

// DeleteStore removes a store with the secrets in it, which stop working wherever they are used.
func (c *Client) DeleteStore(ctx context.Context, accountID, storeID string) error {
	_, err := c.stores.Delete(ctx, storeID, secrets_store.StoreDeleteParams{AccountID: sdk.String(accountID), Force: sdk.Bool(true)})
	return gone(err, saysNoStore)
}

// gone is session.Gone for refusals that say in words what is not there, whatever their status.
func gone(err error, word string) error {
	if says(err, word) {
		return nil
	}
	return session.Gone(err)
}

// secretOf reads a secret of the store as the API writes it. The SDK has a type of its own for each answer that holds one.
func secretOf(storeID, raw string) Secret {
	var s Secret
	_ = json.Unmarshal([]byte(raw), &s)
	s.StoreID = storeID
	return s
}

// List returns the store's secrets by name.
func (c *Client) List(ctx context.Context, accountID, storeID string) ([]Secret, error) {
	found, err := session.All(ctx, c.stores.Secrets.ListAutoPaging(ctx, storeID, secrets_store.StoreSecretListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(perPage))}))
	if err != nil {
		return nil, err
	}
	list := make([]Secret, len(found))
	for i, s := range found {
		list[i] = secretOf(storeID, s.JSON.RawJSON())
	}
	slices.SortStableFunc(list, func(a, b Secret) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Get returns the secret id.
func (c *Client) Get(ctx context.Context, accountID, storeID, id string) (Secret, error) {
	s, err := c.stores.Secrets.Get(ctx, storeID, id, secrets_store.StoreSecretGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Secret{}, err
	}
	return secretOf(storeID, s.JSON.RawJSON()), nil
}

// scopesOf are scopes as one of the SDK's types for them.
func scopesOf[T ~string](scopes []string) []T {
	list := make([]T, len(scopes))
	for i, s := range scopes {
		list[i] = T(s)
	}
	return list
}

var errNoSecret = errors.New("Cloudflare returned no secret")

// madeOf is secretOf for a secret just made, which without its ID nothing can be done with.
func madeOf(storeID, raw string) (Secret, error) {
	s := secretOf(storeID, raw)
	if s.ID == "" {
		return Secret{}, errNoSecret
	}
	return s, nil
}

// Create adds a secret to the store by the name, comment and scopes of s. Cloudflare refuses a name the account has already, see NameTaken.
func (c *Client) Create(ctx context.Context, accountID, storeID string, s Secret, value string) (Secret, error) {
	body := secrets_store.StoreSecretNewParamsBody{Name: sdk.String(s.Name), Value: sdk.String(value)}
	if s.Comment != "" {
		body.Comment = sdk.String(s.Comment)
	}
	if s.Scopes != nil {
		body.Scopes.Value, body.Scopes.Present = scopesOf[secrets_store.StoreSecretNewParamsBodyScope](s.Scopes), true
	}
	made, err := c.stores.Secrets.New(ctx, storeID, secrets_store.StoreSecretNewParams{AccountID: sdk.String(accountID), Body: []secrets_store.StoreSecretNewParamsBody{body}}, session.Once())
	if err != nil {
		return Secret{}, err
	}
	if made == nil || len(made.Result) == 0 {
		return Secret{}, errNoSecret
	}
	return madeOf(storeID, made.Result[0].JSON.RawJSON())
}

// Duplicate adds a secret with the value of the secret id, by the name, comment and scopes of s.
func (c *Client) Duplicate(ctx context.Context, accountID, storeID, id string, s Secret) (Secret, error) {
	params := secrets_store.StoreSecretDuplicateParams{AccountID: sdk.String(accountID), Name: sdk.String(s.Name)}
	if s.Comment != "" {
		params.Comment = sdk.String(s.Comment)
	}
	if s.Scopes != nil {
		params.Scopes.Value, params.Scopes.Present = scopesOf[secrets_store.StoreSecretDuplicateParamsScope](s.Scopes), true
	}
	made, err := c.stores.Secrets.Duplicate(ctx, storeID, id, params, session.Once())
	if err != nil {
		return Secret{}, err
	}
	return madeOf(storeID, made.JSON.RawJSON())
}

// Update reads the secret again, has change edit its comment and scopes and sends what differs, so what was changed elsewhere in the meantime stays. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, storeID, id string, change func(*Secret) error) (Secret, error) {
	now, err := c.Get(ctx, accountID, storeID, id)
	if err != nil {
		return Secret{}, err
	}
	next := now
	next.Scopes = slices.Clone(now.Scopes)
	if err := change(&next); err != nil {
		return Secret{}, err
	}
	params := secrets_store.StoreSecretEditParams{AccountID: sdk.String(accountID)}
	if next.Comment != now.Comment {
		params.Comment = sdk.String(next.Comment)
	}
	if !SameScopes(next.Scopes, now.Scopes) {
		params.Scopes.Value, params.Scopes.Present = scopesOf[secrets_store.StoreSecretEditParamsScope](next.Scopes), true
		if next.Scopes == nil {
			params.Scopes.Null, params.Scopes.Present = true, true
		}
	}
	if !params.Comment.Present && !params.Scopes.Present {
		return now, nil
	}
	return c.edit(ctx, storeID, id, params)
}

// Rotate gives the secret id another value, which all that use it get from then on.
func (c *Client) Rotate(ctx context.Context, accountID, storeID, id, value string) (Secret, error) {
	return c.edit(ctx, storeID, id, secrets_store.StoreSecretEditParams{AccountID: sdk.String(accountID), Value: sdk.String(value)}, session.Once())
}

func (c *Client) edit(ctx context.Context, storeID, id string, params secrets_store.StoreSecretEditParams, options ...option.RequestOption) (Secret, error) {
	s, err := c.stores.Secrets.Edit(ctx, storeID, id, params, options...)
	if err != nil {
		return Secret{}, err
	}
	return secretOf(storeID, s.JSON.RawJSON()), nil
}

// Delete removes the secret id, which stops working wherever it is used.
func (c *Client) Delete(ctx context.Context, accountID, storeID, id string) error {
	_, err := c.stores.Secrets.Delete(ctx, storeID, id, secrets_store.StoreSecretDeleteParams{AccountID: sdk.String(accountID)})
	return gone(err, saysNoSecret)
}

// Quota returns how many secrets the account has of those it may have.
func (c *Client) Quota(ctx context.Context, accountID string) (Quota, error) {
	q, err := c.quota.Get(ctx, secrets_store.QuotaGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Quota{}, err
	}
	return Quota{Used: int(q.Secrets.Usage), Max: int(q.Secrets.Quota)}, nil
}
