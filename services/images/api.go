// Package images shows and changes the pictures an account stores in Cloudflare Images, and the variants they are delivered in: Client for a program's own use, View for an app's screen.
package images

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	cfimages "github.com/cloudflare/cloudflare-go/v7/images"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// MaxFile is the largest file Images takes.
	MaxFile = 10_000_000
	// MaxMetadata is how many bytes an image's metadata may have as JSON.
	MaxMetadata = 1024
	// maxPicture bounds what is read of a picture to show.
	maxPicture = 20 << 20
)

// Image is a stored picture.
type Image struct {
	// ID names the image in its addresses. One chosen at the upload may have slashes in it.
	ID       string
	Filename string
	// Creator is whose the image is in the words of the account's own programs, empty when none was given.
	Creator string
	// Metadata is a JSON object of the account's own, nil when there is none.
	Metadata json.RawMessage
	// Private images are delivered to who has a signed address alone, but for the variants that are Public.
	Private  bool
	Uploaded time.Time
	// Addresses are where the image is delivered, one for each variant, which the last part of the path names.
	Addresses []string
}

// VariantOf is the name of the variant that address, one of Image.Addresses, delivers.
func VariantOf(address string) string { return path.Base(address) }

// Page is a part of the account's images.
type Page struct {
	Images []Image
	// Next asks for the page after this one, empty on the last.
	Next string
}

// Query chooses among the images. Cloudflare knows no search by their names.
type Query struct {
	// Creator keeps those of one creator.
	Creator string
	// Field and Value keep those whose metadata has the text Value under Field.
	Field, Value string
	// Oldest has the oldest come first.
	Oldest bool
}

// Usage is how many images the account stores, of those it may. Allowed is 0 where its plan stores none, and -1 where Cloudflare does not say.
type Usage struct{ Stored, Allowed int }

// Fit is how an image comes into a variant's size.
type Fit string

const (
	// ScaleDown keeps the image whole and never enlarges it, Contain enlarges it too, and Pad fills what is left with a color.
	ScaleDown Fit = "scale-down"
	Contain   Fit = "contain"
	Pad       Fit = "pad"
	// Cover fills the size and cuts off the rest. Crop does so without enlarging the image.
	Cover Fit = "cover"
	Crop  Fit = "crop"
)

// Keep is what of a file's own metadata, such as where a photo was taken, a variant has.
type Keep string

const (
	KeepAll       Keep = "keep"
	KeepCopyright Keep = "copyright"
	KeepNone      Keep = "none"
)

// Variant is a size that images are delivered in.
type Variant struct {
	ID            string
	Fit           Fit
	Width, Height int
	Keep          Keep
	// Public has the variant show private images to everyone.
	Public bool
	// options are all the API holds, for a change to send back those Variant does not have, such as a blur.
	options map[string]any
}

// Client reads and changes the images of accounts.
type Client struct {
	session *session.Session
	images  *cfimages.V1Service
	list    *cfimages.V2Service
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, images: cfimages.NewV1Service(s.Options()...), list: cfimages.NewV2Service(s.Options()...)}
}

func imageOf(i cfimages.Image) Image {
	out := Image{ID: i.ID, Filename: i.Filename, Creator: i.Creator, Private: i.RequireSignedURLs, Uploaded: i.Uploaded, Addresses: i.Variants}
	if raw := i.JSON.Meta.Raw(); raw != "" && raw != "null" && raw != "{}" {
		out.Metadata = json.RawMessage(raw)
	}
	return out
}

// List returns the images that q chooses, the newest first, from where after says on; an empty one begins.
func (c *Client) List(ctx context.Context, accountID string, q Query, after string) (Page, error) {
	params := cfimages.V2ListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(1000.0)}
	params.SortOrder.Value, params.SortOrder.Present = cfimages.V2ListParamsSortOrderDesc, true
	if q.Oldest {
		params.SortOrder.Value, params.SortOrder.Present = cfimages.V2ListParamsSortOrderAsc, true
	}
	if q.Creator != "" {
		params.Creator = sdk.String(q.Creator)
	}
	if after != "" {
		params.ContinuationToken = sdk.String(after)
	}
	var filter []option.RequestOption
	if q.Field != "" {
		// The SDK has one field for all of these, whose name stands in the query as it is.
		filter = append(filter, option.WithQuery("meta."+q.Field+"[eq]", q.Value))
	}
	found, err := c.list.List(ctx, params, filter...)
	if err != nil {
		return Page{}, err
	}
	p := Page{Next: found.ContinuationToken}
	for _, i := range found.Images {
		p.Images = append(p.Images, imageOf(i))
	}
	return p, nil
}

// Usage returns how many images the account stores.
func (c *Client) Usage(ctx context.Context, accountID string) (Usage, error) {
	u, err := c.images.Stats.Get(ctx, cfimages.V1StatGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Usage{}, err
	}
	if u.Count.JSON.Allowed.IsNull() {
		return Usage{Stored: int(u.Count.Current), Allowed: -1}, nil
	}
	return Usage{Stored: int(u.Count.Current), Allowed: int(u.Count.Allowed)}, nil
}

// Get returns an image.
func (c *Client) Get(ctx context.Context, accountID, id string) (Image, error) {
	i, err := c.images.Get(ctx, url.PathEscape(id), cfimages.V1GetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Image{}, err
	}
	return imageOf(*i), nil
}

// Upload is a picture to store: File, or what is at Address, which Cloudflare then fetches.
type Upload struct {
	File io.Reader
	Name string
	// Address is of a picture on the web.
	Address string
	// ID is the image's own, chosen by Cloudflare when empty. A private image cannot have one.
	ID      string
	Private bool
}

// ErrTooLarge is a file larger than MaxFile.
var ErrTooLarge = errors.New("the file is larger than Images takes")

// Upload stores a picture.
func (c *Client) Upload(ctx context.Context, accountID string, u Upload) (Image, error) {
	// The SDK sends the file without its name.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if u.File != nil {
		part, err := form.CreateFormFile("file", u.Name)
		if err != nil {
			return Image{}, err
		}
		switch n, err := io.Copy(part, io.LimitReader(u.File, MaxFile+1)); {
		case err != nil:
			return Image{}, err
		case n > MaxFile:
			return Image{}, ErrTooLarge
		}
	} else if err := form.WriteField("url", u.Address); err != nil {
		return Image{}, err
	}
	fields := [][2]string{{"requireSignedURLs", strconv.FormatBool(u.Private)}}
	if u.ID != "" {
		fields = append(fields, [2]string{"id", u.ID})
	}
	for _, f := range fields {
		if err := form.WriteField(f[0], f[1]); err != nil {
			return Image{}, err
		}
	}
	if err := form.Close(); err != nil {
		return Image{}, err
	}
	resp, err := c.session.Do(ctx, http.MethodPost, "accounts/"+url.PathEscape(accountID)+"/images/v1", nil, form.FormDataContentType(), &body)
	if err != nil {
		return Image{}, err
	}
	var made struct {
		Result cfimages.Image `json:"result"`
	}
	if err := session.Read(resp, &made); err != nil {
		return Image{}, err
	}
	return imageOf(made.Result), nil
}

// Change is what Edit sets; what is nil stays.
type Change struct {
	Creator *string
	// Metadata takes the place of all there was.
	Metadata json.RawMessage
	Private  *bool
}

// Edit changes an image and returns it. One that becomes private, or public again, has another ID from then on, and so other addresses.
func (c *Client) Edit(ctx context.Context, accountID, id string, change Change) (Image, error) {
	body := map[string]any{}
	if change.Creator != nil {
		body["creator"] = *change.Creator
	}
	if change.Metadata != nil {
		body["metadata"] = change.Metadata
	}
	if change.Private != nil {
		body["requireSignedURLs"] = *change.Private
	}
	// The SDK would send it again after a lost answer, and then look for the ID that the first one took away.
	var i cfimages.Image
	if err := c.session.JSON(ctx, http.MethodPatch, "accounts/"+url.PathEscape(accountID)+"/images/v1/"+url.PathEscape(id), nil, body, &i); err != nil {
		return Image{}, err
	}
	return imageOf(i), nil
}

// Delete removes an image, and what Cloudflare's caches have of it.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := c.images.Delete(ctx, url.PathEscape(id), cfimages.V1DeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Original opens the file as it was uploaded, which the caller closes.
func (c *Client) Original(ctx context.Context, accountID, id string) (io.ReadCloser, error) {
	resp, err := c.images.Blobs.Get(ctx, url.PathEscape(id), cfimages.V1BlobGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Picture reads what is delivered at address, one of an image's, as a browser would: the credentials stay out of the request.
func (c *Client) Picture(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.session.HTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the picture's address answers %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxPicture))
}

type variant struct {
	ID      string         `json:"id"`
	Public  bool           `json:"neverRequireSignedURLs"`
	Options map[string]any `json:"options"`
}

func (v variant) variant() Variant {
	number := func(key string) int { n, _ := v.Options[key].(float64); return int(n) }
	text := func(key string) string { s, _ := v.Options[key].(string); return s }
	return Variant{ID: v.ID, Fit: Fit(text("fit")), Keep: Keep(text("metadata")), Width: number("width"), Height: number("height"), Public: v.Public, options: v.Options}
}

// wire is v with the options it came with.
func (v Variant) wire() variant {
	options := maps.Clone(v.options)
	if options == nil {
		options = map[string]any{}
	}
	options["fit"], options["metadata"], options["width"], options["height"] = v.Fit, v.Keep, v.Width, v.Height
	return variant{ID: v.ID, Public: v.Public, Options: options}
}

func variantsPath(accountID string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/images/v1/variants"
	for _, part := range id {
		p += "/" + url.PathEscape(part)
	}
	return p
}

// Variants returns the account's variants by name.
func (c *Client) Variants(ctx context.Context, accountID string) ([]Variant, error) {
	// The SDK knows a single variant by a name of its own.
	var found struct {
		Variants map[string]variant `json:"variants"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, variantsPath(accountID), nil, nil, &found); err != nil {
		return nil, err
	}
	list := make([]Variant, 0, len(found.Variants))
	for name, v := range found.Variants {
		if v.ID == "" {
			v.ID = name
		}
		list = append(list, v.variant())
	}
	slices.SortFunc(list, func(a, b Variant) int { return strings.Compare(a.ID, b.ID) })
	return list, nil
}

// CreateVariant adds v.
func (c *Client) CreateVariant(ctx context.Context, accountID string, v Variant) error {
	return c.session.JSON(ctx, http.MethodPost, variantsPath(accountID), nil, v.wire(), nil)
}

// EditVariant reads the variant again, has change edit all but its ID and saves the result, so what was changed elsewhere in the meantime stays, as do the options Variant does not have. An error of change saves nothing. Cloudflare then makes every image anew.
func (c *Client) EditVariant(ctx context.Context, accountID, id string, change func(*Variant) error) error {
	var now struct {
		Variant variant `json:"variant"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, variantsPath(accountID, id), nil, nil, &now); err != nil {
		return err
	}
	v := now.Variant.variant()
	if err := change(&v); err != nil {
		return err
	}
	w := v.wire()
	return c.session.JSON(ctx, http.MethodPatch, variantsPath(accountID, id), nil, map[string]any{"options": w.Options, "neverRequireSignedURLs": w.Public}, nil)
}

// DeleteVariant removes a variant. Its addresses stop working for every image.
func (c *Client) DeleteVariant(ctx context.Context, accountID, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, variantsPath(accountID, id), nil, nil, nil))
}
