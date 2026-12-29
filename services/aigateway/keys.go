package aigateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Key is a key of a provider that a gateway sends its requests with, so that apps need none. Cloudflare keeps the key itself in the account's Secrets Store and never gives it back.
type Key struct {
	ID string
	// Provider is the slug of the provider it is for.
	Provider string
	// Alias tells a provider's keys apart: a request names one in AliasHeader, and gets the one called DefaultAlias without it.
	Alias string
	// Preview is the key with most of it masked.
	Preview string
	// Role is the ARN of the AWS role that stands in for a key, empty for a key.
	Role     string
	Modified time.Time
	// LastUsed is the day a request last used it, zero when Cloudflare knows of none.
	LastUsed time.Time
}

const (
	DefaultAlias = "default"
	// AliasHeader names the key a request to ProviderURL is to use by its alias.
	AliasHeader = "cf-aig-byok-alias"
)

// inParts are the providers whose credentials are more than one key.
var inParts = []string{"aws-bedrock", "google-vertex-ai"}

// OneKey reports whether what the provider takes is a single key, as AddKey and ReplaceKey store it. The credentials of the others are set in the dashboard, and Workers AI needs none.
func OneKey(provider string) bool {
	return provider != "workers-ai" && !slices.Contains(inParts, provider)
}

// ErrNoStore is AddKey's failure where the account has no Secrets Store to put a key in.
var ErrNoStore = errors.New("the account has no Secrets Store")

// SecretError is AddKey's failure when the secret called Name is in the Secrets Store: another's that was there before, for which secretsstore.NameTaken(Err) holds, or the key's own, which could not be taken back after Err.
type SecretError struct {
	Name string
	Err  error
}

func (e *SecretError) Error() string {
	return fmt.Sprintf("the secret %s is in the Secrets Store: %v", e.Name, e.Err)
}

func (e *SecretError) Unwrap() error { return e.Err }

var validAlias = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidAlias reports whether a key can be called alias: it becomes part of a secret's name and of a header.
func ValidAlias(alias string) bool { return validAlias.MatchString(alias) }

// secretName is what the secret of a key is called, by which alone the gateway finds it.
func (r rawGateway) secretName(provider, alias string) string {
	if r.SecretFormat == "internal_id" {
		return cmp.Or(r.SecretPrefix, "cf-aig-"+r.InternalID+"-") + provider + "-" + alias
	}
	return cmp.Or(r.SecretPrefix, r.ID+"_") + provider + "_" + alias
}

// rawKey is a key as the API writes it.
type rawKey struct {
	ID       string `json:"id"`
	Provider string `json:"provider_slug"`
	Alias    string `json:"alias"`
	Preview  string `json:"secret_preview"`
	Role     struct {
		ARN string `json:"role_arn"`
	} `json:"aws_role"`
	Modified stamp `json:"modified_at"`
	LastUsed stamp `json:"last_used_at"`
}

func (r rawKey) key() Key {
	return Key{ID: r.ID, Provider: r.Provider, Alias: r.Alias, Preview: r.Preview, Role: r.Role.ARN, Modified: r.Modified.Time, LastUsed: r.LastUsed.Time}
}

func (c *Client) keysPath(id string) string { return c.path(id) + "/provider_configs" }

// keysPage is how many keys Keys asks for at once.
const keysPage = 100

// Keys returns the provider keys of the gateway called id, by provider and alias.
func (c *Client) Keys(ctx context.Context, id string) ([]Key, error) {
	list := []Key{}
	for page := 1; ; page++ {
		var raw []rawKey
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(keysPage)}}
		if err := c.session.JSON(ctx, http.MethodGet, c.keysPath(id), q, nil, &raw); err != nil {
			return nil, err
		}
		fresh := false
		for _, r := range raw {
			if !slices.ContainsFunc(list, func(k Key) bool { return k.ID == r.ID }) {
				fresh = true
				list = append(list, r.key())
			}
		}
		if !fresh || len(raw) < keysPage {
			break
		}
	}
	slices.SortFunc(list, func(a, b Key) int {
		return cmp.Or(input.CompareFold(ProviderName(a.Provider), ProviderName(b.Provider)), strings.Compare(a.Alias, b.Alias))
	})
	return list, nil
}

// undoTime is how long AddKey tries to take a secret back.
const undoTime = 30 * time.Second

// AddKey gives the gateway called id the key value of a provider: it puts the key into the Secrets Store as a secret for AI Gateway alone, then tells the gateway of it. When the gateway does not take it, the secret goes again, even if ctx has ended: see SecretError for when it cannot.
func (c *Client) AddKey(ctx context.Context, id, provider, alias, value string) (Key, error) {
	var g rawGateway
	if err := c.session.JSON(ctx, http.MethodGet, c.path(id), nil, nil, &g); err != nil {
		return Key{}, err
	}
	store := g.StoreID
	if store == "" {
		stores, err := c.secrets.Stores(ctx, c.accountID)
		if err != nil {
			return Key{}, err
		}
		if len(stores) == 0 {
			return Key{}, ErrNoStore
		}
		store = stores[0].ID
	}
	name := g.secretName(provider, alias)
	secret, err := c.secrets.Create(ctx, c.accountID, store, secretsstore.Secret{Name: name, Scopes: []string{secretsstore.AIGateway}}, value)
	if secretsstore.NameTaken(err) {
		return Key{}, &SecretError{name, err}
	}
	if err != nil {
		return Key{}, err
	}
	var raw rawKey
	err = c.session.JSON(ctx, http.MethodPost, c.keysPath(id), nil, map[string]any{"provider_slug": provider, "alias": alias, "default_config": alias == DefaultAlias, "secret_id": secret.ID}, &raw)
	if err == nil {
		return raw.key(), nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTime)
	defer cancel()
	if e, ok := session.AsAPIError(err); !ok || e.Status >= http.StatusInternalServerError {
		// The gateway may have taken the key though its answer says or is nothing of the kind, and then needs the secret.
		keys, unknown := c.Keys(ctx, id)
		if unknown != nil {
			return Key{}, &SecretError{name, err}
		}
		if i := slices.IndexFunc(keys, func(k Key) bool { return k.Provider == provider && k.Alias == alias }); i >= 0 {
			return keys[i], nil
		}
	}
	if c.secrets.Delete(ctx, c.accountID, store, secret.ID) != nil {
		return Key{}, &SecretError{name, err}
	}
	return Key{}, err
}

// ReplaceKey puts value in the place of the key keyID, which requests use from then on.
func (c *Client) ReplaceKey(ctx context.Context, id, keyID, value string) error {
	return c.session.JSON(ctx, http.MethodPut, c.keysPath(id)+"/"+url.PathEscape(keyID), nil, map[string]string{"secret": value}, nil)
}

// DeleteKey takes the key keyID from the gateway called id, and its secret from the Secrets Store.
func (c *Client) DeleteKey(ctx context.Context, id, keyID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, c.keysPath(id)+"/"+url.PathEscape(keyID), nil, nil, nil))
}
