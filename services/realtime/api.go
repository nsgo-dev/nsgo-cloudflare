// Package realtime shows and changes what an account's audio and video calls run on: the applications of Cloudflare's SFU, which passes the media of a call on, and the keys of its TURN service, which relays for those that no other can reach. Client is for a program's own use, View for an app's screen.
package realtime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/calls"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Item is an SFU application or a TURN key. A server uses it by its ID and its secret.
type Item struct {
	ID string
	// Name is for the account's people alone, and may be empty.
	Name              string
	Created, Modified time.Time
}

// Made is a new Item with its secret, which Cloudflare gives this once.
type Made struct {
	Item
	Secret string
}

// Client reads and changes the SFU applications and TURN keys of accounts.
type Client struct {
	apps *calls.SFUService
	keys *calls.TURNService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{apps: calls.NewSFUService(s.Options()...), keys: calls.NewTURNService(s.Options()...)}
}

// byName sorts items, those that have the same name by their age.
func byName(items []Item) {
	slices.SortStableFunc(items, func(a, b Item) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return a.Created.Compare(b.Created)
	})
}

// whole refuses a new item without what nobody can ask for again.
func whole(m Made) (Made, error) {
	if m.ID == "" || m.Secret == "" {
		return Made{}, errors.New("Cloudflare's answer cannot be read: it leaves out the ID or the secret")
	}
	return m, nil
}

// Apps returns the account's SFU applications by name.
func (c *Client) Apps(ctx context.Context, accountID string) ([]Item, error) {
	found, err := session.All(ctx, c.apps.ListAutoPaging(ctx, calls.SFUListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Item, 0, len(found))
	for _, a := range found {
		list = append(list, Item{ID: a.UID, Name: a.Name, Created: a.Created, Modified: a.Modified})
	}
	byName(list)
	return list, nil
}

// CreateApp adds an SFU application.
func (c *Client) CreateApp(ctx context.Context, accountID, name string) (Made, error) {
	a, err := c.apps.New(ctx, calls.SFUNewParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(name)}, session.Once())
	if err != nil {
		return Made{}, err
	}
	return whole(Made{Item{ID: a.UID, Name: a.Name, Created: a.Created, Modified: a.Modified}, a.Secret})
}

// RenameApp gives the SFU application id another name.
func (c *Client) RenameApp(ctx context.Context, accountID, id, name string) error {
	_, err := c.apps.Update(ctx, id, calls.SFUUpdateParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(name)})
	return err
}

// DeleteApp removes the SFU application id. Its secret no longer works.
func (c *Client) DeleteApp(ctx context.Context, accountID, id string) error {
	_, err := c.apps.Delete(ctx, id, calls.SFUDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}

// TURNKeys returns the account's TURN keys by name.
func (c *Client) TURNKeys(ctx context.Context, accountID string) ([]Item, error) {
	found, err := session.All(ctx, c.keys.ListAutoPaging(ctx, calls.TURNListParams{AccountID: cloudflare.F(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Item, 0, len(found))
	for _, k := range found {
		list = append(list, Item{ID: k.UID, Name: k.Name, Created: k.Created, Modified: k.Modified})
	}
	byName(list)
	return list, nil
}

// CreateTURNKey adds a TURN key, with which a server makes the credentials of each caller.
func (c *Client) CreateTURNKey(ctx context.Context, accountID, name string) (Made, error) {
	k, err := c.keys.New(ctx, calls.TURNNewParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(name)}, session.Once())
	if err != nil {
		return Made{}, err
	}
	return whole(Made{Item{ID: k.UID, Name: k.Name, Created: k.Created, Modified: k.Modified}, k.Secret})
}

// RenameTURNKey gives the TURN key id another name.
func (c *Client) RenameTURNKey(ctx context.Context, accountID, id, name string) error {
	_, err := c.keys.Update(ctx, id, calls.TURNUpdateParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(name)})
	return err
}

// DeleteTURNKey removes the TURN key id. The credentials made with it stop working too, though not at once.
func (c *Client) DeleteTURNKey(ctx context.Context, accountID, id string) error {
	_, err := c.keys.Delete(ctx, id, calls.TURNDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}
