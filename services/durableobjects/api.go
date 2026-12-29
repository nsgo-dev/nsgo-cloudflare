// Package durableobjects shows an account's Durable Objects and what they do, and reads and queries their databases: Client for a program's own use, View for an app's screen.
package durableobjects

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	cfdo "github.com/cloudflare/cloudflare-go/v7/durable_objects"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// MaxPage is the most objects Objects returns at once, and MinPage the fewest it can be asked for.
const (
	MinPage = 10
	MaxPage = 10000
)

// Namespace holds the objects of one class of a Worker.
type Namespace struct {
	ID, Name string
	// Script is the Worker that has the class, and Class the class. Both are empty once the Worker is gone.
	Script, Class string
	// SQLite is whether the objects keep their data in SQLite, which Query and Export need, rather than in the older key-value storage.
	SQLite bool
}

// Object is a Durable Object. Its ID does not tell the name it was made from.
type Object struct {
	ID string
	// Stored is whether it has data. One without ceases to exist once it is idle.
	Stored bool
}

// Page is some of a namespace's objects.
type Page struct {
	Objects []Object
	// Cursor asks Objects for those after these, empty when there are none.
	Cursor string
}

// Jurisdictions are where an object's data can be made to stay, "none" for anywhere.
var Jurisdictions = []string{"none", "eu", "us", "fedramp"}

// Target says which object is meant: by its ID, or by the name the ID was made from. Every name makes some ID, so a misspelled one means an object without data rather than none.
type Target struct {
	ID string
	// Name is what idFromName or getByName was given, and Jurisdiction one of Jurisdictions, which an empty one takes as "none". An ID says its own.
	Name, Jurisdiction string
}

// IsID reports whether s is written as an object's ID is, in 64 hexadecimal digits.
func IsID(s string) bool {
	return len(s) == 64 && !strings.ContainsFunc(s, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF", r) })
}

func (t Target) check() error {
	if t.ID == "" && t.Name == "" {
		return fmt.Errorf("durableobjects: a target has an ID or a name")
	}
	return nil
}

// Client reads the Durable Objects of accounts, and runs SQL in them.
type Client struct {
	session    *session.Session
	namespaces *cfdo.NamespaceService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, namespaces: cfdo.NewNamespaceService(s.Options()...)}
}

type namespaceJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Script    string `json:"script"`
	Class     string `json:"class"`
	UseSqlite bool   `json:"use_sqlite"`
}

func (n *namespaceJSON) namespace() Namespace {
	return Namespace{ID: n.ID, Name: n.Name, Script: n.Script, Class: n.Class, SQLite: n.UseSqlite}
}

// Namespaces returns every namespace of the account, by name.
func (c *Client) Namespaces(ctx context.Context, accountID string) ([]Namespace, error) {
	var list []Namespace
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []namespaceJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := cfdo.NamespaceListParams{AccountID: sdk.String(accountID), Page: sdk.Int(int64(pageNum)), PerPage: sdk.Int(int64(1000))}
		var resp *http.Response
		if _, err := c.namespaces.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			list = make([]Namespace, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].namespace()
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				if list[i].ID != "" {
					seen[list[i].ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			ns := page.Result[i].namespace()
			if ns.ID != "" {
				if _, dup := seen[ns.ID]; dup {
					continue
				}
				seen[ns.ID] = struct{}{}
			}
			list = append(list, ns)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Namespace{}
	}
	slices.SortFunc(list, func(a, b Namespace) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// Objects returns the objects of a namespace that follow cursor, a Page's, or the first ones with none: limit of them from MinPage to MaxPage, or Cloudflare's own 1000 with 0.
func (c *Client) Objects(ctx context.Context, accountID, namespaceID, cursor string, limit int) (Page, error) {
	page := Page{Objects: []Object{}, Cursor: cursor}
	for {
		params := cfdo.NamespaceObjectListParams{AccountID: sdk.String(accountID)}
		if limit > 0 {
			params.Limit = sdk.Float(float64(limit))
		}
		if page.Cursor != "" {
			params.Cursor = sdk.String(page.Cursor)
		}
		// Decode directly: the API uses result_info.cursor while the SDK expects result_info.cursors.after.
		var r struct {
			sdk.Status
			Result []struct {
				ID            string `json:"id"`
				HasStoredData bool   `json:"hasStoredData"`
			} `json:"result"`
			Info struct {
				Cursor  string `json:"cursor"`
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.namespaces.Objects.List(ctx, namespaceID, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return Page{}, err
		}
		if err := session.Read(resp, &r); err != nil {
			return Page{}, err
		}
		if len(r.Result) > 0 {
			if len(page.Objects) == 0 {
				page.Objects = make([]Object, len(r.Result))
				for i := range r.Result {
					page.Objects[i] = Object{ID: r.Result[i].ID, Stored: r.Result[i].HasStoredData}
				}
			} else {
				page.Objects = slices.Grow(page.Objects, len(r.Result))
				for i := range r.Result {
					page.Objects = append(page.Objects, Object{ID: r.Result[i].ID, Stored: r.Result[i].HasStoredData})
				}
			}
		}
		last := page.Cursor
		page.Cursor = cmp.Or(r.Info.Cursor, r.Info.Cursors.After)
		if len(page.Objects) > 0 || page.Cursor == "" || page.Cursor == last {
			if len(page.Objects) == 0 {
				page.Cursor = ""
			}
			return page, nil
		}
	}
}

// path is where a namespace's own endpoints are, those the SDK lacks.
func path(accountID, namespaceID, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/workers/durable_objects/namespaces/" + url.PathEscape(namespaceID) + "/" + what
}
