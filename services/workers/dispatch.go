package workers

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// DispatchNamespace holds the scripts of a platform's customers, which a script of the account runs by name: Workers for Platforms.
type DispatchNamespace struct {
	Name string
	// Scripts is how many it holds.
	Scripts int
	// Trusted scripts share the caches of the zone and see the request's cf object.
	Trusted           bool
	Created, Modified time.Time
}

// DispatchScript is a script in a DispatchNamespace.
type DispatchScript struct {
	Name              string
	Created, Modified time.Time
}

func dispatchPath(accountID string, rest ...string) string {
	path := "accounts/" + url.PathEscape(accountID) + "/workers/dispatch/namespaces"
	for _, r := range rest {
		path += "/" + url.PathEscape(r)
	}
	return path
}

type rawNamespace struct {
	Name     string    `json:"namespace_name"`
	Scripts  int       `json:"script_count"`
	Trusted  bool      `json:"trusted_workers"`
	Created  time.Time `json:"created_on"`
	Modified time.Time `json:"modified_on"`
}

// DispatchNamespaces returns the account's dispatch namespaces, by name.
func (c *Client) DispatchNamespaces(ctx context.Context, accountID string) ([]DispatchNamespace, error) {
	var raw []rawNamespace
	if err := c.session.JSON(ctx, http.MethodGet, dispatchPath(accountID), nil, nil, &raw); err != nil {
		return nil, err
	}
	list := make([]DispatchNamespace, len(raw))
	for i, r := range raw {
		list[i] = DispatchNamespace(r)
	}
	slices.SortFunc(list, func(a, b DispatchNamespace) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// CreateDispatchNamespace makes an empty dispatch namespace. trusted is as DispatchNamespace.Trusted.
func (c *Client) CreateDispatchNamespace(ctx context.Context, accountID, name string, trusted bool) (DispatchNamespace, error) {
	var raw rawNamespace
	err := c.session.JSON(ctx, http.MethodPost, dispatchPath(accountID), nil, map[string]any{"name": name, "trusted_workers": trusted}, &raw)
	return DispatchNamespace(raw), err
}

// DeleteDispatchNamespace deletes a dispatch namespace, which Cloudflare refuses while it has scripts.
func (c *Client) DeleteDispatchNamespace(ctx context.Context, accountID, name string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, dispatchPath(accountID, name), nil, nil, nil))
}

// DispatchScripts returns the scripts of a dispatch namespace, by name. The SDK has no such list, and the API gives all of them at once.
func (c *Client) DispatchScripts(ctx context.Context, accountID, namespace string) ([]DispatchScript, error) {
	var raw []struct {
		Created  time.Time `json:"created_on"`
		Modified time.Time `json:"modified_on"`
		Script   struct {
			ID string `json:"id"`
		} `json:"script"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, dispatchPath(accountID, namespace, "scripts"), nil, nil, &raw); err != nil {
		return nil, err
	}
	list := make([]DispatchScript, len(raw))
	for i, r := range raw {
		list[i] = DispatchScript{r.Script.ID, r.Created, r.Modified}
	}
	slices.SortFunc(list, func(a, b DispatchScript) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// DeleteDispatchScript deletes a script of a dispatch namespace. Requests dispatched to it fail from then on.
func (c *Client) DeleteDispatchScript(ctx context.Context, accountID, namespace, script string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, dispatchPath(accountID, namespace, "scripts", script), nil, nil, nil))
}
