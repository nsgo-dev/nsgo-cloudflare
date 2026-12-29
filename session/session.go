// Package session holds what every Cloudflare service view needs: who is signed in, how requests are sent and which accounts the credentials reach. It has no views, so a program without a UI can use it too.
package session

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zones"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// DefaultBaseURL is Cloudflare's API.
const DefaultBaseURL = "https://api.cloudflare.com/client/v4/"

// Credentials sign requests: an API token, or the older global API key with the email of its user. A token wins when both are set. Printing or logging them says which, not what they are. What holds them does not always: encoding as JSON keeps the secret, as a JSON log of a struct with them does, and fmt prints it from an unexported field. Do not log such a struct.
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

// String names the kind of credentials c are.
func (c Credentials) String() string {
	switch {
	case c.Token != "":
		return "API token"
	case c.Valid():
		return "global API key"
	}
	return "no credentials"
}

// Format implements fmt.Formatter: %+v and %#v would print the fields of a type that has only String.
func (c Credentials) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }

// LogValue implements slog.LogValuer: a JSON log would hold the fields otherwise.
func (c Credentials) LogValue() slog.Value { return slog.StringValue(c.String()) }

// apply signs req, as the SDK's options do for its own requests.
func (c Credentials) apply(req *http.Request) {
	switch {
	case c.Token != "":
		req.Header.Set("Authorization", "Bearer "+c.Token)
	case c.Key != "":
		req.Header.Set("X-Auth-Email", c.Email)
		req.Header.Set("X-Auth-Key", c.Key)
	}
}

// Config changes how a Session sends requests. The zero value talks to Cloudflare itself.
type Config struct {
	// BaseURL replaces DefaultBaseURL, as for a proxy that adds the credentials itself.
	BaseURL string
	// HTTPClient sends the requests. When nil, one with http.DefaultTransport's settings does, which also notices a connection that went dead. cftest's answers them in the process.
	HTTPClient *http.Client
	// Options are added to every SDK request after the session's own.
	Options []option.RequestOption
	// Pace, when set, has requests wait where they would pass Cloudflare's limit. The sessions of one user share one, since the limit is the user's.
	Pace *Pace
	// ReadOnly has every request that may change something end in ErrReadOnly before it leaves. What goes past the session, by HTTPClient, it does not stop.
	ReadOnly bool
	// OnRequest, when set, hears of every request once its answer began or failed to come, each attempt of the SDK's too. It runs on the goroutine that sent it, so on several at a time, and holds that request up until it returns. What goes past the session, by HTTPClient, it does not hear of.
	OnRequest func(Request)
}

// Request is what Config.OnRequest hears of a request. It has no header, query or body, where secrets are.
type Request struct {
	Method string
	// Path is relative to the API's base, such as "zones/ID/dns_records", and escaped. It may have names in it, such as a KV key's.
	Path string
	// Status is the answer's, 0 when none came.
	Status int
	// Code is Cloudflare's for why it refused, 0 when it did not or gave none.
	Code int64
	// Duration is how long the answer took to begin.
	Duration time.Duration
	// RayID names the request in Cloudflare's own logs.
	RayID string
}

// Session is one signed-in user. It never changes once made, so any goroutine may use it; signing in as someone else makes another Session.
type Session struct {
	// sign adds the credentials to a request. They are kept nowhere else, since a struct's printing reaches its fields: a View holds a Session, and logs hold views.
	sign func(*http.Request)
	// globalKey says that sign adds a user's global key rather than a token.
	globalKey bool
	baseURL   string
	basePath  string
	http      *http.Client
	guarded   *http.Client
	readOnly  bool
	pace      *Pace
	onRequest func(Request)
	// writes counts for Writes, and for the sessions WithToken made.
	writes  *atomic.Int64
	options []option.RequestOption
}

// New returns a session signing requests with c. It sends nothing: Accounts is the usual first request, and fails when Cloudflare refuses c.
func New(c Credentials, config Config) *Session {
	c = c.Trimmed()
	sign := c.apply
	if c.Token != "" {
		bearer := "Bearer " + c.Token
		sign = func(req *http.Request) {
			req.Header.Set("Authorization", bearer)
		}
	}
	s := &Session{sign: sign, globalKey: c.Token == "" && c.Key != "", baseURL: cmp.Or(config.BaseURL, DefaultBaseURL), http: config.HTTPClient, readOnly: config.ReadOnly, pace: config.Pace, onRequest: config.OnRequest, writes: new(atomic.Int64)}
	if !strings.HasSuffix(s.baseURL, "/") {
		s.baseURL += "/"
	}
	if base, err := url.Parse(s.baseURL); err == nil {
		s.basePath = base.EscapedPath()
	}
	if s.http == nil {
		s.http = ownClient()
	}
	s.guarded = guarded(s.http)
	s.options = []option.RequestOption{option.WithBaseURL(s.baseURL), option.WithHTTPClient(s.guarded), option.WithMiddleware(impatient, checked, s.exchange)}
	if c.Token != "" {
		s.options = append(s.options, option.WithHeader("Authorization", "Bearer "+c.Token))
	} else if c.Key != "" {
		s.options = append(s.options, option.WithHeader("X-Auth-Key", c.Key), option.WithHeader("X-Auth-Email", c.Email))
	}
	s.options = append(s.options, config.Options...)
	return s
}

// Options are what to make one of the SDK's services with, so it sends requests as this session: dns.NewRecordService(s.Options()...).
func (s *Session) Options() []option.RequestOption { return slices.Clone(s.options) }

// WithToken returns a session that signs its requests with token instead, as the short-lived ones Cloudflare gives out for uploads.
func (s *Session) WithToken(token string) *Session {
	t := New(Credentials{Token: token}, Config{BaseURL: s.baseURL, HTTPClient: s.http, ReadOnly: s.readOnly, Pace: s.pace, OnRequest: s.onRequest})
	t.writes = s.writes
	return t
}

// Writes is a number that changes as a request that may change something leaves, and again once it is over: what was read while it was another may be out of date. What goes past the session, by HTTPClient, does not count.
func (s *Session) Writes() int64 { return s.writes.Load() }

// exchange sends req by next, once it is its turn, unless the session may not. Every request passes here, each attempt of the SDK's too.
func (s *Session) exchange(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	reads := s.onlyReads(req)
	if s.readOnly && !reads {
		// The SDK tries again unless an answer tells it not to.
		return &http.Response{Header: http.Header{"X-Should-Retry": {"false"}}, Body: http.NoBody}, ErrReadOnly
	}
	if !reads {
		s.writes.Add(1)
		defer s.writes.Add(1)
	}
	if s.pace != nil {
		if err := s.pace.wait(req.Context()); err != nil {
			return nil, err
		}
	}
	if s.onRequest == nil {
		return next(req)
	}
	start := time.Now()
	resp, err := next(req)
	r := Request{Method: req.Method, Path: s.path(req), Duration: time.Since(start)}
	if err == nil {
		r.Status, r.RayID, r.Code = resp.StatusCode, resp.Header.Get("Cf-Ray"), refusalCode(resp)
	}
	s.onRequest(r)
	return resp, err
}

// refusalCode is the first problem's code in a refusal, whose body is still there to read.
func refusalCode(resp *http.Response) int64 {
	if resp.StatusCode < http.StatusBadRequest || resp.Body == nil {
		return 0
	}
	// A refusal is short, and a page of a proxy's is none.
	start, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	rest := io.Reader(resp.Body)
	if err != nil {
		rest = broken{err}
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(start), rest), resp.Body}
	var answer struct {
		Errors []Problem `json:"errors"`
	}
	if segjson.Unmarshal(start, &answer) != nil || len(answer.Errors) == 0 {
		return 0
	}
	return answer.Errors[0].Code
}

// broken is a body that ends in an error.
type broken struct{ err error }

func (b broken) Read([]byte) (int, error) { return 0, b.err }

// path is where req goes, relative to the API's base.
func (s *Session) path(req *http.Request) string {
	return strings.TrimPrefix(req.URL.EscapedPath(), s.basePath)
}

// HTTPClient is the client the session sends requests with, for what goes past the SDK, such as a WebSocket's handshake.
func (s *Session) HTTPClient() *http.Client { return s.http }

// Account is an account the session can reach.
type Account struct {
	ID, Name string
}

// Accounts returns the accounts the credentials reach, by name.
func (s *Session) Accounts(ctx context.Context) ([]Account, error) {
	svc := accounts.NewAccountService(s.options...)
	var list []Account
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"result"`
			Info struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := svc.List(ctx, accounts.AccountListParams{Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(50.0)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum > 1 && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for _, a := range list {
				seen[a.ID] = struct{}{}
			}
		}
		added := 0
		for _, a := range page.Result {
			if seen != nil {
				if _, dup := seen[a.ID]; dup {
					continue
				}
				seen[a.ID] = struct{}{}
			}
			list = append(list, Account{ID: a.ID, Name: a.Name})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if len(list) == 0 {
		// A token for zones alone lists no account, yet each zone names its own.
		zsvc := zones.NewZoneService(s.options...)
		seenAccounts := map[string]struct{}{}
		var seenZones map[string]struct{}
		for pageNum := 1; ; pageNum++ {
			var page struct {
				sdk.Status
				Result []struct {
					ID      string `json:"id"`
					Account struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"account"`
				} `json:"result"`
				Info struct {
					TotalPages int `json:"total_pages"`
				} `json:"result_info"`
			}
			var resp *http.Response
			if _, err := zsvc.List(ctx, zones.ZoneListParams{Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(50.0)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
				if KindOf(err) == KindForbidden {
					break
				}
				return nil, err
			}
			if err := Read(resp, &page); err != nil {
				return nil, err
			}
			if len(page.Result) == 0 {
				break
			}
			if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
				seenZones = make(map[string]struct{}, len(page.Result))
			}
			added := 0
			for _, z := range page.Result {
				if seenZones != nil {
					if _, dup := seenZones[z.ID]; dup {
						continue
					}
					seenZones[z.ID] = struct{}{}
				}
				added++
				if a := z.Account; a.ID != "" {
					if _, ok := seenAccounts[a.ID]; !ok {
						seenAccounts[a.ID] = struct{}{}
						list = append(list, Account{ID: a.ID, Name: cmp.Or(a.Name, a.ID)})
					}
				}
			}
			if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
				break
			}
		}
	}
	if list == nil {
		list = []Account{}
	}
	slices.SortFunc(list, func(a, b Account) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}
