package aigateway

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// CustomProvider is a provider the account made itself, for an AI with an HTTPS API that Cloudflare does not know.
type CustomProvider struct {
	ID, Name string
	// Slug is what the account called it. Requests, logs and routes name it as Provider does.
	Slug string
	// BaseURL is where its API is: what follows the provider in a gateway's URL is put after it.
	BaseURL string
	Enabled bool
}

// Provider is p as requests and logs name it.
func (p CustomProvider) Provider() Provider { return Provider{Slug: "custom-" + p.Slug, Name: p.Name} }

// rawCustom leaves out the headers a custom provider can have, which may hold credentials.
type rawCustom struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Slug    string `json:"slug"`
	BaseURL string `json:"base_url"`
	Enabled bool   `json:"enable"`
}

func (c *Client) customPath() string {
	return "accounts/" + url.PathEscape(c.accountID) + "/ai-gateway/custom-providers"
}

// customPage is how many custom providers CustomProviders asks for at once.
const customPage = 100

// CustomProviders returns the account's own providers, by name.
func (c *Client) CustomProviders(ctx context.Context) ([]CustomProvider, error) {
	list := []CustomProvider{}
	for page := 1; ; page++ {
		var raw []rawCustom
		if err := c.session.JSON(ctx, http.MethodGet, c.customPath(), url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(customPage)}}, nil, &raw); err != nil {
			return nil, err
		}
		fresh := false
		for _, r := range raw {
			if !slices.ContainsFunc(list, func(p CustomProvider) bool { return p.ID == r.ID }) {
				fresh = true
				list = append(list, CustomProvider(r))
			}
		}
		if !fresh || len(raw) < customPage {
			break
		}
	}
	slices.SortFunc(list, func(a, b CustomProvider) int {
		return input.CompareFold(a.Name, b.Name)
	})
	return list, nil
}

// AddCustomProvider makes a provider for every gateway of the account, turned on. Its slug is the account's alone.
func (c *Client) AddCustomProvider(ctx context.Context, name, slug, baseURL string) (CustomProvider, error) {
	var raw rawCustom
	err := c.session.JSON(ctx, http.MethodPost, c.customPath(), nil, map[string]any{"name": name, "slug": slug, "base_url": baseURL, "enable": true}, &raw)
	return CustomProvider(raw), err
}

// DeleteCustomProvider deletes a provider of the account, with the prices set for it. Requests to it fail from then on.
func (c *Client) DeleteCustomProvider(ctx context.Context, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, c.customPath()+"/"+url.PathEscape(id), nil, nil, nil))
}

var validSlug = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ValidSlug reports whether Cloudflare takes slug for a custom provider: letters, digits, _ and hyphens.
func ValidSlug(slug string) bool { return validSlug.MatchString(slug) }

// ValidBaseURL reports whether Cloudflare takes address for a custom provider: a URL that starts with https://.
func ValidBaseURL(address string) bool {
	u, err := url.Parse(address)
	return err == nil && strings.HasPrefix(address, "https://") && u.Hostname() != ""
}
