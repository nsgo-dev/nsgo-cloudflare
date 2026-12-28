// Package audit shows an account's audit log: who changed what, when and from where. Client reads it without a UI; View is the page an app embeds.
package audit

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Retention is how long Cloudflare keeps the entries.
const Retention = 18 * 30 * 24 * time.Hour

// PageSize is how many entries List asks for at once.
const PageSize = 100

// Client reads audit logs: version 2 of Cloudflare's, and version 1 where an account has no other.
type Client struct{ s *session.Session }

// NewClient returns a client sending its requests through s.
func NewClient(s *session.Session) *Client { return &Client{s} }

// The actions version 2 knows. ActionChanges is every one but Viewed, which Cloudflare's dashboard leaves out as well, and ActionAll leaves none out.
const (
	ActionChanges = ""
	ActionAll     = "all"
	Created       = "create"
	Updated       = "update"
	Deleted       = "delete"
	Viewed        = "view"
)

// Result is how an action went.
type Result string

const (
	Succeeded Result = "success"
	Failed    Result = "failure"
)

// ErrOnlyV2 is returned for a Filter that only version 2 of the log knows, in an account that has none.
var ErrOnlyV2 = errors.New("this account's audit log cannot be filtered by result, product or resource")

// Entry is something done in the account. What the log's version does not tell is empty.
type Entry struct {
	ID   string
	Time time.Time
	// Legacy is whether the entry is version 1's, whose actions are Cloudflare's own words, such as "rec_set".
	Legacy bool
	// Action is what was done, and Description says it in a few words.
	Action, Description string
	Failed              bool

	Actor    Actor
	Resource Resource
	// ZoneID and ZoneName are the zone it was done in, if any.
	ZoneID, ZoneName string
	Request          Request

	// Old and New are what version 1 says of the resource before and after. For version 2, see Client.Before.
	Old, New string
	// Metadata is what version 1 adds, as JSON.
	Metadata string
	// Raw is the entry as Cloudflare gives it.
	Raw string
}

// Actor is who did it.
type Actor struct {
	ID, Email, IP string
	// Type is "user", "account", "system", "cloudflare_admin" or "delegated_service".
	Type string
	// Context is how they reached Cloudflare: "dash", "api_token", "api_key" and so on.
	Context            string
	TokenID, TokenName string
}

// Name is the best there is to call the actor by, or "".
func (a Actor) Name() string {
	for _, name := range []string{a.Email, a.TokenName, a.TokenID, a.ID} {
		if name != "" {
			return name
		}
	}
	return ""
}

// Resource is what it was done to. Scope is "accounts", "zones" or "user".
type Resource struct{ ID, Type, Product, Scope string }

// Request is the API request that did it, with its body and the answer's as JSON.
type Request struct {
	Method, URI, Ray, Agent string
	Status                  int
	Body, Answer            string
}

// Filter narrows the log. Since and Before bound it, the last 30 days when zero.
type Filter struct {
	Since, Before time.Time
	// Actor is an email, an IP address or the name of an API token. Version 1 knows no names of tokens.
	Actor string
	// Action is one of the constants, or for version 1 a word of its own.
	Action string
	// Zone is a website's name, or for version 2 its ID.
	Zone string
	// Result, Product and ResourceID are version 2's alone, and any when empty. Product is a value of Client.Products.
	Result              Result
	Product, ResourceID string
}

// bounded is f with the times it leaves out.
func (f Filter) bounded() Filter {
	if f.Before.IsZero() {
		f.Before = time.Now()
	}
	if f.Since.IsZero() {
		f.Since = f.Before.AddDate(0, 0, -30)
	}
	return f
}

// Cursor is where a Page goes on. The zero Cursor is the newest entry.
type Cursor struct {
	legacy bool
	page   int
	next   string
}

// Page is some entries, the newest first.
type Page struct {
	Entries []Entry
	// Legacy is whether the account only has version 1.
	Legacy bool
	// Next gives the following page of the same Filter, if there is More.
	Next Cursor
	More bool
}

// List returns the page of the account's log at after. Keep the filter's times for the next one, so that new entries do not shift the pages.
func (c *Client) List(ctx context.Context, accountID string, f Filter, after Cursor) (Page, error) {
	return c.list(ctx, accountID, f.bounded(), after, PageSize)
}

func (c *Client) list(ctx context.Context, accountID string, f Filter, after Cursor, size int) (Page, error) {
	if after.legacy {
		return c.older(ctx, accountID, f, after, size)
	}
	q := span(f.Since, f.Before)
	q.Set("limit", strconv.Itoa(size))
	switch f.Action {
	case ActionAll:
	case ActionChanges:
		q.Set("action_type.not", Viewed)
	default:
		q.Set("action_type", f.Action)
	}
	if actor := strings.TrimSpace(f.Actor); isAddress(actor) {
		q.Set("actor_ip_address", actor)
	} else if strings.Contains(actor, "@") {
		q.Set("actor_email", actor)
	} else if actor != "" {
		q.Set("actor_token_name", actor)
	}
	if zone := input.Host(f.Zone); isID(zone) {
		q.Set("zone_id", zone)
	} else if zone != "" {
		q.Set("zone_name", zone)
	}
	for name, value := range map[string]string{"action_result": string(f.Result), "resource_product": f.Product, "resource_id": strings.TrimSpace(f.ResourceID)} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if after.next != "" {
		q.Set("cursor", after.next)
	}
	path := "accounts/" + url.PathEscape(accountID) + "/logs/audit"
	entries, info, err := c.read(ctx, path, q)
	if after == (Cursor{}) && absent(err) {
		page, older := c.older(ctx, accountID, f, Cursor{legacy: true, page: 1}, size)
		if older != nil && absent(older) {
			older = err
		}
		return page, older
	}
	// A cursor that repeats would never end.
	return Page{Entries: entries, Next: Cursor{next: info.Cursor}, More: info.Cursor != "" && info.Cursor != after.next && len(entries) > 0}, err
}

// Product is what a Filter's Product may be, by Cloudflare's names for it and for the group it belongs to.
type Product struct{ Value, Label, Group string }

// Products returns the products the log can be filtered by, group after group.
func (c *Client) Products(ctx context.Context, accountID string) ([]Product, error) {
	type named struct {
		Value string `json:"value"`
		Label string `json:"label"`
	}
	var groups []struct {
		named
		Products []named `json:"products"`
	}
	if err := c.s.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/logs/audit/product_categories", nil, nil, &groups); err != nil {
		return nil, err
	}
	var list []Product
	for _, g := range groups {
		for _, p := range g.Products {
			if p.Value != "" && !slices.ContainsFunc(list, func(o Product) bool { return o.Value == p.Value }) {
				list = append(list, Product{Value: p.Value, Label: cmp.Or(p.Label, p.Value), Group: cmp.Or(g.Label, g.Value)})
			}
		}
	}
	return list, nil
}

func span(since, before time.Time) url.Values {
	return url.Values{"since": {since.UTC().Format(time.RFC3339)}, "before": {before.UTC().Format(time.RFC3339)}, "direction": {"desc"}}
}

// isID reports whether s looks like a zone's ID, which no name does.
func isID(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == 32
}

func isAddress(s string) bool {
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

// absent reports whether err says that the API has no such path, rather than that something is wrong with the request.
func absent(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && (e.Status == http.StatusNotFound || slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == 7000 || p.Code == 7003 }))
}

// info is what version 2 says about a page.
type info struct {
	Cursor string `json:"cursor"`
	Status string `json:"history_status"`
}

// read returns a page of version 2. The SDK's own method looks for the cursor in the wrong place, and cuts the times to days.
func (c *Client) read(ctx context.Context, path string, q url.Values) ([]Entry, info, error) {
	var answer struct {
		Success *bool             `json:"success"`
		Errors  []session.Problem `json:"errors"`
		Result  []json.RawMessage `json:"result"`
		Info    info              `json:"result_info"`
	}
	if err := c.get(ctx, path, q, &answer); err != nil {
		return nil, info{}, err
	}
	if answer.Success != nil && !*answer.Success {
		return nil, info{}, &session.APIError{Status: http.StatusOK, Problems: answer.Errors}
	}
	entries := make([]Entry, 0, len(answer.Result))
	var indentBuf bytes.Buffer
	for _, raw := range answer.Result {
		e, err := entryOf(raw, &indentBuf)
		if err != nil {
			return nil, info{}, err
		}
		entries = append(entries, e)
	}
	return entries, answer.Info, nil
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	resp, err := c.s.Do(ctx, http.MethodGet, path, q, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return nil
}

func entryOf(raw json.RawMessage, buf *bytes.Buffer) (Entry, error) {
	var v struct {
		ID     string `json:"id"`
		Action struct {
			Description string    `json:"description"`
			Result      string    `json:"result"`
			Time        time.Time `json:"time"`
			Type        string    `json:"type"`
		} `json:"action"`
		Actor struct {
			ID      string `json:"id"`
			Context string `json:"context"`
			Email   string `json:"email"`
			IP      string `json:"ip_address"`
			Type    string `json:"type"`
			// Token is what Cloudflare sends; its reference and the SDK have token_id and token_name instead.
			Token struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"token"`
			TokenID   string `json:"token_id"`
			TokenName string `json:"token_name"`
		} `json:"actor"`
		Raw struct {
			Ray    string `json:"cf_ray_id"`
			Method string `json:"method"`
			Status int    `json:"status_code"`
			URI    string `json:"uri"`
			Agent  string `json:"user_agent"`
		} `json:"raw"`
		Resource struct {
			ID       string          `json:"id"`
			Product  string          `json:"product"`
			Type     string          `json:"type"`
			Scope    json.RawMessage `json:"scope"`
			Request  json.RawMessage `json:"request"`
			Response json.RawMessage `json:"response"`
		} `json:"resource"`
		Zone struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"zone"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return Entry{}, fmt.Errorf("reading an audit log entry: %w", err)
	}
	return Entry{ID: v.ID, Time: v.Action.Time, Action: v.Action.Type, Description: v.Action.Description, Failed: v.Action.Result == "failure",
		Actor:    Actor{ID: v.Actor.ID, Email: v.Actor.Email, IP: v.Actor.IP, Type: v.Actor.Type, Context: v.Actor.Context, TokenID: cmp.Or(v.Actor.Token.ID, v.Actor.TokenID), TokenName: cmp.Or(v.Actor.Token.Name, v.Actor.TokenName)},
		Resource: Resource{ID: v.Resource.ID, Type: v.Resource.Type, Product: v.Resource.Product, Scope: textWithBuf(v.Resource.Scope, buf)},
		ZoneID:   v.Zone.ID, ZoneName: v.Zone.Name,
		Request: Request{Method: v.Raw.Method, URI: v.Raw.URI, Ray: v.Raw.Ray, Agent: v.Raw.Agent, Status: v.Raw.Status, Body: textWithBuf(v.Resource.Request, buf), Answer: textWithBuf(v.Resource.Response, buf)},
		Raw:     indentedWithBuf(raw, buf)}, nil
}

// older returns a page of version 1.
func (c *Client) older(ctx context.Context, accountID string, f Filter, at Cursor, size int) (Page, error) {
	if f.Result != "" || f.Product != "" || f.ResourceID != "" {
		return Page{Legacy: true}, ErrOnlyV2
	}
	q := span(f.Since, f.Before)
	q.Set("per_page", strconv.Itoa(size))
	q.Set("page", strconv.Itoa(at.page))
	if actor := strings.TrimSpace(f.Actor); isAddress(actor) {
		q.Set("actor.ip", actor)
	} else if actor != "" {
		q.Set("actor.email", actor)
	}
	if action := strings.TrimSpace(f.Action); action != ActionChanges && action != ActionAll {
		q.Set("action.type", action)
	}
	if zone := input.Host(f.Zone); zone != "" {
		q.Set("zone.name", zone)
	}
	var list []json.RawMessage
	if err := c.s.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/audit_logs", q, nil, &list); err != nil {
		return Page{Legacy: true}, err
	}
	page := Page{Legacy: true, Entries: make([]Entry, 0, len(list)), Next: Cursor{legacy: true, page: at.page + 1}, More: len(list) >= size}
	var indentBuf bytes.Buffer
	for _, raw := range list {
		e, err := olderEntryOf(raw, &indentBuf)
		if err != nil {
			return Page{Legacy: true}, err
		}
		page.Entries = append(page.Entries, e)
	}
	return page, nil
}

func olderEntryOf(raw json.RawMessage, buf *bytes.Buffer) (Entry, error) {
	var v struct {
		ID     string    `json:"id"`
		When   time.Time `json:"when"`
		Action struct {
			// Result is a boolean, and in older answers its text.
			Result json.RawMessage `json:"result"`
			Type   string          `json:"type"`
		} `json:"action"`
		Actor struct {
			ID    string `json:"id"`
			Email string `json:"email"`
			IP    string `json:"ip"`
			Type  string `json:"type"`
		} `json:"actor"`
		Interface string          `json:"interface"`
		Metadata  json.RawMessage `json:"metadata"`
		Old       json.RawMessage `json:"oldValue"`
		New       json.RawMessage `json:"newValue"`
		Resource  struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return Entry{}, fmt.Errorf("reading an audit log entry: %w", err)
	}
	var zone struct {
		ID   string `json:"zone_id"`
		Name string `json:"zone_name"`
	}
	// Metadata has whatever the action has to say, not always as an object.
	if meta := bytes.TrimSpace(v.Metadata); len(meta) > 0 && meta[0] == '{' {
		_ = json.Unmarshal(meta, &zone)
	}
	return Entry{ID: v.ID, Time: v.When, Legacy: true, Action: v.Action.Type, Failed: strings.Trim(string(v.Action.Result), `"`) == "false",
		Actor: Actor{ID: v.Actor.ID, Email: v.Actor.Email, IP: v.Actor.IP, Type: v.Actor.Type, Context: v.Interface}, Resource: Resource{ID: v.Resource.ID, Type: v.Resource.Type},
		ZoneID: zone.ID, ZoneName: zone.Name, Old: textWithBuf(v.Old, buf), New: textWithBuf(v.New, buf), Metadata: textWithBuf(v.Metadata, buf), Raw: indentedWithBuf(raw, buf)}, nil
}

// textWithBuf is a value as people read it: a string without its quotes, which may itself hold JSON, and JSON on lines of its own. Nothing, and an empty object or list, are "".
func textWithBuf(raw json.RawMessage, buf *bytes.Buffer) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if len(trimmed) >= 2 && trimmed[len(trimmed)-1] == '"' && bytes.IndexByte(trimmed[1:len(trimmed)-1], '\\') < 0 {
			inner := trimmed[1 : len(trimmed)-1]
			simple := true
			for i := 0; i < len(inner); i++ {
				if inner[i] < 0x20 || inner[i] == '"' {
					simple = false
					break
				}
			}
			if simple {
				s = strings.TrimSpace(string(inner))
				if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
					return s
				}
				trimmed = bytes.TrimSpace([]byte(s))
				goto format
			}
		}
		if json.Unmarshal(trimmed, &s) == nil {
			if s = strings.TrimSpace(s); !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
				return s
			}
			trimmed = bytes.TrimSpace([]byte(s))
		}
	}
format:
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case 'n':
		if len(trimmed) == 4 && string(trimmed) == "null" {
			return ""
		}
	case '{':
		if len(trimmed) == 2 && trimmed[1] == '}' {
			return ""
		}
	case '[':
		if len(trimmed) == 2 && trimmed[1] == ']' {
			return ""
		}
	}
	return indentedWithBuf(trimmed, buf)
}

func indentedWithBuf(raw json.RawMessage, buf *bytes.Buffer) string {
	buf.Reset()
	if need := len(raw) + len(raw)/2; buf.Cap() < need {
		buf.Grow(need)
	}
	if json.Indent(buf, raw, "", "  ") != nil {
		return string(raw)
	}
	return buf.String()
}

// ErrNoBefore says that Cloudflare does not know what the resource was like before an entry.
var ErrNoBefore = errors.New("audit: no earlier entry of the resource")

// maxHistory is how many pages Before looks through.
const maxHistory = 5

// Before returns the last successful change to the resource e is about before e, or ErrNoBefore. Version 2 keeps no old values, so this entry has them.
func (c *Client) Before(ctx context.Context, accountID string, e Entry) (Entry, error) {
	if e.Legacy {
		return Entry{}, ErrNoBefore
	}
	// The bounds have to hold e itself, and times are given in whole seconds.
	q := span(e.Time.Add(-Retention), e.Time.Add(time.Second))
	q.Set("action_time", e.Time.UTC().Format(time.RFC3339Nano))
	q.Set("limit", strconv.Itoa(PageSize))
	path := "accounts/" + url.PathEscape(accountID) + "/logs/audit/" + url.PathEscape(e.ID) + "/history"
	for range maxHistory {
		list, info, err := c.read(ctx, path, q)
		if absent(err) {
			return Entry{}, ErrNoBefore
		} else if err != nil {
			return Entry{}, err
		}
		for _, old := range list {
			// Without the resource's address Cloudflare guesses, and only its ID tells that it is the same one.
			same := info.Status == "exact" || info.Status == "approximate" && e.Resource.ID != "" && old.Resource.ID == e.Resource.ID
			if same && old.ID != e.ID && old.Time.Before(e.Time) && !old.Failed && old.Action != Viewed {
				return old, nil
			}
		}
		if info.Cursor == "" || info.Cursor == q.Get("cursor") || len(list) == 0 {
			break
		}
		q.Set("cursor", info.Cursor)
	}
	return Entry{}, ErrNoBefore
}
