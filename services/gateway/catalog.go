package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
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

func categoryOf(f fields) Category {
	c := Category{Name: f.Text("name")}
	f.Get("id", &c.ID)
	var children []fields
	f.Get("subcategories", &children)
	for _, child := range children {
		if !usable(child) {
			continue
		}
		c.Children = append(c.Children, categoryOf(child))
	}
	byName(c.Children, func(c Category) string { return c.Name })
	return c
}

// usable reports whether a policy of the account can name the category: some are always blocked, and others leave soon.
func usable(f fields) bool {
	return !slices.Contains([]string{"blocked", "removalPending"}, f.Text("class"))
}

// Categories returns the subjects a policy can match, by name.
func (c *Client) Categories(ctx context.Context, accountID string) ([]Category, error) {
	found, err := keep.All(ctx, c.categories.ListAutoPaging(ctx, zero_trust.GatewayCategoryListParams{AccountID: cloudflare.F(accountID)}), "id", func(c zero_trust.Category) string { return c.JSON.RawJSON() })
	if err != nil {
		return nil, err
	}
	var list []Category
	for _, f := range found {
		if usable(f) {
			list = append(list, categoryOf(f))
		}
	}
	return byName(list, func(c Category) string { return c.Name }), nil
}

// Apps returns the services a policy can match and their types, both by name.
func (c *Client) Apps(ctx context.Context, accountID string) (Apps, error) {
	var out Apps
	p := session.Until(ctx, session.Pager[zero_trust.AppType](c.apps.ListAutoPaging(ctx, zero_trust.GatewayAppTypeListParams{AccountID: cloudflare.F(accountID)})))
	for p.Next() {
		var f fields
		if err := json.Unmarshal([]byte(p.Current().JSON.RawJSON()), &f); err != nil {
			return Apps{}, fmt.Errorf("reading Cloudflare's answer: %w", err)
		}
		var id, kind int64
		f.Get("id", &id)
		// Both come in one list, whose IDs overlap: only an application says its type.
		if f.Get("application_type_id", &kind); kind != 0 {
			out.Apps = append(out.Apps, App{ID: id, Name: strings.TrimSpace(f.Text("name")), Type: kind})
			continue
		}
		out.Types = append(out.Types, AppType{ID: id, Name: strings.TrimSpace(f.Text("name"))})
	}
	byName(out.Apps, func(a App) string { return a.Name })
	byName(out.Types, func(t AppType) string { return t.Name })
	return out, p.Err()
}
