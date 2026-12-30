package gateway

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Category is a subject Cloudflare sorts domains into.
type Category struct {
	ID   int64
	Name string
	// Children are the finer ones in it, which have no children themselves.
	Children []Category
}

// securityThreats is the category whose children are matched with SecurityCategory. All others are content.
const securityThreats = 21

// Security reports whether the children of c are matched with SecurityCategory rather than ContentCategory.
func (c Category) Security() bool { return c.ID == securityThreats }

// App is a service Cloudflare knows the domains of, such as one for chat.
type App struct {
	ID   int64
	Name string
	// Type is the AppType it belongs to.
	Type int64
}

// AppType is a kind of App, such as "File Sharing".
type AppType struct {
	ID   int64
	Name string
}

// Apps are the services Cloudflare knows, with their types.
type Apps struct {
	Apps  []App
	Types []AppType
}

// flexInt64 decodes an integer and ignores non-integer values, matching keep.Object.Get semantics.
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	if n, err := strconv.ParseInt(string(bytes.TrimSpace(data)), 10, 64); err == nil {
		*f = flexInt64(n)
	}
	return nil
}

type categoryJSON struct {
	ID            flexInt64      `json:"id"`
	Name          string         `json:"name"`
	Class         string         `json:"class"`
	Subcategories []categoryJSON `json:"subcategories"`
}

func (c *categoryJSON) usable() bool {
	return c.Class != "blocked" && c.Class != "removalPending"
}

func (c *categoryJSON) category() Category {
	out := Category{ID: int64(c.ID), Name: c.Name}
	if len(c.Subcategories) > 0 {
		out.Children = make([]Category, 0, len(c.Subcategories))
		for i := range c.Subcategories {
			if c.Subcategories[i].usable() {
				out.Children = append(out.Children, c.Subcategories[i].category())
			}
		}
		byName(out.Children, func(c Category) string { return c.Name })
	}
	return out
}

// Categories returns the subjects a policy can match, by name.
func (c *Client) Categories(ctx context.Context, accountID string) ([]Category, error) {
	var page struct {
		sdk.Status
		Result []categoryJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.categories.List(ctx, zero_trust.GatewayCategoryListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Category, 0, len(page.Result))
	for i := range page.Result {
		if page.Result[i].usable() {
			list = append(list, page.Result[i].category())
		}
	}
	return byName(list, func(c Category) string { return c.Name }), nil
}

// Apps returns the services a policy can match and their types, both by name.
func (c *Client) Apps(ctx context.Context, accountID string) (Apps, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID                flexInt64 `json:"id"`
			Name              string    `json:"name"`
			ApplicationTypeID flexInt64 `json:"application_type_id"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.apps.List(ctx, zero_trust.GatewayAppTypeListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return Apps{}, err
	}
	if err := session.Read(resp, &page); err != nil {
		return Apps{}, err
	}
	var out Apps
	for i := range page.Result {
		r := &page.Result[i]
		// Both come in one list, whose IDs overlap: only an application says its type.
		if r.ApplicationTypeID != 0 {
			out.Apps = append(out.Apps, App{ID: int64(r.ID), Name: strings.TrimSpace(r.Name), Type: int64(r.ApplicationTypeID)})
			continue
		}
		out.Types = append(out.Types, AppType{ID: int64(r.ID), Name: strings.TrimSpace(r.Name)})
	}
	byName(out.Apps, func(a App) string { return a.Name })
	byName(out.Types, func(t AppType) string { return t.Name })
	return out, nil
}
