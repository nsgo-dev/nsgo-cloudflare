// Package kv shows and changes Workers KV: Client for a program's own use, View for an app's screen.
package kv

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cfkv "github.com/cloudflare/cloudflare-go/v7/kv"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Cloudflare's limits, for checking before a write is refused.
const (
	// MaxKey is a key's longest name in bytes.
	MaxKey = 512
	// MaxValue is the largest value in bytes.
	MaxValue = 25 << 20
	// MaxMetadata is a key's longest metadata in bytes, as JSON.
	MaxMetadata = 1024
	// MinTTL is the soonest a key can be made to expire.
	MinTTL = time.Minute
	// MaxPage is the most keys List returns at once.
	MaxPage = 1000
)

// ErrKeyName is a key KV cannot hold: an empty one, "." or "..", or one longer than MaxKey.
var ErrKeyName = errors.New("kv: a key has 1 to 512 bytes and is not . or ..")

// CheckKey returns ErrKeyName when KV cannot hold a key of this name. Every other name is fine, whatever its characters.
func CheckKey(name string) error {
	if name == "" || name == "." || name == ".." || len(name) > MaxKey {
		return ErrKeyName
	}
	return nil
}

// Namespace holds keys and their values.
type Namespace struct {
	ID    string
	Title string
	// Jurisdiction is where its data must stay, such as "eu"; empty for anywhere.
	Jurisdiction string
}

// Key is a key without its value.
type Key struct {
	Name string
	// Expires is when Cloudflare deletes the key, zero for never.
	Expires time.Time
	// Metadata is the JSON kept beside the value, nil for none.
	Metadata json.RawMessage
}

// Entry is a key with its value.
type Entry struct {
	Key
	Value []byte
	// TTL, when set, has Put delete the key that long after the write, in place of Expires. Get leaves it 0.
	TTL time.Duration
}

// Query chooses the keys List returns.
type Query struct {
	// Prefix is what their names start with.
	Prefix string
	// Cursor is a Page's, to go on after it with the same Prefix.
	Cursor string
	// Limit is the most keys in the page, from 10 to MaxPage, which 0 means too.
	Limit int
}

// Page is some of a namespace's keys, in the order of their names' bytes.
type Page struct {
	Keys []Key
	// Cursor asks List for the keys after these, empty when there are none.
	Cursor string
}

// Client reads and changes the KV namespaces of accounts.
type Client struct {
	session    *session.Session
	namespaces *cfkv.NamespaceService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, namespaces: cfkv.NewNamespaceService(s.Options()...)}
}

func namespaceOf(n *cfkv.Namespace) Namespace {
	return Namespace{ID: n.ID, Title: n.Title, Jurisdiction: string(n.Jurisdiction)}
}

type namespaceJSON struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Jurisdiction string `json:"jurisdiction"`
}

// Namespaces returns every namespace of the account, by title.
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
		params := cfkv.NamespaceListParams{AccountID: sdk.String(accountID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(100.0)}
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
				n := &page.Result[i]
				list[i] = Namespace{ID: n.ID, Title: n.Title, Jurisdiction: n.Jurisdiction}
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
			n := &page.Result[i]
			if n.ID != "" {
				if _, dup := seen[n.ID]; dup {
					continue
				}
				seen[n.ID] = struct{}{}
			}
			list = append(list, Namespace{ID: n.ID, Title: n.Title, Jurisdiction: n.Jurisdiction})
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
		return cmp.Or(input.CompareFold(a.Title, b.Title), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// CreateNamespace adds an empty namespace. It is not tried again by itself: when only the answer is lost, the namespace is there, and a second try would be refused for having its title.
func (c *Client) CreateNamespace(ctx context.Context, accountID, title string) (Namespace, error) {
	n, err := c.namespaces.New(ctx, cfkv.NamespaceNewParams{AccountID: sdk.String(accountID), Title: sdk.String(title)}, session.Once())
	if err != nil {
		return Namespace{}, err
	}
	return namespaceOf(n), nil
}

// RenameNamespace changes a namespace's title. Workers bind it by ID, so they go on working.
func (c *Client) RenameNamespace(ctx context.Context, accountID, namespaceID, title string) error {
	_, err := c.namespaces.Update(ctx, namespaceID, cfkv.NamespaceUpdateParams{AccountID: sdk.String(accountID), Title: sdk.String(title)})
	return err
}

// DeleteNamespace removes a namespace with all its keys.
func (c *Client) DeleteNamespace(ctx context.Context, accountID, namespaceID string) error {
	_, err := c.namespaces.Delete(ctx, namespaceID, cfkv.NamespaceDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// List returns a page of the namespace's keys. KV is eventually consistent: a key written or deleted elsewhere within about a minute may be missing or still there.
func (c *Client) List(ctx context.Context, accountID, namespaceID string, q Query) (Page, error) {
	page := Page{Keys: []Key{}, Cursor: q.Cursor}
	for {
		params := cfkv.NamespaceKeyListParams{AccountID: sdk.String(accountID), Limit: sdk.Float(float64(cmp.Or(q.Limit, MaxPage)))}
		if q.Prefix != "" {
			params.Prefix = sdk.String(q.Prefix)
		}
		if page.Cursor != "" {
			params.Cursor = sdk.String(page.Cursor)
		}
		var r struct {
			sdk.Status
			Result []struct {
				Name       string          `json:"name"`
				Expiration float64         `json:"expiration"`
				Metadata   json.RawMessage `json:"metadata"`
			} `json:"result"`
			ResultInfo struct {
				Cursor string `json:"cursor"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.namespaces.Keys.List(ctx, namespaceID, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return Page{}, err
		}
		if err := session.Read(resp, &r); err != nil {
			return Page{}, err
		}
		if len(r.Result) > 0 && cap(page.Keys) < len(page.Keys)+len(r.Result) {
			page.Keys = slices.Grow(page.Keys, len(r.Result))
		}
		for i := range r.Result {
			k := &r.Result[i]
			key := Key{Name: k.Name, Metadata: metadataOf(k.Metadata)}
			if k.Expiration > 0 {
				key.Expires = time.Unix(int64(k.Expiration), 0)
			}
			page.Keys = append(page.Keys, key)
		}
		last := page.Cursor
		if page.Cursor = r.ResultInfo.Cursor; page.Cursor == last {
			// The same place again leads nowhere.
			page.Cursor = ""
		}
		// Keys that were deleted or expired leave pages with none in them before the last one.
		if len(page.Keys) > 0 || page.Cursor == "" {
			return page, nil
		}
	}
}

// metadataOf is raw, or nil for JSON's null, which KV means none by.
func metadataOf(raw json.RawMessage) json.RawMessage {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// escape writes a key as one segment of a URL's path. Everything but letters, digits, "-", "_", "." and "~" is escaped, the slash too.
func escape(name string) string { return strings.ReplaceAll(url.QueryEscape(name), "+", "%20") }

// path is where a key's value or metadata is. It refuses "." and "..", which would name something else: "values/.." is the namespace, and a DELETE there would take all of it.
func path(accountID, namespaceID, what, name string) (string, error) {
	if err := CheckKey(name); err != nil {
		return "", err
	}
	return "accounts/" + url.PathEscape(accountID) + "/storage/kv/namespaces/" + url.PathEscape(namespaceID) + "/" + what + "/" + escape(name), nil
}

// Stat returns a key's expiry and metadata without its value. A key that is not there is an error of session.KindNotFound.
func (c *Client) Stat(ctx context.Context, accountID, namespaceID, name string) (Key, error) {
	e, err := c.read(ctx, accountID, namespaceID, name, false)
	return e.Key, err
}

// Get returns a key with its value, expiry and metadata. A key that is not there is an error of session.KindNotFound.
func (c *Client) Get(ctx context.Context, accountID, namespaceID, name string) (Entry, error) {
	return c.read(ctx, accountID, namespaceID, name, true)
}

func (c *Client) read(ctx context.Context, accountID, namespaceID, name string, value bool) (Entry, error) {
	e, err := c.value(ctx, accountID, namespaceID, name, value)
	if err != nil {
		return Entry{}, err
	}
	// value took this name just now.
	at, _ := path(accountID, namespaceID, "metadata", name)
	if err := c.session.JSON(ctx, http.MethodGet, at, nil, nil, &e.Metadata); err != nil {
		return Entry{}, err
	}
	e.Metadata = metadataOf(e.Metadata)
	return e, nil
}

// value reads a key's expiry, and its value when asked to.
func (c *Client) value(ctx context.Context, accountID, namespaceID, name string, value bool) (Entry, error) {
	at, err := path(accountID, namespaceID, "values", name)
	if err != nil {
		return Entry{}, err
	}
	resp, err := c.session.Do(ctx, http.MethodGet, at, nil, "", nil)
	if err != nil {
		return Entry{}, err
	}
	defer resp.Body.Close()
	e := Entry{Key: Key{Name: name}}
	if at, err := strconv.ParseInt(resp.Header.Get("Expiration"), 10, 64); err == nil && at > 0 {
		e.Expires = time.Unix(at, 0)
	}
	if value {
		if e.Value, err = io.ReadAll(resp.Body); err != nil {
			return Entry{}, err
		}
	}
	return e, nil
}

// Put writes e whole, replacing the key if there is one: with neither Expires nor TTL it never expires, and without Metadata it has none. SetValue changes only the value.
func (c *Client) Put(ctx context.Context, accountID, namespaceID string, e Entry) error {
	at, err := path(accountID, namespaceID, "values", e.Name)
	if err != nil {
		return err
	}
	query := url.Values{}
	switch {
	case e.TTL > 0:
		query.Set("expiration_ttl", strconv.FormatInt(int64(e.TTL/time.Second), 10))
	case !e.Expires.IsZero():
		query.Set("expiration", strconv.FormatInt(e.Expires.Unix(), 10))
	}
	body, contentType := bytes.NewBuffer(e.Value), "application/octet-stream"
	if metadata := metadataOf(e.Metadata); metadata != nil {
		body = &bytes.Buffer{}
		form := multipart.NewWriter(body)
		// A part with a file name is bytes; one without is text, which a parser may decode.
		part, err := form.CreateFormFile("value", "value")
		if err == nil {
			_, err = part.Write(e.Value)
		}
		if err == nil {
			err = form.WriteField("metadata", string(metadata))
		}
		if err := errors.Join(err, form.Close()); err != nil {
			return err
		}
		contentType = form.FormDataContentType()
	}
	resp, err := c.session.Do(ctx, http.MethodPut, at, query, contentType, body)
	if err != nil {
		return err
	}
	return session.Read(resp, nil)
}

// SetValue changes a key's value and leaves its expiry and metadata as they are, which a write to KV drops otherwise. A key that is not there is an error of session.KindNotFound.
func (c *Client) SetValue(ctx context.Context, accountID, namespaceID, name string, value []byte) error {
	k, err := c.Stat(ctx, accountID, namespaceID, name)
	if err != nil {
		return err
	}
	return c.Put(ctx, accountID, namespaceID, Entry{Key: k, Value: value})
}

// Delete removes a key.
func (c *Client) Delete(ctx context.Context, accountID, namespaceID, name string) error {
	if err := CheckKey(name); err != nil {
		return err
	}
	_, err := c.namespaces.Values.Delete(ctx, namespaceID, escape(name), cfkv.NamespaceValueDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// maxBulk is the most keys one bulk request takes.
const maxBulk = 10000

// DeleteAll removes the named keys, however many, and returns those Cloudflare could not delete, to try again. After an error some may be gone.
func (c *Client) DeleteAll(ctx context.Context, accountID, namespaceID string, names []string) (failed []string, err error) {
	for some := range slices.Chunk(names, maxBulk) {
		r, err := c.namespaces.BulkDelete(ctx, namespaceID, cfkv.NamespaceBulkDeleteParams{AccountID: sdk.String(accountID), Body: some})
		if err != nil {
			return failed, err
		}
		failed = append(failed, r.UnsuccessfulKeys...)
	}
	return failed, nil
}
