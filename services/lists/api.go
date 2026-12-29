// Package lists shows and changes an account's lists of IP addresses, hostnames, autonomous systems and redirects, which the rules of all its domains can use, and the bulk redirect rules that turn lists of redirects on. Client is for a program's own use, View for an app's screen.
package lists

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfrules "github.com/cloudflare/cloudflare-go/v7/rules"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Kind is what a list holds, as Cloudflare names it.
type Kind string

// The kinds. Lists of hostnames and of autonomous systems need an Enterprise plan.
const (
	IPs       Kind = "ip"
	Hostnames Kind = "hostname"
	ASNs      Kind = "asn"
	Redirects Kind = "redirect"
)

// Kinds are all the kinds.
var Kinds = []Kind{IPs, Hostnames, ASNs, Redirects}

// Cloudflare's limits, for checking before a write is refused.
const (
	// MaxName is a list's longest name.
	MaxName = 50
	// MaxText is the longest description of a list, and the longest comment of an item.
	MaxText = 500
	// MaxPage is the most items Items returns at once.
	MaxPage = 500
)

// ValidName reports whether a list can have this name: letters, digits and underscores, as expressions write it after a "$".
func ValidName(name string) bool {
	return name != "" && len(name) <= MaxName && strings.IndexFunc(name, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0
}

// List is a list without its items.
type List struct {
	ID string
	// Name and Kind stay as they were made.
	Name        string
	Kind        Kind
	Description string
	// Items is how many there are.
	Items int
	// Rules is how many rules' expressions name the list.
	Rules             int
	Created, Modified time.Time
}

// Expression matches the requests that are on the list, in Cloudflare's rules language.
func (l List) Expression() string {
	field := "ip.src"
	switch l.Kind {
	case Hostnames:
		field = "http.host"
	case ASNs:
		field = "ip.src.asnum"
	case Redirects:
		field = FullURI
	}
	return field + " in $" + l.Name
}

// Item is one thing on a list.
type Item struct {
	ID string
	// Value is the address or range, the hostname, the number of the autonomous system, or the URL that a redirect starts from. A list has it once.
	Value   string
	Comment string
	// Apex has a hostname that begins with "*." mean the domain itself too, beside its subdomains.
	Apex bool
	// Redirect belongs to the items of Redirects.
	Redirect Redirect
	Modified time.Time
}

// Redirect is where an item of a list of redirects sends a visitor.
type Redirect struct {
	Target string
	// Status is one of Statuses.
	Status int
	// KeepQuery puts the request's query string on Target, in place of its own.
	KeepQuery bool
	// Subdomains has it apply to every subdomain of the source's host too.
	Subdomains bool
	// Subpaths has it apply to every path under the source's too, and KeepPath then puts the rest of that path on Target.
	Subpaths, KeepPath bool
}

// Statuses are the status codes a redirect can have, the default first.
var Statuses = []int{301, 302, 307, 308}

// Query chooses the items that Items returns.
type Query struct {
	// Search is the beginning of an address, a whole number of an autonomous system, or a part of a hostname or of either URL of a redirect.
	Search string
	// Cursor is a Page's, to go on after it with the same Search.
	Cursor string
}

// Page is some of a list's items, in ascending order.
type Page struct {
	Items []Item
	// Cursor asks Items for those after these, empty when there are none.
	Cursor string
}

// OperationError is a change of items that Cloudflare took and then could not carry out.
type OperationError struct {
	Message string
	// Unknown is a change that may have been carried out all the same: asking what became of it failed, for the reason in Message. It wraps no error, as one of that question would read like a refusal of the change.
	Unknown bool
}

func (e *OperationError) Error() string {
	if e.Unknown {
		return "Cloudflare took the change, but what became of it is not known: " + e.Message
	}
	if e.Message == "" {
		return "Cloudflare could not finish the change"
	}
	return e.Message
}

// Client reads and changes the lists of accounts and their bulk redirect rules.
type Client struct {
	session *session.Session
	lists   *cfrules.ListService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, lists: cfrules.NewListService(s.Options()...)}
}

type listJSON struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Kind        Kind      `json:"kind"`
	Description string    `json:"description"`
	Items       int       `json:"num_items"`
	Rules       int       `json:"num_referencing_filters"`
	Created     time.Time `json:"created_on"`
	Modified    time.Time `json:"modified_on"`
}

// listOf reads what Cloudflare sent, for which the SDK has a type for each request.
func listOf(raw string) List {
	var l listJSON
	_ = segjson.Unmarshal([]byte(raw), &l)
	return List(l)
}

type itemJSON struct {
	ID       string    `json:"id"`
	Comment  string    `json:"comment"`
	Modified time.Time `json:"modified_on"`
	IP       string    `json:"ip"`
	ASN      *int64    `json:"asn"`
	Hostname *struct {
		Host    string `json:"url_hostname"`
		SubOnly *bool  `json:"exclude_exact_hostname"`
	} `json:"hostname"`
	Redirect *struct {
		Source     string `json:"source_url"`
		Target     string `json:"target_url"`
		Status     int    `json:"status_code"`
		KeepQuery  bool   `json:"preserve_query_string"`
		Subdomains bool   `json:"include_subdomains"`
		Subpaths   bool   `json:"subpath_matching"`
		KeepPath   *bool  `json:"preserve_path_suffix"`
	} `json:"redirect"`
}

func (i *itemJSON) item() Item {
	item := Item{ID: i.ID, Value: i.IP, Comment: i.Comment, Modified: i.Modified}
	switch h, r := i.Hostname, i.Redirect; {
	case i.ASN != nil:
		item.Value = strconv.FormatInt(*i.ASN, 10)
	case h != nil:
		item.Value, item.Apex = h.Host, h.SubOnly != nil && !*h.SubOnly
	case r != nil:
		item.Value = r.Source
		status := r.Status
		if status == 0 {
			status = Statuses[0]
		}
		item.Redirect = Redirect{Target: r.Target, Status: status, KeepQuery: r.KeepQuery, Subdomains: r.Subdomains, Subpaths: r.Subpaths, KeepPath: r.KeepPath == nil || *r.KeepPath}
	}
	return item
}

// itemOf reads what Cloudflare sent for an item. The two settings that are on by default are not always in it.
func itemOf(raw string) Item {
	var i itemJSON
	_ = segjson.Unmarshal([]byte(raw), &i)
	return i.item()
}

// body is i as Cloudflare takes it into a list of kind.
func (i Item) body(kind Kind) cfrules.ListItemNewParamsBody {
	b := cfrules.ListItemNewParamsBody{Comment: sdk.String(i.Comment)}
	switch kind {
	case IPs:
		b.IP = sdk.String(i.Value)
	case ASNs:
		n, _ := strconv.ParseInt(i.Value, 10, 64)
		b.ASN = sdk.Int(n)
	case Hostnames:
		h := cfrules.HostnameParam{URLHostname: sdk.String(i.Value)}
		if strings.HasPrefix(i.Value, "*.") {
			h.ExcludeExactHostname = sdk.Bool(!i.Apex)
		}
		b.Hostname.Value, b.Hostname.Present = h, true
	case Redirects:
		r := i.Redirect
		param := cfrules.RedirectParam{SourceURL: sdk.String(i.Value), TargetURL: sdk.String(r.Target),
			PreserveQueryString: sdk.Bool(r.KeepQuery), IncludeSubdomains: sdk.Bool(r.Subdomains), SubpathMatching: sdk.Bool(r.Subpaths), PreservePathSuffix: sdk.Bool(r.KeepPath)}
		param.StatusCode.Value, param.StatusCode.Present = cfrules.RedirectStatusCode(r.Status), true
		b.Redirect.Value, b.Redirect.Present = param, true
	}
	return b
}

// Lists returns every list of the account, by name.
func (c *Client) Lists(ctx context.Context, accountID string) ([]List, error) {
	var page struct {
		sdk.Status
		Result []listJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.lists.List(ctx, cfrules.ListListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]List, len(page.Result))
	for i := range page.Result {
		list[i] = List(page.Result[i])
	}
	slices.SortFunc(list, func(a, b List) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Create makes an empty list with l's name, kind and description.
func (c *Client) Create(ctx context.Context, accountID string, l List) (List, error) {
	params := cfrules.ListNewParams{AccountID: sdk.String(accountID), Name: sdk.String(l.Name), Description: sdk.String(l.Description)}
	params.Kind.Value, params.Kind.Present = cfrules.ListNewParamsKind(l.Kind), true
	made, err := c.lists.New(ctx, params, session.Once())
	if err != nil {
		return List{}, err
	}
	return listOf(made.JSON.RawJSON()), nil
}

// Describe changes a list's description, which is all of a list that can be changed beside its items.
func (c *Client) Describe(ctx context.Context, accountID, listID, description string) error {
	_, err := c.lists.Update(ctx, listID, cfrules.ListUpdateParams{AccountID: sdk.String(accountID), Description: sdk.String(description)})
	return err
}

// Delete removes a list with its items. Cloudflare refuses that while a rule names the list, even one that is off.
func (c *Client) Delete(ctx context.Context, accountID, listID string) error {
	_, err := c.lists.Delete(ctx, listID, cfrules.ListDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Items returns a page of a list's items.
func (c *Client) Items(ctx context.Context, accountID, listID string, q Query) (Page, error) {
	page := Page{Items: []Item{}, Cursor: q.Cursor}
	for {
		params := cfrules.ListItemListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(MaxPage)}
		if q.Search != "" {
			params.Search = sdk.String(q.Search)
		}
		if page.Cursor != "" {
			params.Cursor = sdk.String(page.Cursor)
		}
		var r struct {
			sdk.Status
			Result     []itemJSON `json:"result"`
			ResultInfo struct {
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.lists.Items.List(ctx, listID, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return Page{}, err
		}
		if err := session.Read(resp, &r); err != nil {
			return Page{}, err
		}
		if len(r.Result) > 0 {
			page.Items = slices.Grow(page.Items, len(r.Result))
			for i := range r.Result {
				page.Items = append(page.Items, r.Result[i].item())
			}
		}
		last := page.Cursor
		if page.Cursor = r.ResultInfo.Cursors.After; page.Cursor == last {
			// The same place again leads nowhere.
			page.Cursor = ""
		}
		if len(page.Items) > 0 || page.Cursor == "" {
			return page, nil
		}
	}
}

// Add puts items on a list of kind and returns once Cloudflare has done so. One whose Value the list has already takes that one's place. Cloudflare carries out one such change of an account at a time and refuses another meanwhile.
func (c *Client) Add(ctx context.Context, accountID, listID string, kind Kind, items []Item) error {
	body := make([]cfrules.ListItemNewParamsBodyUnion, len(items))
	for i := range items {
		body[i] = items[i].body(kind)
	}
	op, err := c.lists.Items.New(ctx, listID, cfrules.ListItemNewParams{AccountID: sdk.String(accountID), Body: body}, session.Once())
	if err != nil {
		return err
	}
	return c.wait(ctx, accountID, op.OperationID)
}

// errNoItem keeps an answer without the item from being changed and written back as one: a number that is missing would go on the list as 0.
var errNoItem = errors.New("Cloudflare's answer cannot be read: it leaves out the item")

// Update reads the item id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays. Its Value names it to Cloudflare and stays too. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, listID string, kind Kind, id string, change func(*Item) error) error {
	now, err := c.lists.Items.Get(ctx, listID, id, cfrules.ListItemGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return err
	}
	item := itemOf(now.JSON.RawJSON())
	value := item.Value
	if value == "" {
		return errNoItem
	}
	if err := change(&item); err != nil {
		return err
	}
	item.Value = value
	return c.Add(ctx, accountID, listID, kind, []Item{item})
}

// Remove takes the items with these IDs off a list and returns once Cloudflare has done so.
func (c *Client) Remove(ctx context.Context, accountID, listID string, ids []string) error {
	items := make([]cfrules.ListItemDeleteParamsItem, len(ids))
	for i, id := range ids {
		items[i].ID = sdk.String(id)
	}
	params := cfrules.ListItemDeleteParams{AccountID: sdk.String(accountID)}
	params.Items.Value, params.Items.Present = items, true
	op, err := c.lists.Items.Delete(ctx, listID, params, session.Once())
	if err != nil {
		return session.Gone(err)
	}
	return c.wait(ctx, accountID, op.OperationID)
}

// A change of a few items is done almost at once, and one of many thousands takes longer than anyone watches each second of.
const (
	firstPause = 200 * time.Millisecond
	lastPause  = 3 * time.Second
)

// wait returns once the bulk operation id has ended, with an *OperationError when it failed or how it ended cannot be learned.
func (c *Client) wait(ctx context.Context, accountID, id string) error {
	for pause := firstPause; ; pause = min(pause*2, lastPause) {
		op, err := c.lists.BulkOperations.Get(ctx, id, cfrules.ListBulkOperationGetParams{AccountID: sdk.String(accountID)})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return &OperationError{Message: session.Message(err), Unknown: true}
		}
		switch op.Status {
		case cfrules.ListBulkOperationGetResponseStatusCompleted:
			return nil
		case cfrules.ListBulkOperationGetResponseStatusPending, cfrules.ListBulkOperationGetResponseStatusRunning:
		case cfrules.ListBulkOperationGetResponseStatusFailed:
			return &OperationError{Message: op.Error}
		default:
			return &OperationError{Message: "Cloudflare's answer cannot be read: it leaves out the status", Unknown: true}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}
