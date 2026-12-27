package r2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"
	"github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// DevDomain is a bucket's r2.dev address, which anyone can read the objects from while it is on. Cloudflare limits its rate and means it for development.
type DevDomain struct {
	Domain  string
	Enabled bool
}

// DevDomain returns the bucket's r2.dev address and whether it is on.
func (c *Client) DevDomain(ctx context.Context, accountID string, bucket Ref) (DevDomain, error) {
	got, err := c.buckets.Domains.Managed.List(ctx, bucket.path(), cfr2.BucketDomainManagedListParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	if err != nil {
		return DevDomain{}, err
	}
	return DevDomain{Domain: got.Domain, Enabled: got.Enabled}, nil
}

// SetDevDomain turns the bucket's r2.dev address on or off.
func (c *Client) SetDevDomain(ctx context.Context, accountID string, bucket Ref, enabled bool) (DevDomain, error) {
	got, err := c.buckets.Domains.Managed.Update(ctx, bucket.path(), cfr2.BucketDomainManagedUpdateParams{AccountID: sdk.String(accountID), Enabled: sdk.Bool(enabled)}, in(bucket.Jurisdiction)...)
	if err != nil {
		return DevDomain{}, err
	}
	return DevDomain{Domain: got.Domain, Enabled: got.Enabled}, nil
}

// Domain is an address of the account's own that a bucket answers at.
type Domain struct {
	Name    string
	Enabled bool
	// Ownership and SSL are how far Cloudflare is with it: "pending", "active", "error", "deactivated", "blocked" or "unknown", and for SSL "initializing" too.
	Ownership, SSL string
	// MinTLS is the oldest version of TLS the domain is read with, one of TLSVersions, or "" when Cloudflare does not say.
	MinTLS   string
	ZoneID   string
	ZoneName string
}

// Domains returns the bucket's custom domains.
func (c *Client) Domains(ctx context.Context, accountID string, bucket Ref) ([]Domain, error) {
	got, err := c.buckets.Domains.Custom.List(ctx, bucket.path(), cfr2.BucketDomainCustomListParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	if err != nil {
		return nil, err
	}
	list := []Domain{}
	for _, d := range got.Domains {
		list = append(list, Domain{Name: d.Domain, Enabled: d.Enabled, Ownership: string(d.Status.Ownership), SSL: string(d.Status.SSL), MinTLS: string(d.MinTLS), ZoneID: d.ZoneID, ZoneName: d.ZoneName})
	}
	return list, nil
}

// ErrNoZone is a domain that is in no zone of the account, which a bucket cannot answer at.
var ErrNoZone = errors.New("the domain is in no zone of this account")

// AddDomain has the bucket answer at domain. zoneID is the zone the domain is in, looked up by the domain's name when empty.
func (c *Client) AddDomain(ctx context.Context, accountID string, bucket Ref, domain, zoneID string) error {
	domain = input.Host(domain)
	if zoneID == "" {
		var err error
		if zoneID, err = c.zoneOf(ctx, accountID, domain); err != nil {
			return err
		}
	}
	_, err := c.buckets.Domains.Custom.New(ctx, bucket.path(), cfr2.BucketDomainCustomNewParams{AccountID: sdk.String(accountID), Domain: sdk.String(domain), Enabled: sdk.Bool(true), ZoneID: sdk.String(zoneID)},
		in(bucket.Jurisdiction, session.Once())...)
	return err
}

// zoneOf finds the zone of the account that domain is in, the closest one when zones nest.
func (c *Client) zoneOf(ctx context.Context, accountID, domain string) (string, error) {
	for name := domain; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		params := zones.ZoneListParams{Name: sdk.String(name)}
		params.Account.Value, params.Account.Present = zones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
		page, err := c.zones.List(ctx, params)
		if err != nil {
			return "", err
		}
		for _, z := range page.Result {
			if input.Host(z.Name) == name {
				return z.ID, nil
			}
		}
	}
	return "", ErrNoZone
}

// SetDomainEnabled lets the bucket answer at a domain of its, or not, keeping the domain.
func (c *Client) SetDomainEnabled(ctx context.Context, accountID string, bucket Ref, domain string, enabled bool) error {
	_, err := c.buckets.Domains.Custom.Update(ctx, bucket.path(), url.PathEscape(domain), cfr2.BucketDomainCustomUpdateParams{AccountID: sdk.String(accountID), Enabled: sdk.Bool(enabled)}, in(bucket.Jurisdiction)...)
	return err
}

// TLSVersions are the versions a domain can ask for at least, oldest first.
var TLSVersions = []string{"1.0", "1.1", "1.2", "1.3"}

// SetDomainTLS turns away who reads the domain with a version of TLS before least, keeping its other settings.
func (c *Client) SetDomainTLS(ctx context.Context, accountID string, bucket Ref, domain, least string) error {
	params := cfr2.BucketDomainCustomUpdateParams{AccountID: sdk.String(accountID)}
	params.MinTLS.Value, params.MinTLS.Present = cfr2.BucketDomainCustomUpdateParamsMinTLS(least), true
	_, err := c.buckets.Domains.Custom.Update(ctx, bucket.path(), url.PathEscape(domain), params, in(bucket.Jurisdiction)...)
	return err
}

// RemoveDomain takes a domain off the bucket.
func (c *Client) RemoveDomain(ctx context.Context, accountID string, bucket Ref, domain string) error {
	_, err := c.buckets.Domains.Custom.Delete(ctx, bucket.path(), url.PathEscape(domain), cfr2.BucketDomainCustomDeleteParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	return goneFrom(err)
}

// CORSRule lets the pages of some origins read or write the bucket from a browser.
type CORSRule struct {
	ID      string `json:"id,omitempty"`
	Allowed struct {
		Origins []string `json:"origins"`
		Methods []string `json:"methods"`
		Headers []string `json:"headers,omitempty"`
	} `json:"allowed"`
	ExposeHeaders []string `json:"exposeHeaders,omitempty"`
	MaxAgeSeconds int      `json:"maxAgeSeconds,omitempty"`
}

// LifecycleRule deletes objects, or moves them to InfrequentAccess, by their age or on a date.
type LifecycleRule struct {
	ID         string `json:"id"`
	Enabled    bool   `json:"enabled"`
	Conditions struct {
		// Prefix is what the keys the rule is for start with, empty for all.
		Prefix string `json:"prefix"`
	} `json:"conditions"`
	Delete       *Transition         `json:"deleteObjectsTransition,omitempty"`
	StorageClass []StorageTransition `json:"storageClassTransitions,omitempty"`
	// AbortUploads ends uploads in parts that were never completed.
	AbortUploads *Transition `json:"abortMultipartUploadsTransition,omitempty"`
}

// Transition is when a LifecycleRule does something.
type Transition struct {
	Condition Condition `json:"condition"`
}

// StorageTransition is when a LifecycleRule moves objects to StorageClass.
type StorageTransition struct {
	Condition    Condition `json:"condition"`
	StorageClass string    `json:"storageClass"`
}

// Condition holds once an object is MaxAge seconds old when Type is "Age", and from Date on when it is "Date".
type Condition struct {
	Type   string `json:"type"`
	MaxAge int64  `json:"maxAge,omitempty"`
	// Date is a day or a moment as RFC 3339 writes them.
	Date string `json:"date,omitempty"`
}

// Age is MaxAge as a duration.
func (c Condition) Age() time.Duration { return time.Duration(c.MaxAge) * time.Second }

// Rules are a bucket's rules of one kind, and JSON the same as Cloudflare keeps them, indented, with what R does not know too.
type Rules[R any] struct {
	Rules []R
	// JSON is an array.
	JSON string
}

func parseRules[R any](raw json.RawMessage) (Rules[R], error) {
	if len(raw) == 0 || string(raw) == "null" {
		return Rules[R]{JSON: "[]"}, nil
	}
	var r Rules[R]
	if err := json.Unmarshal(raw, &r.Rules); err != nil {
		return Rules[R]{}, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return Rules[R]{}, err
	}
	r.JSON = b.String()
	return r, nil
}

// ErrRules is JSON that holds no rules: SetCORS and SetLifecycle take an array, or an object whose "rules" is one. JSON that is malformed is a json.SyntaxError.
var ErrRules = errors.New("rules are a JSON array, or an object whose \"rules\" is one")

// rulesBody is the request that stores rules, an array or the API's own {"rules": []}, and how many there are.
func rulesBody(rules string) ([]byte, int, error) {
	var list []json.RawMessage
	if err := json.Unmarshal([]byte(rules), &list); err != nil {
		var whole struct {
			Rules *[]json.RawMessage `json:"rules"`
		}
		if _, malformed := errors.AsType[*json.SyntaxError](err); malformed {
			return nil, 0, err
		}
		if json.Unmarshal([]byte(rules), &whole) != nil || whole.Rules == nil {
			return nil, 0, ErrRules
		}
		list = *whole.Rules
	}
	if list == nil {
		list = []json.RawMessage{}
	}
	body, err := json.Marshal(map[string]any{"rules": list})
	return body, len(list), err
}

type rulesJSON struct {
	Result struct {
		Rules json.RawMessage `json:"rules"`
	} `json:"result"`
}

// noSuchBucket is Cloudflare's code for a bucket that is not there; a bucket without rules, or without an object or a domain of a name, answers 404 with another.
const noSuchBucket = 10006

// goneFrom is session.Gone for what a bucket holds. It leaves the error of a bucket that is not there, where nothing was deleted: a name with the wrong jurisdiction is one.
func goneFrom(err error) error {
	if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == noSuchBucket }) {
		return err
	}
	return session.Gone(err)
}

// CORS returns the bucket's CORS rules.
func (c *Client) CORS(ctx context.Context, accountID string, bucket Ref) (Rules[CORSRule], error) {
	var got rulesJSON
	_, err := c.buckets.CORS.Get(ctx, bucket.path(), cfr2.BucketCORSGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithResponseBodyInto(&got))...)
	if e, ok := session.AsAPIError(err); ok && e.Status == http.StatusNotFound && (len(e.Problems) == 0 || e.Problems[0].Code != noSuchBucket) {
		return parseRules[CORSRule](nil)
	}
	if err != nil {
		return Rules[CORSRule]{}, err
	}
	return parseRules[CORSRule](got.Result.Rules)
}

// SetCORS replaces the bucket's CORS rules by a JSON array of CORSRule, or by the {"rules": []} the API itself takes. Cloudflare checks them; what this package does not know in them is sent as it is.
func (c *Client) SetCORS(ctx context.Context, accountID string, bucket Ref, rules string) error {
	body, n, err := rulesBody(rules)
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = c.buckets.CORS.Delete(ctx, bucket.path(), cfr2.BucketCORSDeleteParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
		return goneFrom(err)
	}
	_, err = c.buckets.CORS.Update(ctx, bucket.path(), cfr2.BucketCORSUpdateParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithRequestBody("application/json", body))...)
	return err
}

// Lifecycle returns the bucket's lifecycle rules.
func (c *Client) Lifecycle(ctx context.Context, accountID string, bucket Ref) (Rules[LifecycleRule], error) {
	var got rulesJSON
	if _, err := c.buckets.Lifecycle.Get(ctx, bucket.path(), cfr2.BucketLifecycleGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithResponseBodyInto(&got))...); err != nil {
		return Rules[LifecycleRule]{}, err
	}
	return parseRules[LifecycleRule](got.Result.Rules)
}

// SetLifecycle replaces the bucket's lifecycle rules, given as SetCORS's are.
func (c *Client) SetLifecycle(ctx context.Context, accountID string, bucket Ref, rules string) error {
	body, _, err := rulesBody(rules)
	if err != nil {
		return err
	}
	_, err = c.buckets.Lifecycle.Update(ctx, bucket.path(), cfr2.BucketLifecycleUpdateParams{AccountID: sdk.String(accountID)}, c.checked(bucket.Jurisdiction, option.WithRequestBody("application/json", body))...)
	return catalogError(err)
}
