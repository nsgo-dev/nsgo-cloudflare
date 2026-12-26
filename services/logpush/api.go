// Package logpush shows the Logpush jobs of an account or of a website, which send its logs elsewhere, turns them on and off, deletes them and creates those that send to R2 or to an HTTPS address: Client for a program's own use, View for an app's screen.
package logpush

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Owner is whose logs a job sends: an account's or a website's, by the ID of one of them.
type Owner struct{ AccountID, ZoneID string }

func (o Owner) path(parts ...string) string {
	p := "accounts/" + url.PathEscape(o.AccountID)
	if o.ZoneID != "" {
		p = "zones/" + url.PathEscape(o.ZoneID)
	}
	p += "/logpush"
	for _, one := range parts {
		p += "/" + url.PathEscape(one)
	}
	return p
}

// Dataset is a kind of logs, such as "http_requests".
type Dataset string

// WorkersTraces are the logs of the account's Workers, which Workers Paid sends. HTTPRequests are those of websites.
const (
	WorkersTraces Dataset = "workers_trace_events"
	HTTPRequests  Dataset = "http_requests"
)

// names are what Cloudflare calls its datasets, in any language.
var names = map[Dataset]string{
	"access_requests": "Access Requests", "account_abuse_protection_events": "Account Abuse Protection Events", "ai_gateway_events": "AI Gateway Events", "audit_logs": "Audit Logs", "audit_logs_v2": "Audit Logs v2", "biso_user_actions": "Browser Isolation User Actions",
	"casb_findings": "CASB Findings", "device_posture_results": "Device Posture Results", "dex_application_tests": "DEX Application Tests", "dex_device_state_events": "DEX Device State Events", "dlp_forensic_copies": "DLP Forensic Copies", "dns_firewall_logs": "DNS Firewall Logs", "dns_logs": "DNS Logs",
	"email_security_alerts": "Email Security Alerts", "email_security_post_delivery_events": "Email Security Post-Delivery Events", "firewall_events": "Firewall Events", "gateway_dns": "Gateway DNS", "gateway_http": "Gateway HTTP", "gateway_network": "Gateway Network", HTTPRequests: "HTTP Requests",
	"ipsec_logs": "IPsec Logs", "magic_bgp_logs": "Magic BGP Logs", "magic_ids_detections": "Magic IDS Detections", "mcp_portal_logs": "MCP Portal Logs", "mnm_flow_logs": "Magic Network Monitoring Flow Logs", "nel_reports": "NEL Reports", "network_analytics_logs": "Network Analytics Logs", "page_shield_events": "Page Shield Events",
	"sinkhole_http_logs": "Sinkhole HTTP Logs", "spectrum_events": "Spectrum Events", "ssh_logs": "SSH Logs", "turnstile_events": "Turnstile Events", "warp_config_changes": "WARP Config Changes", "warp_toggle_changes": "WARP Toggle Changes", "websocket_analytics": "WebSocket Analytics",
	WorkersTraces: "Workers Trace Events", "zaraz_events": "Zaraz Events", "zero_trust_network_sessions": "Zero Trust Network Session Logs", "zero_trust_risk_events": "Zero Trust Risk Events",
}

// String is what Cloudflare calls the dataset.
func (d Dataset) String() string {
	if name := names[d]; name != "" {
		return name
	}
	return string(d)
}

// zoneOnly are the datasets that only a website's jobs send, and ofBoth those that an account's do too, for all of its websites.
var (
	zoneOnly = []Dataset{"dns_logs", "nel_reports", "page_shield_events", "spectrum_events", "zaraz_events"}
	ofBoth   = []Dataset{HTTPRequests, "firewall_events", "account_abuse_protection_events", "websocket_analytics"}
)

// Datasets are those a job of o can send, by name. Which of them the account has depends on its plan.
func (o Owner) Datasets() []Dataset {
	var list []Dataset
	for d := range names {
		if o.ZoneID != "" && (slices.Contains(zoneOnly, d) || slices.Contains(ofBoth, d)) || o.ZoneID == "" && !slices.Contains(zoneOnly, d) {
			list = append(list, d)
		}
	}
	slices.SortFunc(list, func(a, b Dataset) int {
		return strings.Compare(strings.ToLower(a.String()), strings.ToLower(b.String()))
	})
	return list
}

// Job sends the logs of a dataset somewhere, in batches.
type Job struct {
	ID int64
	// Name is empty for a job without one.
	Name    string
	Dataset Dataset
	// Destination is where the logs go: a bucket with its path, or the host alone of anything else, whose path may hold a password. What Cloudflare keeps to sign in there is never part of it.
	Destination string
	Enabled     bool
	// Error is why the last delivery failed, empty once one succeeded again, and Failed when it did.
	Error  string
	Failed time.Time
	// Delivered is up to when the logs have arrived, zero when none have yet.
	Delivered time.Time
	// Fields are the names of what is sent of each log.
	Fields []string
	// Format is "ndjson", "csv" or empty for the first of them, and Sample the share of logs that is sent, from 0 to 1.
	Format string
	Sample float64
}

// shown is a destination without what signs in to it.
func shown(destination string) string {
	destination, _, _ = strings.Cut(strings.TrimSpace(destination), "?")
	destination, _, _ = strings.Cut(destination, "#")
	scheme, rest, ok := strings.Cut(destination, "://")
	if !ok {
		return ""
	}
	host, path, _ := strings.Cut(rest, "/")
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if stores(scheme) && path != "" {
		host += "/" + path
	}
	return scheme + "://" + host
}

// stores reports whether a destination of the scheme is a bucket, whose path is that of a folder and holds no password.
func stores(scheme string) bool {
	return slices.Contains([]string{"r2", "s3", "gs", "azure"}, strings.ToLower(scheme))
}

// address goes on to the next space, since an address written by hand may have quotes in it.
var address = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)

// clean is a message about a job to destination, which may be empty when it is not known, with the addresses in it as shown makes them, since one may be the destination, and without what of its query stands elsewhere.
func clean(message, destination string) string {
	message = address.ReplaceAllStringFunc(message, func(found string) string {
		// What ends a sentence or a quotation is not of the address.
		to := strings.TrimRight(found, `.,:;)"'>`)
		return shown(to) + found[len(to):]
	})
	for _, secret := range secrets(destination) {
		message = strings.ReplaceAll(message, secret, "…")
	}
	return message
}

// secrets are the words of a destination that may sign in to it, the longest first, as they are and as an address has them. A word of a few letters is no password, and would take others with it.
func secrets(destination string) []string {
	const shortest = 6
	at, query, _ := strings.Cut(destination, "?")
	// Without a scheme shown has nothing to go by, and with one it made the address safe already.
	list := []string{destination}
	if scheme, rest, ok := strings.Cut(at, "://"); ok {
		list = nil
		if _, path, _ := strings.Cut(rest, "/"); !stores(scheme) {
			list = append(list, path)
		}
	}
	for one := range strings.SplitSeq(query, "&") {
		name, raw, _ := strings.Cut(one, "=")
		if name == "region" || name == "account-id" {
			continue
		}
		list = append(list, raw)
		if value, err := url.QueryUnescape(raw); err == nil {
			list = append(append(list, value), strings.Fields(value)...)
		}
	}
	list = slices.DeleteFunc(list, func(s string) bool { return len(s) < shortest })
	slices.SortFunc(list, func(a, b string) int { return len(b) - len(a) })
	return list
}

// Client reads and changes the jobs of accounts and websites.
type Client struct{ session *session.Session }

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client { return &Client{session: s} }

type job struct {
	ID          int64
	Name        string
	Dataset     Dataset
	Destination string `json:"destination_conf"`
	// Sanitized is the destination as Cloudflare shows it.
	Sanitized string `json:"destination_name"`
	Enabled   bool
	Error     string    `json:"error_message"`
	Failed    time.Time `json:"last_error"`
	Delivered time.Time `json:"last_complete"`
	Options   string    `json:"logpull_options"`
	Output    struct {
		Fields []string `json:"field_names"`
		Format string   `json:"output_type"`
		Sample *float64 `json:"sample_rate"`
	} `json:"output_options"`
}

func (j job) public() Job {
	one := Job{ID: j.ID, Name: j.Name, Dataset: j.Dataset, Destination: shown(j.Destination), Enabled: j.Enabled, Error: clean(j.Error, j.Destination), Failed: j.Failed, Delivered: j.Delivered, Fields: j.Output.Fields, Format: j.Output.Format, Sample: 1}
	if one.Destination == "" {
		one.Destination = shown(j.Sanitized)
	}
	// Jobs from before output_options have their fields in a query.
	if old, err := url.ParseQuery(j.Options); err == nil && len(one.Fields) == 0 && old.Get("fields") != "" {
		one.Fields = strings.Split(old.Get("fields"), ",")
	}
	if j.Output.Sample != nil && *j.Output.Sample > 0 {
		one.Sample = *j.Output.Sample
	}
	return one
}

// ask is the session's JSON, whose refusal may repeat the destination of a job: what signs in there is taken out. destination is empty where only Cloudflare knows it.
func (c *Client) ask(ctx context.Context, method, path string, in, out any, destination string) error {
	err := c.session.JSON(ctx, method, path, nil, in, out)
	refused, ok := session.AsAPIError(err)
	if !ok {
		return err
	}
	said := *refused
	said.Problems = slices.Clone(refused.Problems)
	for i, p := range said.Problems {
		said.Problems[i].Message = clean(p.Message, destination)
	}
	return &said
}

// Jobs returns every job of o, by name.
func (c *Client) Jobs(ctx context.Context, o Owner) ([]Job, error) {
	var found []job
	if err := c.ask(ctx, http.MethodGet, o.path("jobs"), nil, &found, ""); err != nil {
		return nil, err
	}
	list := make([]Job, len(found))
	for i, j := range found {
		list[i] = j.public()
	}
	slices.SortStableFunc(list, func(a, b Job) int { return strings.Compare(strings.ToLower(a.Title()), strings.ToLower(b.Title())) })
	return list, nil
}

// Title is the job's name, or its dataset's when it has none.
func (j Job) Title() string {
	if j.Name != "" {
		return j.Name
	}
	return j.Dataset.String()
}

// Job returns the job with that ID.
func (c *Client) Job(ctx context.Context, o Owner, id int64) (Job, error) {
	var found job
	err := c.ask(ctx, http.MethodGet, o.path("jobs", strconv.FormatInt(id, 10)), nil, &found, "")
	return found.public(), err
}

// Switch turns the job on or off and leaves the rest of it as it is. Cloudflare drops the logs of the time it is off.
func (c *Client) Switch(ctx context.Context, o Owner, id int64, on bool) (Job, error) {
	var now job
	err := c.ask(ctx, http.MethodPut, o.path("jobs", strconv.FormatInt(id, 10)), map[string]bool{"enabled": on}, &now, "")
	return now.public(), err
}

// Delete removes the job. What it sent stays where it is.
func (c *Client) Delete(ctx context.Context, o Owner, id int64) error {
	return session.Gone(c.ask(ctx, http.MethodDelete, o.path("jobs", strconv.FormatInt(id, 10)), nil, nil, ""))
}

// Fields returns the names of what a log of the dataset can have, sorted.
func (c *Client) Fields(ctx context.Context, o Owner, d Dataset) ([]string, error) {
	var found map[string]json.RawMessage
	err := c.session.JSON(ctx, http.MethodGet, o.path("datasets", string(d), "fields"), nil, nil, &found)
	return slices.Sorted(maps.Keys(found)), err
}

// Bucket is an R2 bucket to send logs to, with the key of the S3 API that writes there.
type Bucket struct {
	AccountID string
	Name      string
	// Path is where in the bucket the files go, empty for its top. Daily puts those of each day into a folder of their own.
	Path              string
	Daily             bool
	AccessKey, Secret string
}

// destination is where the logs go in Cloudflare's words, which hold the secret.
func (b Bucket) destination() string {
	to := "r2://" + b.Name
	for part := range strings.SplitSeq(b.Path, "/") {
		if part != "" {
			// {DATE} becomes the day, and has to stay as it is.
			to += "/" + strings.NewReplacer("%7B", "{", "%7D", "}").Replace(url.PathEscape(part))
		}
	}
	if b.Daily {
		to += "/{DATE}"
	}
	return to + "?account-id=" + encode(b.AccountID) + "&access-key-id=" + encode(b.AccessKey) + "&secret-access-key=" + encode(b.Secret)
}

// Endpoint is an HTTPS address that takes logs by POST, gzip-compressed.
type Endpoint struct {
	// URL is an https address, whose query goes along.
	URL string
	// Header and Secret are a header that every request has, such as Authorization, when set.
	Header, Secret string
}

func (e Endpoint) destination() string {
	to := e.URL
	if e.Header != "" {
		if strings.Contains(to, "?") {
			to += "&"
		} else {
			to += "?"
		}
		to += "header_" + encode(e.Header) + "=" + encode(e.Secret)
	}
	return to
}

// encode is s in a query, with %20 for a space, which Cloudflare asks for.
func encode(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// Destination is where a new job sends its logs: a Bucket or an Endpoint.
type Destination interface{ destination() string }

// ErrFields is a new job without a field to send.
var ErrFields = errors.New("a Logpush job needs at least one field")

// Create adds a job that sends the fields of the dataset's logs as lines of JSON with times such as 2026-01-31T00:00:00Z, and turns it on. Cloudflare writes a test file to the destination first and refuses one that does not take it. An error never has what signs in there in it.
func (c *Client) Create(ctx context.Context, o Owner, name string, d Dataset, fields []string, to Destination) (Job, error) {
	if len(fields) == 0 {
		return Job{}, ErrFields
	}
	in := map[string]any{"name": name, "dataset": d, "destination_conf": to.destination(), "enabled": true, "output_options": map[string]any{"field_names": fields, "output_type": "ndjson", "timestamp_format": "rfc3339"}}
	var made job
	err := c.ask(ctx, http.MethodPost, o.path("jobs"), in, &made, to.destination())
	return made.public(), err
}
