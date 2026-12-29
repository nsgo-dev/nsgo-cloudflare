// Package k2 shows and changes an account's K2 streams, which keep events in order for Workers and other programs to read at their own pace: Client for a program's own use, View for an app's screen.
package k2

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cfk2 "github.com/cloudflare/cloudflare-go/v7/k2"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// MaxName is the length of a stream's name.
	MaxName = 128
	// MaxOrigins is how many websites HTTP.Origins takes.
	MaxOrigins = 5
	// MinRetention and MaxRetention limit how long a stream keeps records, and DefaultRetention is what it has by itself.
	MinRetention, MaxRetention, DefaultRetention = time.Hour, 30 * 24 * time.Hour, 7 * 24 * time.Hour
)

// ValidName reports whether s can name a stream: letters, digits and underscores. Cloudflare takes two that differ in case for the same.
func ValidName(s string) bool {
	return s != "" && len(s) <= MaxName && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_'
	}) < 0
}

// ParseOrigin reads a website that may write to a stream from its pages, such as https://example.com, or * for any. A path or anything else after the address is left out.
func ParseOrigin(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "*" {
		return s, true
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(u.Host, "* ") {
		return "", false
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), true
}

// HTTP is how programs outside of Workers write to a stream.
type HTTP struct {
	Enabled bool
	// Authentication is whether writing takes an API token with the permission K2 Produce. Without it anyone who knows the stream's address writes.
	Authentication bool
	// Origins are the websites whose pages may write, "*" for any, or none.
	Origins []string
}

// Equal reports whether h and o say the same.
func (h HTTP) Equal(o HTTP) bool {
	return h.Enabled == o.Enabled && (!h.Enabled || h.Authentication == o.Authentication && sameSet(h.Origins, o.Origins))
}

func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(s string) bool { return !slices.Contains(b, s) })
}

// Settings are what can change of a stream. One of HTTP and Workers has to be on.
type Settings struct {
	// Retention is how long records are kept, in whole seconds.
	Retention time.Duration
	HTTP      HTTP
	// Workers is whether Workers write to the stream through a binding.
	Workers bool
}

// Equal reports whether s and o say the same.
func (s Settings) Equal(o Settings) bool {
	return s.Retention == o.Retention && s.Workers == o.Workers && s.HTTP.Equal(o.HTTP)
}

// Stream keeps records in the order they come in.
type Stream struct {
	ID, Name string
	// Endpoint is the address that records are written to and read from over HTTP.
	Endpoint string
	Settings
	Created, Updated time.Time
	// http is HTTP as Cloudflare has it, with what HTTP does not show.
	http map[string]json.RawMessage
}

// Subscription reads a stream at its own pace.
type Subscription struct {
	ID, Name string
	// FromStart is whether it began with the oldest record rather than with those that came after it.
	FromStart bool
	// Behind is how many records it has not finished, those being worked on among them. It is only known where Lag is Known.
	Behind           int64
	Lag              Lag
	Created, Updated time.Time
}

// Lag is whether Cloudflare can tell how far behind a subscription is.
type Lag string

const (
	Known Lag = "available"
	// Unsupported is a subscription it cannot be told of, and Unavailable one it could not be told of just now.
	Unsupported Lag = "unsupported"
	Unavailable Lag = "unavailable"
)

// Client reads and changes the streams of accounts.
type Client struct{ session *session.Session }

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client { return &Client{session: s} }

func path(accountID string, parts ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/k2/streams"
	for _, one := range parts {
		p += "/" + url.PathEscape(one)
	}
	return p
}

// streamOf reads a stream's JSON, which the SDK has a type of its own for in every answer.
func streamOf(raw []byte) (Stream, error) {
	if len(raw) == 0 {
		return Stream{}, nil
	}
	var r struct {
		ID, Name, Endpoint string
		Retention          int64 `json:"retention_seconds"`
		HTTP               map[string]json.RawMessage
		Workers            struct{ Enabled bool } `json:"worker_binding"`
		Created            time.Time              `json:"created_at"`
		Updated            time.Time              `json:"modified_at"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Stream{}, err
	}
	s := Stream{ID: r.ID, Name: r.Name, Endpoint: r.Endpoint, Created: r.Created, Updated: r.Updated, http: r.HTTP}
	s.Retention, s.Workers = time.Duration(r.Retention)*time.Second, r.Workers.Enabled
	var cors struct{ Origins []string }
	for name, to := range map[string]any{"enabled": &s.HTTP.Enabled, "authentication": &s.HTTP.Authentication, "cors": &cors} {
		if v := r.HTTP[name]; len(v) > 0 {
			if err := json.Unmarshal(v, to); err != nil {
				return Stream{}, err
			}
		}
	}
	s.HTTP.Origins = cors.Origins
	return s, nil
}

// body is h as Cloudflare takes it, which replaces all it had: what it had that HTTP does not show stays.
func (h HTTP) body(had map[string]json.RawMessage) map[string]any {
	if !h.Enabled {
		return map[string]any{"enabled": false}
	}
	all := map[string]any{}
	for name, v := range had {
		all[name] = v
	}
	var cors map[string]any
	_ = json.Unmarshal(had["cors"], &cors)
	cors = maps.Clone(cors)
	if cors == nil {
		cors = map[string]any{}
	}
	cors["origins"] = append([]string{}, h.Origins...)
	// Cloudflare's guide and its reference disagree on what goes without a word on authentication, so it is always said.
	all["enabled"], all["authentication"], all["cors"] = true, h.Authentication, cors
	return all
}

// Streams returns every stream of the account, by name.
func (c *Client) Streams(ctx context.Context, accountID string) ([]Stream, error) {
	found, err := session.All(ctx, cfk2.NewStreamService(c.session.Options()...).ListAutoPaging(ctx, cfk2.StreamListParams{AccountID: sdk.String(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Stream, len(found))
	for i, one := range found {
		if list[i], err = streamOf([]byte(one.JSON.RawJSON())); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(list, func(a, b Stream) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// ask sends in and returns the stream of the answer.
func (c *Client) ask(ctx context.Context, method, path string, in any) (Stream, error) {
	// A struct, so that JSON takes an answer without a stream for a failure rather than for one without settings.
	var raw struct{ json.RawMessage }
	if err := c.session.JSON(ctx, method, path, nil, in, &raw); err != nil {
		return Stream{}, err
	}
	return streamOf(raw.RawMessage)
}

// Stream returns the stream with that ID.
func (c *Client) Stream(ctx context.Context, accountID, id string) (Stream, error) {
	return c.ask(ctx, http.MethodGet, path(accountID, id), nil)
}

// Create adds a stream. Its name cannot change later.
func (c *Client) Create(ctx context.Context, accountID, name string, set Settings) (Stream, error) {
	return c.ask(ctx, http.MethodPost, path(accountID), map[string]any{"name": name, "retention_seconds": int64(set.Retention / time.Second), "http": set.HTTP.body(nil), "worker_binding": map[string]bool{"enabled": set.Workers}})
}

// Update reads the stream again, has change edit its settings and sends those that differ. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, id string, change func(*Settings) error) (Stream, error) {
	now, err := c.Stream(ctx, accountID, id)
	if err != nil {
		return Stream{}, err
	}
	next := now.Settings
	next.HTTP.Origins = slices.Clone(next.HTTP.Origins)
	if err := change(&next); err != nil {
		return Stream{}, err
	}
	in := map[string]any{}
	if next.Retention != now.Retention {
		in["retention_seconds"] = int64(next.Retention / time.Second)
	}
	if !next.HTTP.Equal(now.HTTP) {
		in["http"] = next.HTTP.body(now.http)
	}
	if next.Workers != now.Workers {
		in["worker_binding"] = map[string]bool{"enabled": next.Workers}
	}
	if len(in) == 0 {
		return now, nil
	}
	return c.ask(ctx, http.MethodPatch, path(accountID, id), in)
}

// Delete removes the stream with its records and subscriptions. Cloudflare takes the deletion of one that is not there for done.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := cfk2.NewStreamService(c.session.Options()...).Delete(ctx, id, cfk2.StreamDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Subscriptions returns every subscription of the stream, the oldest first.
func (c *Client) Subscriptions(ctx context.Context, accountID, id string) ([]Subscription, error) {
	found, err := session.All(ctx, cfk2.NewStreamSubscriptionService(c.session.Options()...).ListAutoPaging(ctx, id, cfk2.StreamSubscriptionListParams{AccountID: sdk.String(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Subscription, len(found))
	for i, one := range found {
		s := Subscription{ID: one.ID, Name: one.Name, FromStart: one.StartAt.Type == cfk2.StreamSubscriptionListResponseStartAtTypeEarliest, Lag: Lag(one.Lag.Status), Created: one.CreatedAt, Updated: one.ModifiedAt}
		if s.Behind, err = strconv.ParseInt(one.Lag.Records, 10, 64); err != nil && s.Lag == Known {
			s.Lag = Unavailable
		}
		list[i] = s
	}
	return list, nil
}
