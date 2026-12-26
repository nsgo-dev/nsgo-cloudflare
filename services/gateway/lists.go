package gateway

import (
	"cmp"
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The types of the lists that hold typed values. Cloudflare has more, such as "CATEGORY".
const (
	Domains = "DOMAIN"
	IPs     = "IP"
	URLs    = "URL"
	Emails  = "EMAIL"
	Serials = "SERIAL"
	Devices = "DEVICE"
	AAGUIDs = "AAGUID"
)

// List is a set of values that policies name together.
type List struct {
	ID, Name, Description string
	// Type is what its values are, such as Domains, and stays as the list was made.
	Type             string
	Count            int
	Created, Updated time.Time
}

// Item is a value of a List.
type Item struct {
	Value, Description string
	Created            time.Time
}

// Taker reports whether AddItems knows the values of a type of list: those of other types are picked in Cloudflare's dashboard.
func Taker(kind string) bool {
	return slices.Contains([]string{Domains, IPs, URLs, Emails, Serials, Devices, AAGUIDs}, kind)
}

func listOf(f fields) List {
	l := List{ID: f.Text("id"), Name: f.Text("name"), Description: f.Text("description"), Type: f.Text("type"), Created: f.Time("created_at"), Updated: f.Time("updated_at")}
	f.Get("count", &l.Count)
	return l
}

// itemBody is an Item as Cloudflare takes it.
type itemBody struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

func bodies(items []Item) []itemBody {
	list := make([]itemBody, len(items))
	for i, item := range items {
		list[i] = itemBody{item.Value, item.Description}
	}
	return list
}

// Lists returns the account's lists by name.
func (c *Client) Lists(ctx context.Context, accountID string) ([]List, error) {
	found, err := keep.All(ctx, c.lists.ListAutoPaging(ctx, zero_trust.GatewayListListParams{AccountID: cloudflare.F(accountID)}), "id", func(l zero_trust.GatewayList) string { return l.JSON.RawJSON() })
	if err != nil {
		return nil, err
	}
	lists := make([]List, len(found))
	for i, f := range found {
		lists[i] = listOf(f)
	}
	return byName(lists, func(l List) string { return cmp.Or(l.Name, l.ID) }), nil
}

// List returns the list id.
func (c *Client) List(ctx context.Context, accountID, id string) (List, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "lists", id), nil, nil, &f); err != nil {
		return List{}, err
	}
	return listOf(f), nil
}

// Items returns every value of the list id by value.
func (c *Client) Items(ctx context.Context, accountID, id string) ([]Item, error) {
	found, err := keep.All(ctx, c.items.ListAutoPaging(ctx, id, zero_trust.GatewayListItemListParams{AccountID: cloudflare.F(accountID), PerPage: cloudflare.F(int64(100))}), "value", func(i zero_trust.GatewayItem) string { return i.JSON.RawJSON() })
	if err != nil {
		return nil, err
	}
	items := make([]Item, len(found))
	for i, f := range found {
		items[i] = Item{Value: f.Text("value"), Description: f.Text("description"), Created: f.Time("created_at")}
	}
	return byName(items, func(i Item) string { return i.Value }), nil
}

// AddList makes a list of l's name, description and type with items in it.
func (c *Client) AddList(ctx context.Context, accountID string, l List, items []Item) (List, error) {
	body := fields{}
	body.Set("name", l.Name)
	body.Set("type", l.Type)
	body.SetOrDrop("description", l.Description)
	if len(items) > 0 {
		body.Set("items", bodies(items))
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "lists"), nil, body, &f); err != nil {
		return List{}, err
	}
	return listOf(f), nil
}

// UpdateList reads the list id again, has change edit its name and description, and saves them. Its values stay. An error of change saves nothing.
func (c *Client) UpdateList(ctx context.Context, accountID, id string, change func(*List) error) (List, error) {
	l, err := c.List(ctx, accountID, id)
	if err != nil {
		return List{}, err
	}
	if err := change(&l); err != nil {
		return List{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "lists", id), nil, map[string]string{"name": l.Name, "description": l.Description}, &f); err != nil {
		return List{}, err
	}
	return listOf(f), nil
}

// AddItems adds values to the list id.
func (c *Client) AddItems(ctx context.Context, accountID, id string, items []Item) error {
	return c.session.JSON(ctx, http.MethodPatch, path(accountID, "lists", id), nil, map[string]any{"append": bodies(items)}, nil)
}

// RemoveItems takes values out of the list id.
func (c *Client) RemoveItems(ctx context.Context, accountID, id string, values ...string) error {
	return c.session.JSON(ctx, http.MethodPatch, path(accountID, "lists", id), nil, map[string]any{"remove": values}, nil)
}

// DeleteList removes the list id with its values.
func (c *Client) DeleteList(ctx context.Context, accountID, id string) error {
	_, err := c.lists.Delete(ctx, id, zero_trust.GatewayListDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}

// ParseItems reads values as people paste them, one on each line, with a description after a comma or a tab where there is one. A comma belongs to a URL's own characters, so there only a tab ends it. Values said twice are in the result once, and one the type does not take is returned as bad.
func ParseItems(kind, text string) (items []Item, bad string) {
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		separators := ",，\t"
		if kind == URLs {
			separators = "\t"
		}
		item := Item{Value: line}
		if i := strings.IndexAny(line, separators); i >= 0 {
			item.Value, item.Description = strings.TrimSpace(line[:i]), strings.TrimSpace(strings.TrimLeft(line[i:], separators))
		}
		value, ok := clean(kind, item.Value)
		if !ok {
			return nil, item.Value
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		item.Value = value
		items = append(items, item)
	}
	return items, ""
}

// clean is a value the way Cloudflare keeps it, and whether a list of the type takes it.
func clean(kind, value string) (string, bool) {
	value = strings.TrimSpace(input.Narrow(value))
	switch kind {
	case Domains:
		value = input.Host(value)
		return value, input.IsDomain(value)
	case IPs:
		if p, err := netip.ParsePrefix(value); err == nil {
			return p.Masked().String(), true
		}
		_, err := netip.ParseAddr(value)
		return value, err == nil
	case URLs:
		u, err := url.Parse(value)
		return value, err == nil && u.Host != "" && !strings.ContainsAny(value, " \t")
	case Emails:
		name, host, ok := strings.Cut(strings.ToLower(value), "@")
		return name + "@" + host, ok && name != "" && input.IsDomain(host) && !strings.ContainsAny(name, " \t")
	}
	return value, value != "" && !strings.ContainsAny(value, " \t")
}
