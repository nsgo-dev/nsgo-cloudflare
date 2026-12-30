// Package notifications shows and changes an account's notifications: what Cloudflare tells people about, the emails, webhooks and PagerDuty services it tells, and what it has sent. Client is for a program's own use, View for an app's screen.
package notifications

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/alerting"
	"github.com/cloudflare/cloudflare-go/v7/option"
	cfpages "github.com/cloudflare/cloudflare-go/v7/pages"
	"github.com/cloudflare/cloudflare-go/v7/shared"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
)

// The ways a notification is sent, as Record.Mechanism and the keys of Eligible say them.
const (
	ByEmail     = "email"
	ByWebhook   = "webhook"
	ByPagerDuty = "pagerduty"
)

// The filters whose values are IDs of the account's own things, which Choices lists.
const (
	FilterZones    = "zones"
	FilterTunnels  = "tunnel_id"
	FilterTokens   = "token_id"
	FilterProjects = "project_id"
)

// HistoryPage is how many records History returns at a time.
const HistoryPage = 100

// Policy is a notification: what it is about, and who is told.
type Policy struct {
	ID, Name, Description string
	// Type is an AlertType's.
	Type    string
	Enabled bool
	// Interval is how long Cloudflare waits before it tells of the same incident again, such as "30m", where the type has one.
	Interval string
	// Filters narrow what it is about, by the keys of the type's.
	Filters map[string][]string
	To      Recipients
	// Others are the ways of sending this package has no fields for, which an update keeps.
	Others            []string
	Created, Modified time.Time
}

// Recipients are who a policy tells: addresses, and the IDs of webhooks and PagerDuty services.
type Recipients struct {
	Emails, Webhooks, PagerDuty []string
}

// None reports whether nobody is told.
func (r Recipients) None() bool { return len(r.Emails)+len(r.Webhooks)+len(r.PagerDuty) == 0 }

// AlertType is something the account may be told about, in Cloudflare's words.
type AlertType struct {
	ID, Name, Description string
	// Group is the product it belongs to.
	Group   string
	Filters []FilterOption
}

// FilterOption is a filter a type takes.
type FilterOption struct {
	Key string
	// Values are what it may hold, none where anything may be.
	Values []Choice
	// Min and Max are how many of them it holds, Max 0 for any number.
	Min, Max int
}

// Choice is a value of a filter with its name.
type Choice struct{ ID, Name string }

// Webhook is an address Cloudflare posts notifications to. Its secret is never read back.
type Webhook struct {
	ID, Name string
	// Kind is the service at the address, such as "slack", and "generic" for any other.
	Kind string
	// URL has its host alone, as "https://hooks.slack.com/...", since the rest of many is a secret.
	URL                               string
	Created, LastSuccess, LastFailure time.Time
}

// Failing reports whether the last message could not be delivered.
func (w Webhook) Failing() bool { return w.LastFailure.After(w.LastSuccess) }

// Service is a PagerDuty service connected to the account.
type Service struct{ ID, Name string }

// Record is a notification that was sent.
type Record struct {
	ID, PolicyID, Name, Description string
	// Type is an AlertType's.
	Type string
	// Mechanism is how it was sent, and Target to whom: an address, or an ID.
	Mechanism, Target string
	// Body is the message, indented when it is JSON.
	Body string
	Sent time.Time
}

// Client reads and changes the notifications of accounts.
type Client struct {
	s         *session.Session
	policies  *alerting.PolicyService
	webhooks  *alerting.DestinationWebhookService
	pagerDuty *alerting.DestinationPagerdutyService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{s: s, policies: alerting.NewPolicyService(s.Options()...), webhooks: alerting.NewDestinationWebhookService(s.Options()...), pagerDuty: alerting.NewDestinationPagerdutyService(s.Options()...)}
}

func path(accountID, rest string) string {
	return "accounts/" + url.PathEscape(accountID) + "/alerting/v3/" + rest
}

func byName[T any](list []T, name func(T) string) []T {
	slices.SortStableFunc(list, func(a, b T) int { return input.CompareFold(name(a), name(b)) })
	return list
}

// wirePolicy is a policy as the API has it. The SDK's knows neither the filters nor the ways of sending that came after it, and would drop them from an update.
type wirePolicy struct {
	ID          string                       `json:"id,omitempty"`
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Type        string                       `json:"alert_type"`
	Enabled     bool                         `json:"enabled"`
	Interval    string                       `json:"alert_interval,omitempty"`
	Filters     map[string][]string          `json:"filters,omitzero"`
	Mechanisms  map[string][]json.RawMessage `json:"mechanisms"`
	Created     *time.Time                   `json:"created,omitempty"`
	Modified    *time.Time                   `json:"modified,omitempty"`
}

// The keys of the mechanisms this package has fields for.
var mechanisms = []string{"email", "webhooks", "pagerduty"}

// field is the recipients of the mechanism key.
func (r *Recipients) field(key string) *[]string {
	switch key {
	case "email":
		return &r.Emails
	case "webhooks":
		return &r.Webhooks
	}
	return &r.PagerDuty
}

func (w wirePolicy) policy() Policy {
	p := Policy{ID: w.ID, Name: w.Name, Description: w.Description, Type: w.Type, Enabled: w.Enabled, Interval: w.Interval, Filters: filled(w.Filters)}
	for _, key := range mechanisms {
		for _, raw := range w.Mechanisms[key] {
			if id := gjson.GetBytes(raw, "id"); id.Type == gjson.String && id.Str != "" {
				to := p.To.field(key)
				*to = append(*to, id.Str)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(w.Mechanisms)) {
		if len(w.Mechanisms[key]) > 0 && !slices.Contains(mechanisms, key) {
			p.Others = append(p.Others, key)
		}
	}
	if w.Created != nil {
		p.Created = *w.Created
	}
	if w.Modified != nil {
		p.Modified = *w.Modified
	}
	return p
}

// filled is filters without those that hold nothing, never nil.
func filled(filters map[string][]string) map[string][]string {
	out := map[string][]string{}
	for key, values := range filters {
		if len(values) > 0 {
			out[key] = values
		}
	}
	return out
}

// wire is p as a change of was, with the mechanisms of was that p has no fields for.
func (p Policy) wire(was wirePolicy) wirePolicy {
	w := wirePolicy{Name: p.Name, Description: p.Description, Type: p.Type, Enabled: p.Enabled, Interval: p.Interval, Mechanisms: map[string][]json.RawMessage{}}
	// Empty filters take away those there were; a type without any is sent none, as in the examples of the API's reference.
	if filters := filled(p.Filters); len(filters)+len(was.Filters) > 0 {
		w.Filters = filters
	}
	for key, list := range was.Mechanisms {
		if len(list) > 0 && !slices.Contains(mechanisms, key) {
			w.Mechanisms[key] = list
		}
	}
	for _, key := range mechanisms {
		for _, id := range *p.To.field(key) {
			raw, _ := segjson.Marshal(struct {
				ID string `json:"id"`
			}{ID: id})
			w.Mechanisms[key] = append(w.Mechanisms[key], raw)
		}
	}
	return w
}

// Policies returns the account's notifications by name.
func (c *Client) Policies(ctx context.Context, accountID string) ([]Policy, error) {
	var found []wirePolicy
	if err := c.s.JSON(ctx, http.MethodGet, path(accountID, "policies"), nil, nil, &found); err != nil {
		return nil, err
	}
	list := make([]Policy, len(found))
	for i, w := range found {
		list[i] = w.policy()
	}
	return byName(list, func(p Policy) string { return p.Name }), nil
}

// Create adds p and returns its ID.
func (c *Client) Create(ctx context.Context, accountID string, p Policy) (string, error) {
	var made struct{ ID string }
	err := c.s.JSON(ctx, http.MethodPost, path(accountID, "policies"), nil, p.wire(wirePolicy{}), &made)
	return made.ID, err
}

// Update reads the policy again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as do the ways of sending Policy only names. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, id string, change func(*Policy) error) (Policy, error) {
	at := path(accountID, "policies/"+url.PathEscape(id))
	var now wirePolicy
	if err := c.s.JSON(ctx, http.MethodGet, at, nil, nil, &now); err != nil {
		return Policy{}, err
	}
	p := now.policy()
	if err := change(&p); err != nil {
		return Policy{}, err
	}
	return p, c.s.JSON(ctx, http.MethodPut, at, nil, p.wire(now), nil)
}

// Delete removes the policy: nobody is told any more.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := c.policies.Delete(ctx, id, alerting.PolicyDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Test sends a test message to all the policy tells.
func (c *Client) Test(ctx context.Context, accountID, id string) error {
	_, err := c.policies.Test(ctx, id, alerting.PolicyTestParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

// Types returns what the account may be told about, by product and name. Cloudflare leaves out what the account's plans do not include.
func (c *Client) Types(ctx context.Context, accountID string) ([]AlertType, error) {
	var groups map[string][]struct {
		Type        string
		Name        string `json:"display_name"`
		Description string
		Options     []struct {
			Key, Range      string
			AvailableValues []struct{ ID, Description string }
		} `json:"filter_options"`
	}
	if err := c.s.JSON(ctx, http.MethodGet, path(accountID, "available_alerts"), nil, nil, &groups); err != nil {
		return nil, err
	}
	list := []AlertType{}
	for group, types := range groups {
		for _, t := range types {
			one := AlertType{ID: t.Type, Name: cmp.Or(t.Name, t.Type), Description: t.Description, Group: group}
			for _, o := range t.Options {
				f := FilterOption{Key: o.Key}
				f.Min, f.Max = bounds(o.Range)
				for _, v := range o.AvailableValues {
					f.Values = append(f.Values, Choice{ID: v.ID, Name: cmp.Or(v.Description, v.ID)})
				}
				one.Filters = append(one.Filters, f)
			}
			list = append(list, one)
		}
	}
	slices.SortFunc(list, func(a, b AlertType) int {
		return cmp.Or(strings.Compare(a.Group, b.Group), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// bounds reads how many values a filter holds, such as "0-1" and "1-n". What it cannot read is no bound: Cloudflare refuses what is wrong.
func bounds(text string) (least, most int) {
	from, to, _ := strings.Cut(text, "-")
	least, _ = strconv.Atoi(from)
	most, _ = strconv.Atoi(to)
	return least, most
}

// Eligible returns which of ByEmail, ByWebhook and ByPagerDuty the account may use. One that Cloudflare does not name is not in it.
func (c *Client) Eligible(ctx context.Context, accountID string) (map[string]bool, error) {
	var kinds map[string]json.RawMessage
	if err := c.s.JSON(ctx, http.MethodGet, path(accountID, "destinations/eligible"), nil, nil, &kinds); err != nil {
		return nil, err
	}
	type kind struct {
		Type     string
		Eligible bool
	}
	may := map[string]bool{}
	for _, raw := range kinds {
		// The API's reference has a list under each name and shows an example with one object.
		var list []kind
		if segjson.Unmarshal(raw, &list) != nil {
			var one kind
			if err := segjson.Unmarshal(raw, &one); err != nil {
				return nil, err
			}
			list = []kind{one}
		}
		for _, k := range list {
			if k.Type != "" {
				may[k.Type] = k.Eligible
			}
		}
	}
	return may, nil
}

// Webhooks returns the account's webhooks by name.
func (c *Client) Webhooks(ctx context.Context, accountID string) ([]Webhook, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID          string    `json:"id"`
			Name        string    `json:"name"`
			Type        string    `json:"type"`
			URL         string    `json:"url"`
			CreatedAt   time.Time `json:"created_at"`
			LastSuccess time.Time `json:"last_success"`
			LastFailure time.Time `json:"last_failure"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.webhooks.List(ctx, alerting.DestinationWebhookListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Webhook, len(page.Result))
	for i := range page.Result {
		w := &page.Result[i]
		list[i] = Webhook{ID: w.ID, Name: w.Name, Kind: w.Type, URL: w.URL, Created: w.CreatedAt, LastSuccess: w.LastSuccess, LastFailure: w.LastFailure}
	}
	return byName(list, func(w Webhook) string { return w.Name }), nil
}

// AddWebhook adds a webhook and returns its ID. Cloudflare posts a test message to address first, and adds nothing when that is refused. The secret may be empty; Cloudflare sends it along to prove who posts.
func (c *Client) AddWebhook(ctx context.Context, accountID, name, address, secret string) (string, error) {
	params := alerting.DestinationWebhookNewParams{AccountID: sdk.String(accountID), Name: sdk.String(name), URL: sdk.String(address)}
	if secret != "" {
		params.Secret = sdk.String(secret)
	}
	made, err := c.webhooks.New(ctx, params, session.Once())
	if err != nil {
		return "", err
	}
	return made.ID, nil
}

// RenameWebhook gives the webhook another name. Its address and secret cannot change: that takes a new one.
func (c *Client) RenameWebhook(ctx context.Context, accountID, id, name string) error {
	_, err := c.webhooks.Update(ctx, id, alerting.DestinationWebhookUpdateParams{AccountID: sdk.String(accountID), Name: sdk.String(name)})
	return err
}

// DeleteWebhook removes the webhook.
func (c *Client) DeleteWebhook(ctx context.Context, accountID, id string) error {
	_, err := c.webhooks.Delete(ctx, id, alerting.DestinationWebhookDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// PagerDuty returns the PagerDuty services connected to the account by name.
func (c *Client) PagerDuty(ctx context.Context, accountID string) ([]Service, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.pagerDuty.Get(ctx, alerting.DestinationPagerdutyGetParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Service, len(page.Result))
	for i, s := range page.Result {
		list[i] = Service{ID: s.ID, Name: s.Name}
	}
	return byName(list, func(s Service) string { return s.Name }), nil
}

// DisconnectPagerDuty removes every PagerDuty service from the account and from the policies that tell them.
func (c *Client) DisconnectPagerDuty(ctx context.Context, accountID string) error {
	_, err := c.pagerDuty.Delete(ctx, alerting.DestinationPagerdutyDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// History returns a page of what was sent from since until before, pages counting from 1, and whether there may be another. A before that stays the same keeps the pages apart while more is sent.
func (c *Client) History(ctx context.Context, accountID string, since, before time.Time, page int) ([]Record, bool, error) {
	var found []struct {
		ID, Name, Description, Mechanism string
		PolicyID                         string          `json:"policy_id"`
		Type                             string          `json:"alert_type"`
		Kind                             string          `json:"mechanism_type"`
		Body                             json.RawMessage `json:"alert_body"`
		Sent                             time.Time
	}
	q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(HistoryPage)}, "since": {since.UTC().Format(time.RFC3339)}, "before": {before.UTC().Format(time.RFC3339)}}
	if err := c.s.JSON(ctx, http.MethodGet, path(accountID, "history"), q, nil, &found); err != nil {
		return nil, false, err
	}
	list := make([]Record, len(found))
	for i, r := range found {
		list[i] = Record{ID: r.ID, PolicyID: r.PolicyID, Name: r.Name, Description: r.Description, Type: r.Type, Mechanism: r.Kind, Target: r.Mechanism, Body: bodyText(r.Body), Sent: r.Sent}
	}
	return list, len(found) >= HistoryPage, nil
}

// bodyText is a message to read. The API's reference calls it a string and shows an example with an object.
func bodyText(raw json.RawMessage) string {
	var text string
	if segjson.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	if gjson.Valid(text) && gjson.Parse(text).IsObject() {
		var out bytes.Buffer
		if segjson.Indent(&out, []byte(strings.TrimSpace(text)), "", "  ") == nil {
			return out.String()
		}
	}
	return text
}

// Listed reports whether Choices knows what the filter key may hold.
func Listed(key string) bool {
	return slices.Contains([]string{FilterZones, FilterTunnels, FilterTokens, FilterProjects}, key)
}

// Choices returns what a filter for which Listed holds may name, by name: the account's zones, tunnels, Access service tokens or Pages projects.
func (c *Client) Choices(ctx context.Context, accountID, key string) ([]Choice, error) {
	var list []Choice
	var err error
	account := sdk.String(accountID)
	switch key {
	case FilterZones:
		params := cfzones.ZoneListParams{PerPage: sdk.Float(50.0)}
		params.Account.Value, params.Account.Present = cfzones.ZoneListParamsAccount{ID: account}, true
		list, err = choices(ctx, cfzones.NewZoneService(c.s.Options()...).ListAutoPaging(ctx, params),
			func(z cfzones.Zone) Choice { return Choice{z.ID, z.Name} })
	case FilterTunnels:
		list, err = choices(ctx, zero_trust.NewTunnelCloudflaredService(c.s.Options()...).ListAutoPaging(ctx, zero_trust.TunnelCloudflaredListParams{AccountID: account, IsDeleted: sdk.Bool(false), PerPage: sdk.Float(100.0)}),
			func(t shared.CloudflareTunnel) Choice { return Choice{t.ID, t.Name} })
	case FilterTokens:
		list, err = choices(ctx, zero_trust.NewAccessServiceTokenService(c.s.Options()...).ListAutoPaging(ctx, zero_trust.AccessServiceTokenListParams{AccountID: account, PerPage: sdk.Int(int64(100))}),
			func(t zero_trust.ServiceToken) Choice { return Choice{t.ID, t.Name} })
	case FilterProjects:
		list, err = choices(ctx, cfpages.NewProjectService(c.s.Options()...).ListAutoPaging(ctx, cfpages.ProjectListParams{AccountID: account, PerPage: sdk.Int(int64(10))}),
			func(p cfpages.Project) Choice { return Choice{p.ID, p.Name} })
	}
	return byName(list, func(c Choice) string { return c.Name }), err
}

func choices[T any](ctx context.Context, p session.Pager[T], of func(T) Choice) ([]Choice, error) {
	found, err := session.All(ctx, p)
	if err != nil {
		return nil, err
	}
	list := make([]Choice, len(found))
	for i, item := range found {
		list[i] = of(item)
	}
	return list, nil
}
