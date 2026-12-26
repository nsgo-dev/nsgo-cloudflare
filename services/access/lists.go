package access

import (
	"context"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
)

// The types of lists rules can be about.
const (
	EmailAddresses = "EMAIL"
	IPAddresses    = "IP"
)

// listType is the type of the lists a kind of rule is about.
var listType = map[string]string{OnEmailList: EmailAddresses, OnIPList: IPAddresses}

// List is one of the account's Zero Trust lists, which are kept in Cloudflare's dashboard.
type List struct {
	ID, Name string
	// Type is EmailAddresses, IPAddresses or another of Cloudflare's names, such as "SERIAL".
	Type string
	// Count is how many things are on it.
	Count int
}

// Lists returns the account's Zero Trust lists by name.
func (c *Client) Lists(ctx context.Context, accountID string) ([]List, error) {
	found, err := all(ctx, c.lists.ListAutoPaging(ctx, zero_trust.GatewayListListParams{AccountID: cloudflare.F(accountID)}), func(l zero_trust.GatewayList) string { return l.JSON.RawJSON() })
	if err != nil {
		return nil, err
	}
	list := make([]List, len(found))
	for i, f := range found {
		f.get("id", &list[i].ID)
		f.get("name", &list[i].Name)
		f.get("type", &list[i].Type)
		f.get("count", &list[i].Count)
	}
	return byName(list, func(l List) string { return l.Name }), nil
}

// Posture is a check of the devices people come with, such as an encrypted disk.
type Posture struct {
	ID, Name string
	// Type is Cloudflare's name of what it looks at, such as "disk_encryption".
	Type string
}

// Postures returns the account's device posture checks by name.
func (c *Client) Postures(ctx context.Context, accountID string) ([]Posture, error) {
	found, err := all(ctx, c.postures.ListAutoPaging(ctx, zero_trust.DevicePostureListParams{AccountID: cloudflare.F(accountID)}), func(o zero_trust.DevicePostureRule) string { return o.JSON.RawJSON() })
	if err != nil {
		return nil, err
	}
	list := make([]Posture, len(found))
	for i, f := range found {
		f.get("id", &list[i].ID)
		f.get("name", &list[i].Name)
		f.get("type", &list[i].Type)
	}
	return byName(list, func(o Posture) string { return o.Name }), nil
}
