// Package durableobjects shows an account's Durable Objects and what they do, and reads and queries their databases: Client for a program's own use, View for an app's screen.
package durableobjects

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfdo "github.com/cloudflare/cloudflare-go/v7/durable_objects"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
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

// Namespaces returns every namespace of the account, by name.
func (c *Client) Namespaces(ctx context.Context, accountID string) ([]Namespace, error) {
	found, err := session.All(ctx, c.namespaces.ListAutoPaging(ctx, cfdo.NamespaceListParams{AccountID: cloudflare.F(accountID), PerPage: cloudflare.F(int64(1000))}))
	if err != nil {
		return nil, err
	}
	list := make([]Namespace, len(found))
	for i, n := range found {
		list[i] = Namespace{ID: n.ID, Name: n.Name, Script: n.Script, Class: n.Class, SQLite: n.UseSqlite}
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
		params := cfdo.NamespaceObjectListParams{AccountID: cloudflare.F(accountID)}
		if limit > 0 {
			params.Limit = cloudflare.F(float64(limit))
		}
		if page.Cursor != "" {
			params.Cursor = cloudflare.F(page.Cursor)
		}
		r, err := c.namespaces.Objects.List(ctx, namespaceID, params)
		if err != nil {
			return Page{}, err
		}
		for _, o := range r.Result {
			page.Objects = append(page.Objects, Object{ID: o.ID, Stored: o.HasStoredData})
		}
		last := page.Cursor
		if page.Cursor, err = cursorOf(r.JSON.RawJSON()); err != nil {
			return Page{}, err
		}
		if len(page.Objects) > 0 || page.Cursor == "" || page.Cursor == last {
			if len(page.Objects) == 0 {
				page.Cursor = ""
			}
			return page, nil
		}
	}
}

// cursorOf reads where a list goes on. The API's reference has it as result_info.cursor, where the SDK looks for result_info.cursors.after and would take the first page for all.
func cursorOf(answer string) (string, error) {
	var a struct {
		Info struct {
			Cursor  string `json:"cursor"`
			Cursors struct {
				After string `json:"after"`
			} `json:"cursors"`
		} `json:"result_info"`
	}
	if err := json.Unmarshal([]byte(answer), &a); err != nil {
		return "", fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return cmp.Or(a.Info.Cursor, a.Info.Cursors.After), nil
}

// path is where a namespace's own endpoints are, those the SDK lacks.
func path(accountID, namespaceID, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/workers/durable_objects/namespaces/" + url.PathEscape(namespaceID) + "/" + what
}
