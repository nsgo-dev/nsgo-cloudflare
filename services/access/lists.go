package access

import (
	"context"
	"net/http"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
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
	var page struct {
		sdk.Status
		Result []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Type  string `json:"type"`
			Count int    `json:"count"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.lists.List(ctx, zero_trust.GatewayListListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]List, len(page.Result))
	for i, r := range page.Result {
		list[i] = List{ID: r.ID, Name: r.Name, Type: r.Type, Count: r.Count}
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
	var page struct {
		sdk.Status
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.postures.List(ctx, zero_trust.DevicePostureListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Posture, len(page.Result))
	for i, r := range page.Result {
		list[i] = Posture{ID: r.ID, Name: r.Name, Type: r.Type}
	}
	return byName(list, func(o Posture) string { return o.Name }), nil
}
