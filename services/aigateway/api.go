// Package aigateway manages an account's AI gateways and reads what went through them: Client for a program's own use, View for an app's screen.
package aigateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/ai_gateway"
	"github.com/cloudflare/cloudflare-go/v7/option"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Gateway is a gateway of an account, which logs, caches and limits the requests sent through it.
type Gateway struct {
	// ID is the name the user gave it, which its URLs hold.
	ID string
	// Default is the gateway requests without a name go through, which Cloudflare makes itself.
	Default bool
	Settings
	Handling
	// DLP, SpendLimits and Exports are set in the dashboard. No method changes them, and those that change something else keep them.
	DLP               []DLPPolicy
	SpendLimits       []SpendLimit
	Exports           []Export
	Created, Modified time.Time
}

// Settings are what a gateway does with requests.
type Settings struct {
	// CacheTTL is how many seconds an answer serves the same request again, up to a month; 0 caches nothing.
	CacheTTL int
	// RateLimit is how many requests may come in RateInterval seconds; 0 limits nothing.
	RateLimit, RateInterval int
	// RateSliding counts the requests of the last RateInterval seconds, rather than starting from 0 at each interval's start.
	RateSliding bool
	// CollectLogs keeps a log of each request.
	CollectLogs bool
	// Authentication refuses requests without a Cloudflare token. New gateways always have it, and it cannot be turned off: Create ignores it, and Update only turns it on.
	Authentication bool
}

// MaxName and MaxCacheTTL are Cloudflare's limits on a gateway's name, in characters, and on CacheTTL.
const (
	MaxName     = 64
	MaxCacheTTL = 30 * 24 * 60 * 60
)

// Client reads and changes the gateways of one account. Any goroutine may use it.
type Client struct {
	session   *session.Session
	accountID string
	base      string
	logs      *ai_gateway.LogService
	secrets   *secretsstore.Client
}

// NewClient returns a client for the account, sending its requests as s.
func NewClient(s *session.Session, accountID string) *Client {
	return &Client{session: s, accountID: accountID, base: "accounts/" + url.PathEscape(accountID) + "/ai-gateway/gateways", logs: ai_gateway.NewLogService(s.Options()...), secrets: secretsstore.NewClient(s)}
}

func (c *Client) path(id string) string { return c.base + "/" + url.PathEscape(id) }

// rawGateway is a gateway as the API writes it.
type rawGateway struct {
	ID             string          `json:"id"`
	Default        bool            `json:"is_default"`
	InternalID     string          `json:"internal_id"`
	StoreID        string          `json:"store_id"`
	SecretFormat   string          `json:"secret_name_format"`
	SecretPrefix   string          `json:"secret_name_prefix"`
	CacheTTL       int             `json:"cache_ttl"`
	RateLimit      int             `json:"rate_limiting_limit"`
	RateInterval   int             `json:"rate_limiting_interval"`
	RateTechnique  string          `json:"rate_limiting_technique"`
	CollectLogs    bool            `json:"collect_logs"`
	Authentication bool            `json:"authentication"`
	RetryAttempts  int             `json:"retry_max_attempts"`
	RetryDelay     int             `json:"retry_delay"`
	RetryBackoff   Backoff         `json:"retry_backoff"`
	LogLimit       int             `json:"log_management"`
	LogStrategy    string          `json:"log_management_strategy"`
	Guardrails     json.RawMessage `json:"guardrails"`
	DLP            json.RawMessage `json:"dlp"`
	SpendLimits    json.RawMessage `json:"spend_limits"`
	OTel           json.RawMessage `json:"otel"`
	Created        stamp           `json:"created_at"`
	Modified       stamp           `json:"modified_at"`
}

// stamp is a time of a gateway, which Cloudflare writes as "2026-12-25 01:38:33" in UTC, though its reference says RFC 3339, or a day. One it cannot read is left zero: a gateway is worth showing without it.
type stamp struct{ time.Time }

func (t *stamp) UnmarshalJSON(data []byte) error {
	var s string
	if segjson.Unmarshal(data, &s) != nil {
		return nil
	}
	for _, layout := range []string{time.DateTime, time.RFC3339, time.DateOnly} {
		if at, err := time.Parse(layout, s); err == nil {
			t.Time = at
			return nil
		}
	}
	return nil
}

func (r rawGateway) gateway() Gateway {
	g := Gateway{ID: r.ID, Default: r.Default, Created: r.Created.Time, Modified: r.Modified.Time, Handling: r.handling(), Settings: Settings{CacheTTL: r.CacheTTL, RateLimit: r.RateLimit, RateInterval: r.RateInterval,
		RateSliding: r.RateTechnique == "sliding", CollectLogs: r.CollectLogs, Authentication: r.Authentication}}
	r.rest(&g)
	return g
}

// gatewaysPage is how many gateways Gateways asks for at once; an account may have 20.
const gatewaysPage = 50

// Gateways returns the account's gateways, by name.
func (c *Client) Gateways(ctx context.Context) ([]Gateway, error) {
	list := []Gateway{}
	seen := map[string]struct{}{}
	for page := 1; ; page++ {
		var raw []rawGateway
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(gatewaysPage)}}
		if err := c.session.JSON(ctx, http.MethodGet, c.base, q, nil, &raw); err != nil {
			return nil, err
		}
		fresh := false
		for _, r := range raw {
			if _, ok := seen[r.ID]; !ok {
				seen[r.ID] = struct{}{}
				fresh = true
				list = append(list, r.gateway())
			}
		}
		if !fresh || len(raw) < gatewaysPage {
			break
		}
	}
	slices.SortFunc(list, func(a, b Gateway) int { return strings.Compare(a.ID, b.ID) })
	return list, nil
}

// Gateway returns the gateway called id.
func (c *Client) Gateway(ctx context.Context, id string) (Gateway, error) {
	var raw rawGateway
	err := c.session.JSON(ctx, http.MethodGet, c.path(id), nil, nil, &raw)
	return raw.gateway(), err
}

// fields writes s into a request's body.
func (s Settings) fields(body map[string]any) {
	body["cache_ttl"], body["collect_logs"] = s.CacheTTL, s.CollectLogs
	body["rate_limiting_limit"], body["rate_limiting_interval"] = 0, 0
	if s.RateLimit > 0 && s.RateInterval > 0 {
		body["rate_limiting_limit"], body["rate_limiting_interval"] = s.RateLimit, s.RateInterval
	}
	body["rate_limiting_technique"] = "fixed"
	if s.RateSliding {
		body["rate_limiting_technique"] = "sliding"
	}
}

// Create makes a gateway called id, whose requests need a token.
func (c *Client) Create(ctx context.Context, id string, s Settings) (Gateway, error) {
	body := map[string]any{"id": id, "cache_invalidate_on_update": false}
	s.fields(body)
	var raw rawGateway
	err := c.session.JSON(ctx, http.MethodPost, c.base, nil, body, &raw)
	return raw.gateway(), err
}

// kept are the settings Update sends back as they are, since the API replaces a gateway whole: what a request leaves out may go back to its default. authentication and store_id are not among them, because leaving those two out is documented to keep them.
var kept = []string{"cache_invalidate_on_update", "byok_only", "dlp", "guardrails", "log_classification", "log_management", "log_management_strategy", "logpush", "logpush_public_key", "multiprovider_enabled",
	"otel", "retry_backoff", "retry_delay", "retry_max_attempts", "spend_limits", "stripe", "workers_ai_billing_mode", "zdr"}

// Update changes the settings of the gateway called id, and leaves those Settings does not have, such as its guardrails, as they are: SetHandling changes some of them.
func (c *Client) Update(ctx context.Context, id string, s Settings) (Gateway, error) {
	return c.change(ctx, id, func(now *Gateway) error {
		now.Settings = s
		return nil
	})
}

// change makes the Settings and the Handling of the gateway called id what to makes of those it has now, unless that fails.
func (c *Client) change(ctx context.Context, id string, to func(now *Gateway) error) (Gateway, error) {
	var answer json.RawMessage
	if err := c.session.JSON(ctx, http.MethodGet, c.path(id), nil, nil, &answer); err != nil {
		return Gateway{}, err
	}
	now, current := map[string]json.RawMessage{}, rawGateway{}
	if err := cmp.Or(segjson.Unmarshal(answer, &now), segjson.Unmarshal(answer, &current)); err != nil {
		return Gateway{}, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	was := current.gateway()
	next := was
	if err := to(&next); err != nil {
		return Gateway{}, err
	}
	body := map[string]any{"cache_invalidate_on_update": false}
	for _, name := range kept {
		if value, ok := now[name]; ok && !bytes.Equal(value, []byte("null")) {
			body[name] = value
		}
	}
	next.Settings.fields(body)
	next.Handling.fields(body, was.Handling)
	if next.Authentication {
		body["authentication"] = true
	}
	var raw rawGateway
	err := c.session.JSON(ctx, http.MethodPut, c.path(id), nil, body, &raw)
	return raw.gateway(), err
}

// Delete deletes the gateway called id. Requests to its URLs fail from then on.
func (c *Client) Delete(ctx context.Context, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, c.path(id), nil, nil, nil))
}

// Log is a request that went through a gateway.
type Log struct {
	ID              string
	Time            time.Time
	Provider, Model string
	// Path is the request's at the provider, such as "chat/completions".
	Path string
	// Success is whether the provider answered without an error, with the HTTP status Status, 0 where the log has none. Cached answers never reached it.
	Success, Cached bool
	Status          int
	Duration        time.Duration
	// TokensIn and TokensOut are 0 where the provider counts none.
	TokensIn, TokensOut int
	// Cost is in US dollars, estimated from the provider's prices.
	Cost float64
	// Metadata is the JSON the request gave to find it by, often empty.
	Metadata string
	// BodiesSkipped is set when the gateway was told not to keep what was sent and answered. Older logs do not say.
	BodiesSkipped bool
	// Event is the whole event of a log from Workers Logs, as Cloudflare has it: some of what it says may have no field here, or be missing from those above. RequestBody and ResponseBody have nothing of such a log. It is nil for one from Logs.
	Event json.RawMessage
}

func logOf(id string, at time.Time, provider, model, path string, success, cached bool, status, duration, in, out int64, cost float64, metadata string, stored, known bool) Log {
	return Log{ID: id, Time: at, Provider: provider, Model: model, Path: path, Success: success, Cached: cached, Status: int(status), Duration: time.Duration(duration) * time.Millisecond,
		TokensIn: int(in), TokensOut: int(out), Cost: cost, Metadata: metadata, BodiesSkipped: known && !stored}
}

// LogQuery narrows Logs and WorkersLogs; its zero value is the newest page of all logs.
type LogQuery struct {
	// Search is text in what Cloudflare knows of a request. In Workers Logs that is all of the event.
	Search string
	// Provider is a provider's name in URLs, such as "openai", and Model a model's whole name.
	Provider, Model string
	// Success and Cached keep the logs that are, or are not; nil keeps both.
	Success, Cached *bool
	// Since leaves out older logs.
	Since time.Time
	// Until, to the second, leaves out newer logs: with it a busy gateway's pages hold still while they are read one after the other.
	Until time.Time
	// Page counts from 1, which 0 is too. Workers Logs has no such numbers: After is the LogPage.After of the page before, empty for the first.
	Page  int
	After string
}

// LogPage is a page of logs, newest first. Next is the page after it, 0 at the end, and After stands for that page in Workers Logs, empty at the end.
type LogPage struct {
	Logs  []Log
	Next  int
	After string
}

// logsPage is how many logs a page has.
const logsPage = 50

// Logs returns a page of the logs of the gateway called id. Without q.Until, new logs move older ones to later pages, so a page can repeat the one before. It has none for an account whose logs are in Workers Logs: see LogsInWorkers.
func (c *Client) Logs(ctx context.Context, id string, q LogQuery) (LogPage, error) {
	page := max(q.Page, 1)
	var answer struct {
		sdk.Status
		Result []struct {
			ID                string    `json:"id"`
			CreatedAt         time.Time `json:"created_at"`
			Provider          string    `json:"provider"`
			Model             string    `json:"model"`
			Path              string    `json:"path"`
			Success           bool      `json:"success"`
			Cached            bool      `json:"cached"`
			StatusCode        int64     `json:"status_code"`
			Duration          int64     `json:"duration"`
			TokensIn          int64     `json:"tokens_in"`
			TokensOut         int64     `json:"tokens_out"`
			Cost              float64   `json:"cost"`
			Metadata          string    `json:"metadata"`
			CollectLogPayload *bool     `json:"collect_log_payload"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.logs.List(ctx, url.PathEscape(id), c.logParams(q), option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return LogPage{}, err
	}
	if err := session.Read(resp, &answer); err != nil {
		return LogPage{}, err
	}
	out := LogPage{Logs: make([]Log, len(answer.Result))}
	for i := range answer.Result {
		l := &answer.Result[i]
		stored := l.CollectLogPayload != nil && *l.CollectLogPayload
		out.Logs[i] = logOf(l.ID, l.CreatedAt, l.Provider, l.Model, l.Path, l.Success, l.Cached, l.StatusCode, l.Duration, l.TokensIn, l.TokensOut, l.Cost, l.Metadata, stored, l.CollectLogPayload != nil)
	}
	if len(out.Logs) == logsPage {
		out.Next = page + 1
	}
	return out, nil
}

// logParams ask Cloudflare for q.
func (c *Client) logParams(q LogQuery) ai_gateway.LogListParams {
	params := ai_gateway.LogListParams{AccountID: sdk.String(c.accountID), Page: sdk.Int(int64(max(q.Page, 1))), PerPage: sdk.Int(int64(logsPage))}
	params.OrderBy.Value, params.OrderBy.Present = ai_gateway.LogListParamsOrderByCreatedAt, true
	params.OrderByDirection.Value, params.OrderByDirection.Present = ai_gateway.LogListParamsOrderByDirectionDesc, true
	if q.Provider != "" {
		params.Provider = sdk.String(q.Provider)
	}
	if q.Model != "" {
		params.Model = sdk.String(q.Model)
	}
	if q.Success != nil {
		params.Success = sdk.Bool(*q.Success)
	}
	if q.Cached != nil {
		params.Cached = sdk.Bool(*q.Cached)
	}
	if q.Search != "" {
		params.Search = sdk.String(q.Search)
	}
	if !q.Since.IsZero() {
		params.StartDate.Value, params.StartDate.Present = q.Since, true
	}
	if !q.Until.IsZero() {
		params.EndDate.Value, params.EndDate.Present = q.Until, true
	}
	return params
}

// Body is what a request sent or was answered. Data is empty where the gateway kept none.
type Body struct {
	Data        []byte
	ContentType string
}

// RequestBody returns what the request of a log sent.
func (c *Client) RequestBody(ctx context.Context, id, logID string) (Body, error) {
	return c.body(ctx, id, logID, "request")
}

// ResponseBody returns what the request of a log was answered.
func (c *Client) ResponseBody(ctx context.Context, id, logID string) (Body, error) {
	return c.body(ctx, id, logID, "response")
}

// body reads a body, which comes as it was stored rather than in the API's envelope. A log without one is not a failure.
func (c *Client) body(ctx context.Context, id, logID, which string) (Body, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, c.path(id)+"/logs/"+url.PathEscape(logID)+"/"+which, nil, "", nil)
	if session.KindOf(err) == session.KindNotFound {
		return Body{}, nil
	}
	if err != nil {
		return Body{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return Body{}, fmt.Errorf("reading the %s: %w", which, err)
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return Body{Data: data, ContentType: contentType}, nil
}

// Provider is an AI provider a gateway passes requests to.
type Provider struct {
	// Slug names it in URLs and logs, such as "openai".
	Slug, Name string
}

// Providers are the providers Cloudflare documents, by name.
var Providers = []Provider{
	{"aws-bedrock", "Amazon Bedrock"}, {"anthropic", "Anthropic"}, {"azure-openai", "Azure OpenAI"}, {"baseten", "Baseten"}, {"cartesia", "Cartesia"}, {"cerebras", "Cerebras"}, {"cohere", "Cohere"},
	{"deepgram", "Deepgram"}, {"deepseek", "DeepSeek"}, {"elevenlabs", "ElevenLabs"}, {"fal", "Fal AI"}, {"google-ai-studio", "Google AI Studio"}, {"google-vertex-ai", "Google Vertex AI"}, {"groq", "Groq"},
	{"huggingface", "Hugging Face"}, {"ideogram", "Ideogram"}, {"mistral", "Mistral AI"}, {"openai", "OpenAI"}, {"openrouter", "OpenRouter"}, {"parallel", "Parallel"}, {"perplexity-ai", "Perplexity"},
	{"replicate", "Replicate"}, {"workers-ai", "Workers AI"}, {"grok", "xAI"},
}

// ProviderName is the name of the provider with that slug, the slug itself for one Providers does not have.
func ProviderName(slug string) string {
	if i := slices.IndexFunc(Providers, func(p Provider) bool { return p.Slug == slug }); i >= 0 {
		return Providers[i].Name
	}
	return slug
}

// ProviderURL is the base URL that takes a provider's own API through the gateway called id, in place of the provider's base URL.
func (c *Client) ProviderURL(id, provider string) string {
	return "https://gateway.ai.cloudflare.com/v1/" + url.PathEscape(c.accountID) + "/" + url.PathEscape(id) + "/" + url.PathEscape(provider)
}

// CompatURL is the base URL for OpenAI's SDKs that reaches every provider, by models named as "anthropic/claude-sonnet-4-5", and the gateway's dynamic routes, as "dynamic/NAME".
func (c *Client) CompatURL(id string) string { return c.ProviderURL(id, "compat") }

// RESTURL is the base URL of Cloudflare's own API for models, which goes through the gateway a request names in GatewayHeader. It takes OpenAI's requests at chat/completions and responses, and Anthropic's at messages.
func (c *Client) RESTURL() string {
	return session.DefaultBaseURL + "accounts/" + url.PathEscape(c.accountID) + "/ai/v1"
}

const (
	// GatewayHeader names the gateway in requests to RESTURL.
	GatewayHeader = "cf-aig-gateway-id"
	// AuthorizationHeader holds "Bearer " and a Cloudflare token in requests to ProviderURL and CompatURL, beside the provider's own key in Authorization.
	AuthorizationHeader = "cf-aig-authorization"
)

// validName is the pattern of Cloudflare's API reference.
var validName = regexp.MustCompile(`^[a-z0-9_]+(?:-[a-z0-9_]+)*$`)

// ValidName reports whether Cloudflare takes name for a new gateway: lowercase letters, digits and _, with single hyphens between them.
func ValidName(name string) bool { return len(name) <= MaxName && validName.MatchString(name) }

// sortedProviders is what a filter offers: the documented providers, the account's own and those of logs, by name.
func sortedProviders(logs []Log, own []CustomProvider) []Provider {
	out := slices.Clone(Providers)
	for _, p := range own {
		out = append(out, p.Provider())
	}
	for _, l := range logs {
		if l.Provider != "" && !slices.ContainsFunc(out, func(p Provider) bool { return p.Slug == l.Provider }) {
			out = append(out, Provider{l.Provider, l.Provider})
		}
	}
	slices.SortFunc(out, func(a, b Provider) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), strings.Compare(a.Slug, b.Slug))
	})
	return out
}
