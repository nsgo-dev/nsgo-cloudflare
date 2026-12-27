package containers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/containers"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// registry is where Cloudflare keeps the images that Wrangler pushes.
const registry = "registry.cloudflare.com"

// Image is a tag of an image in Cloudflare's registry.
type Image struct{ Name, Tag string }

// Ref is the image as Wrangler and Docker write it.
func (i Image) Ref() string { return i.Name + ":" + i.Tag }

// Address is what an application's Image has when it runs this one.
func (i Image) Address(accountID string) string { return registry + "/" + accountID + "/" + i.Ref() }

// tag is what a tag can be. The registry also lists digests, whose colon is not in it.
var tag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)

// A request to the registry needs a name and password of its own, which Cloudflare makes for a few minutes. Its API reference says no more: the requests below are the ones Wrangler sends.

type permission = containers.RegistryCredentialGenerateParamsPermission

const (
	pull = containers.RegistryCredentialGenerateParamsPermissionPull
	push = containers.RegistryCredentialGenerateParamsPermissionPush
	// loginMinutes is how long a password lasts.
	loginMinutes = 5
)

// signIn makes a password that may do what can says, and returns what asks the registry with it.
func (c *Client) signIn(ctx context.Context, accountID string, can ...permission) (func(method, address string) (*http.Response, []byte, error), error) {
	params := containers.RegistryCredentialGenerateParams{AccountID: sdk.String(accountID), ExpirationMinutes: sdk.Int(int64(loginMinutes))}
	params.Permissions.Value, params.Permissions.Present = can, true
	made, err := c.login.Generate(ctx, registry, params)
	if err != nil {
		return nil, err
	}
	return func(method, address string) (*http.Response, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, address, nil)
		if err != nil {
			return nil, nil, err
		}
		req.SetBasicAuth(cmp.Or(made.Username, "v1"), made.Password)
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/json")
		resp, err := c.session.HTTPClient().Do(req)
		if err != nil {
			return nil, nil, cmp.Or(ctx.Err(), err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, nil, cmp.Or(ctx.Err(), err)
		}
		if resp.StatusCode >= http.StatusBadRequest {
			refused := &session.APIError{Status: resp.StatusCode}
			if resp.StatusCode == http.StatusUnauthorized {
				// This password may not do it, which says nothing of the session's own credentials.
				refused.Status = http.StatusForbidden
			}
			var said struct {
				Errors []struct {
					Message string `json:"message"`
				} `json:"errors"`
			}
			_ = json.Unmarshal(data, &said)
			for _, e := range said.Errors {
				refused.Problems = append(refused.Problems, session.Problem{Message: e.Message})
			}
			return nil, nil, refused
		}
		return resp, data, nil
	}, nil
}

// Images returns the tags of the account's images in Cloudflare's registry, by name.
func (c *Client) Images(ctx context.Context, accountID string) ([]Image, error) {
	ask, err := c.signIn(ctx, accountID, pull)
	if err != nil {
		return nil, err
	}
	list, seen := []Image{}, map[string]bool{}
	for next := catalog + "?tags=true"; next != ""; {
		if seen[next] {
			return nil, errPages
		}
		seen[next] = true
		resp, data, err := ask(http.MethodGet, next)
		if err != nil {
			return nil, err
		}
		var page struct {
			Repositories map[string][]string `json:"repositories"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		for name, tags := range page.Repositories {
			name = strings.TrimPrefix(strings.TrimLeft(name, "/"), accountID+"/")
			for _, t := range tags {
				if tag.MatchString(t) {
					list = append(list, Image{Name: name, Tag: t})
				}
			}
		}
		if next, err = after(resp); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(list, func(a, b Image) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Tag, b.Tag)) })
	return slices.Compact(list), nil
}

const catalog = "https://" + registry + "/v2/_catalog"

// errPages keeps the images up to there from passing for all of them.
var errPages = errors.New("the registry's answer cannot be read: it does not say where the list of images goes on")

var (
	// links are those of a Link header with what is said of each. The registry also sends one without the brackets around its address.
	links = regexp.MustCompile(`(?:^|,)\s*(?:<([^>]*)>|([^;,\s]+))((?:;[^,]*)?)`)
	// isNext is what is said of the one to the page that follows.
	isNext = regexp.MustCompile(`(?i);\s*rel\s*=\s*"?next\b`)
)

// after is the address of the page that follows resp, which the registry gives in a header, or "" at the end. Only its query is taken, as Wrangler does, so that the password goes to no other host.
func after(resp *http.Response) (string, error) {
	for _, link := range links.FindAllStringSubmatch(strings.Join(resp.Header.Values("Link"), ", "), -1) {
		if !isNext.MatchString(link[3]) {
			continue
		}
		u, err := url.Parse(link[1] + link[2])
		if err != nil {
			return "", errPages
		}
		q := u.Query()
		if q.Get("last") == "" && q.Get("page_token") == "" {
			return "", errPages
		}
		q.Set("tags", "true")
		return catalog + "?" + q.Encode(), nil
	}
	return "", nil
}

// DeleteImage takes the tag off its image and has the registry free what no other tag uses. A Worker can then start no instance of it, nor go back to a version that runs it. The tag is gone once err is nil, and freed says whether its room is too.
func (c *Client) DeleteImage(ctx context.Context, accountID string, i Image) (freed bool, err error) {
	ask, err := c.signIn(ctx, accountID, pull, push)
	if err != nil {
		return false, err
	}
	// The name may have slashes, which stand as they are.
	at := url.URL{Scheme: "https", Host: registry, Path: "/v2/" + accountID + "/" + i.Name + "/manifests/" + i.Tag}
	if _, _, err = ask(http.MethodDelete, at.String()); session.Gone(err) != nil {
		return false, err
	}
	_, _, err = ask(http.MethodPut, "https://"+registry+"/v2/gc/layers")
	return err == nil, nil
}
