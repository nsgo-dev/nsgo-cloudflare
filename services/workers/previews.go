package workers

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Preview is a copy of a script for a branch, with addresses, variables and secrets of its own, as `wrangler preview` makes it.
type Preview struct {
	ID string
	// Name is mostly the branch's, and Slug what an address has of it.
	Name, Slug string
	Created    time.Time
	// Deployed is when it last was, zero while it never was.
	Deployed time.Time
	// URLs always lead to its newest deployment.
	URLs []string
	Tags []string
}

// PreviewDeployment is an upload to a Preview.
type PreviewDeployment struct {
	ID string
	// Number counts a preview's deployments from 1.
	Number  int
	Created time.Time
	// Author is the email of who made it, empty for some made with a token, and Source what made it, such as "wrangler".
	Author, Source string
	// URLs always lead to this deployment.
	URLs []string
}

// previewsPath is the API's path of a script's previews, and of what rest names under it. The API takes the script's name for the ID of its Worker.
func previewsPath(accountID, script string, rest ...string) string {
	path := "accounts/" + url.PathEscape(accountID) + "/workers/workers/" + url.PathEscape(script) + "/previews"
	for _, r := range rest {
		path += "/" + url.PathEscape(r)
	}
	return path
}

// Previews returns the script's previews, the one deployed last first.
func (c *Client) Previews(ctx context.Context, accountID, script string) ([]Preview, error) {
	type preview struct {
		ID         string     `json:"id"`
		Name       string     `json:"name"`
		Slug       string     `json:"slug"`
		CreatedOn  time.Time  `json:"created_on"`
		DeployedOn *time.Time `json:"deployed_on"`
		URLs       []string   `json:"urls"`
		Tags       []string   `json:"tags"`
	}
	got, err := pagesOf(ctx, c, previewsPath(accountID, script), "per_page", 100, func(p preview) string { return p.ID })
	if err != nil {
		return nil, err
	}
	list := make([]Preview, len(got))
	for i, p := range got {
		list[i] = Preview{ID: p.ID, Name: p.Name, Slug: p.Slug, Created: p.CreatedOn, URLs: p.URLs, Tags: p.Tags}
		if p.DeployedOn != nil {
			list[i].Deployed = *p.DeployedOn
		}
	}
	return list, nil
}

// PreviewDeployments returns the deployments of the preview with that ID, the newest first. Cloudflare keeps the last 100.
func (c *Client) PreviewDeployments(ctx context.Context, accountID, script, id string) ([]PreviewDeployment, error) {
	type deployment struct {
		ID          string    `json:"id"`
		Number      int       `json:"number"`
		CreatedOn   time.Time `json:"created_on"`
		AuthorEmail string    `json:"author_email"`
		Source      string    `json:"source"`
		URLs        []string  `json:"urls"`
	}
	got, err := pagesOf(ctx, c, previewsPath(accountID, script, id, "deployments"), "per_page", 100, func(d deployment) string { return d.ID })
	if err != nil {
		return nil, err
	}
	list := make([]PreviewDeployment, len(got))
	for i, d := range got {
		list[i] = PreviewDeployment{d.ID, d.Number, d.CreatedOn, d.AuthorEmail, d.Source, d.URLs}
	}
	// The reference does not say in which order they come.
	slices.SortStableFunc(list, func(a, b PreviewDeployment) int { return b.Number - a.Number })
	return list, nil
}

// pagesOf reads every page of a list of at most a few hundred, size at a time, which the API calls name.
func pagesOf[T any](ctx context.Context, c *Client, path, name string, size int, id func(T) string) ([]T, error) {
	list := []T{}
	for page := 1; ; page++ {
		var some []T
		if err := c.session.JSON(ctx, http.MethodGet, path, url.Values{"page": {strconv.Itoa(page)}, name: {strconv.Itoa(size)}}, nil, &some); err != nil {
			return nil, err
		}
		fresh := false
		for _, one := range some {
			// One that a new one moved to the next page is there already.
			if !slices.ContainsFunc(list, func(o T) bool { return id(o) == id(one) }) {
				list, fresh = append(list, one), true
			}
		}
		if !fresh || len(some) < size {
			return list, nil
		}
	}
}

// DeletePreview deletes the preview with that ID, with its deployments, secrets and Durable Objects. Its addresses stop answering.
func (c *Client) DeletePreview(ctx context.Context, accountID, script, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, previewsPath(accountID, script, id), nil, nil, nil))
}
