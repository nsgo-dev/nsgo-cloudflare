// Package r2 stores objects in Cloudflare R2: Client for a program's own use, View for an app's screen with buckets, their files and their settings.
package r2

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/basin_catalog"
	"github.com/cloudflare/cloudflare-go/v7/option"
	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"
	"github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Storage classes a bucket gives new objects.
const (
	Standard         = "Standard"
	InfrequentAccess = "InfrequentAccess"
)

// Locations are the hints a new bucket takes for where its objects are kept.
var Locations = []string{"wnam", "enam", "weur", "eeur", "apac", "oc"}

// Jurisdictions are the regions whose borders a bucket's objects can be held to. A bucket without one has none of these.
var Jurisdictions = []string{"eu", "us", "fedramp", "fedramp-high"}

// Ref names a bucket of an account. The same name can be used once in each jurisdiction.
type Ref struct {
	Name string
	// Jurisdiction is one of Jurisdictions, empty for a bucket without one.
	Jurisdiction string
}

// Bucket is a bucket and how it was made.
type Bucket struct {
	Ref
	// Location is one of Locations. Cloudflare leaves it out of a list, so it is empty in what Buckets returns.
	Location string
	// StorageClass is what new objects get unless their upload says otherwise. It is empty in what Buckets returns, as Location is.
	StorageClass string
	Created      time.Time
}

// NewBucket is what CreateBucket makes.
type NewBucket struct {
	Ref
	// Location is a hint of Locations, or empty to keep the bucket near whoever makes it. Cloudflare may place the bucket elsewhere.
	Location string
	// StorageClass is Standard when empty.
	StorageClass string
}

// Usage is what a bucket held when Cloudflare last measured it, which it does a few times an hour.
type Usage struct {
	Objects int64
	// Size is the objects' bytes with their metadata.
	Size int64
	// Measured is zero when there is no measure of the last day, as for a new bucket.
	Measured time.Time
}

// ErrBucketName is a name CreateBucket refuses: a bucket's has 3 to 63 lowercase letters, digits and hyphens, and starts and ends with a letter or a digit.
var ErrBucketName = errors.New("a bucket's name has 3 to 63 lowercase letters, digits and hyphens, and starts and ends with a letter or a digit")

// ValidBucketName reports whether a bucket can be called name.
func ValidBucketName(name string) bool {
	if len(name) < 3 || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool { return r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') }) < 0
}

// Client works with the buckets of accounts and what is in them.
type Client struct {
	session  *session.Session
	buckets  *cfr2.BucketService
	catalogs *basin_catalog.BasinCatalogService
	slurper  *cfr2.SuperSlurperService
	zones    *zones.ZoneService
	tokens   *tokens.Client
	// pastCatalog leaves out the question of checked.
	pastCatalog bool
	// changing holds a value while lock rules are read and written back, so that of two changes through this client neither undoes the other.
	changing chan struct{}
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, buckets: cfr2.NewBucketService(s.Options()...), catalogs: basin_catalog.NewBasinCatalogService(s.Options()...), slurper: cfr2.NewSuperSlurperService(s.Options()...), zones: zones.NewZoneService(s.Options()...), tokens: tokens.NewClient(s), changing: make(chan struct{}, 1)}
}

// in adds to opts what every request about a bucket of a jurisdiction needs, without which Cloudflare answers that there is no such bucket.
func in(jurisdiction string, opts ...option.RequestOption) []option.RequestOption {
	if jurisdiction == "" {
		return opts
	}
	return append(opts, option.WithHeader("cf-r2-jurisdiction", jurisdiction))
}

// ErrCatalog is a change to a bucket whose objects Basin Catalog, once R2 Data Catalog, keeps tables in. Nothing was changed; WithoutCatalogCheck makes the change all the same.
var ErrCatalog = errors.New("Basin Catalog is on for this bucket, and changing it from outside can leave its tables in an invalid state")

// catalogConflict is Cloudflare's code for it.
const catalogConflict = 10081

// WithoutCatalogCheck returns a client that changes a bucket even where Basin Catalog has tables in it, which c refuses with ErrCatalog.
func (c *Client) WithoutCatalogCheck() *Client {
	past := *c
	past.pastCatalog = true
	return &past
}

// checked is in for a request that changes objects, which Cloudflare holds against Basin Catalog only when asked to.
func (c *Client) checked(jurisdiction string, opts ...option.RequestOption) []option.RequestOption {
	if c.pastCatalog {
		return in(jurisdiction, opts...)
	}
	return in(jurisdiction, append(opts, option.WithHeader("cf-r2-data-catalog-check", "true"), option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		res, err := next(req)
		if err == nil && res.StatusCode == http.StatusConflict {
			// The SDK would ask twice more for the same answer.
			res.Header.Set("x-should-retry", "false")
		}
		return res, err
	}))...)
}

// catalogError is err, or ErrCatalog for the refusal checked asks for.
func catalogError(err error) error {
	if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == catalogConflict }) {
		return ErrCatalog
	}
	return err
}

// path is the bucket's name as a segment of a URL, which the SDK does not escape.
func (r Ref) path() string { return url.PathEscape(r.Name) }

// bucketJSON is a bucket as the API writes it.
type bucketJSON struct {
	Name         string    `json:"name"`
	Created      time.Time `json:"creation_date"`
	Location     string    `json:"location"`
	Jurisdiction string    `json:"jurisdiction"`
	StorageClass string    `json:"storage_class"`
}

func (b bucketJSON) bucket(jurisdiction string) Bucket {
	if b.Jurisdiction != "" && b.Jurisdiction != "default" {
		jurisdiction = b.Jurisdiction
	}
	return Bucket{Ref: Ref{Name: b.Name, Jurisdiction: jurisdiction}, Location: strings.ToLower(b.Location), StorageClass: b.StorageClass, Created: b.Created}
}

// Buckets returns the account's buckets of every jurisdiction, by name, without their location and storage class, which Bucket has. A jurisdiction Cloudflare refuses the account, as FedRAMP's for most, counts as having none.
func (c *Client) Buckets(ctx context.Context, accountID string) ([]Bucket, error) {
	// The API lists one jurisdiction at a time.
	all := append([]string{""}, Jurisdictions...)
	lists, errs := make([][]Bucket, len(all)), make([]error, len(all))
	var wg sync.WaitGroup
	for i, j := range all {
		wg.Go(func() { lists[i], errs[i] = c.bucketsIn(ctx, accountID, j) })
	}
	wg.Wait()
	if errs[0] != nil {
		return nil, errs[0]
	}
	for _, err := range errs[1:] {
		if err != nil && !refused(err) {
			return nil, err
		}
	}
	list := append([]Bucket{}, slices.Concat(lists...)...)
	slices.SortFunc(list, func(a, b Bucket) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Jurisdiction, b.Jurisdiction))
	})
	return list, nil
}

// Bucket returns a bucket with everything Cloudflare says about it.
func (c *Client) Bucket(ctx context.Context, accountID string, bucket Ref) (Bucket, error) {
	var got struct {
		sdk.Status
		Result bucketJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.buckets.Get(ctx, bucket.path(), cfr2.BucketGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)...); err != nil {
		return Bucket{}, err
	}
	if err := session.Read(resp, &got); err != nil {
		return Bucket{}, err
	}
	return got.Result.bucket(bucket.Jurisdiction), nil
}

// refused reports whether Cloudflare turned the request itself down, rather than failing or being out of reach.
func refused(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status < http.StatusInternalServerError && e.Status != http.StatusTooManyRequests
}

func (c *Client) bucketsIn(ctx context.Context, accountID, jurisdiction string) ([]Bucket, error) {
	var list []Bucket
	for cursor := ""; ; {
		params := cfr2.BucketListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(1000.0)}
		if cursor != "" {
			params.Cursor = sdk.String(cursor)
		}
		// The SDK's own answer leaves out the cursor.
		var page struct {
			sdk.Status
			Result struct {
				Buckets []bucketJSON `json:"buckets"`
			} `json:"result"`
			Info struct {
				Cursor string `json:"cursor"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.buckets.List(ctx, params, in(jurisdiction, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)...); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		for _, b := range page.Result.Buckets {
			list = append(list, b.bucket(jurisdiction))
		}
		if page.Info.Cursor == "" || page.Info.Cursor == cursor || len(page.Result.Buckets) == 0 {
			return list, nil
		}
		cursor = page.Info.Cursor
	}
}

// CreateBucket makes a bucket and returns it as Cloudflare placed it. It refuses a name ValidBucketName does without asking.
func (c *Client) CreateBucket(ctx context.Context, accountID string, b NewBucket) (Bucket, error) {
	if !ValidBucketName(b.Name) {
		return Bucket{}, ErrBucketName
	}
	params := cfr2.BucketNewParams{AccountID: sdk.String(accountID), Name: sdk.String(b.Name)}
	params.StorageClass.Value, params.StorageClass.Present = cfr2.BucketNewParamsStorageClass(cmp.Or(b.StorageClass, Standard)), true
	if b.Location != "" {
		params.LocationHint.Value, params.LocationHint.Present = cfr2.BucketNewParamsLocationHint(b.Location), true
	}
	var made struct {
		sdk.Status
		Result bucketJSON `json:"result"`
	}
	// A name that is taken answers 409, which the SDK would send again.
	var resp *http.Response
	if _, err := c.buckets.New(ctx, params, in(b.Jurisdiction, option.WithResponseBodyInto(&resp), sdk.DeferRefusal, session.Once())...); err != nil {
		return Bucket{}, err
	}
	if err := session.Read(resp, &made); err != nil {
		return Bucket{}, err
	}
	return made.Result.bucket(b.Jurisdiction), nil
}

// DeleteBucket removes a bucket, which Cloudflare refuses while there are objects or unfinished uploads in it.
func (c *Client) DeleteBucket(ctx context.Context, accountID string, bucket Ref) error {
	// A bucket that is not empty answers 409, which the SDK would send again.
	_, err := c.buckets.Delete(ctx, bucket.path(), cfr2.BucketDeleteParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, session.Once())...)
	return err
}

// SetStorageClass changes what new objects of the bucket get. Those in it keep theirs.
func (c *Client) SetStorageClass(ctx context.Context, accountID string, bucket Ref, class string) error {
	params := cfr2.BucketEditParams{AccountID: sdk.String(accountID)}
	params.StorageClass.Value, params.StorageClass.Present = cfr2.BucketEditParamsCfR2StorageClass(class), true
	_, err := c.buckets.Edit(ctx, bucket.path(), params, in(bucket.Jurisdiction)...)
	return err
}

// unmeasured is how long a storage class may go without a measure and still count, as an hour can pass without one. Cloudflare does not say whether it goes on measuring a class whose objects were all moved or deleted, and an old measure would count those that moved twice.
const unmeasured = 2 * time.Hour

const usageQuery = `query($account: string!, $bucket: string, $since: Time, $until: Time) {
  viewer { accounts(filter: {accountTag: $account}) {
    r2StorageAdaptiveGroups(limit: 100, filter: {bucketName: $bucket, datetime_geq: $since, datetime_leq: $until}, orderBy: [datetime_DESC]) {
      max { objectCount payloadSize metadataSize } dimensions { datetime storageClass }
    }
  } }
}`

// Usage returns how much is in a bucket, from Cloudflare's analytics: the credentials need the Account Analytics permission to read them.
func (c *Client) Usage(ctx context.Context, accountID string, bucket Ref) (Usage, error) {
	now := time.Now().UTC()
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []struct {
					Max struct {
						Objects  int64 `json:"objectCount"`
						Payload  int64 `json:"payloadSize"`
						Metadata int64 `json:"metadataSize"`
					} `json:"max"`
					Dimensions struct {
						Time  time.Time `json:"datetime"`
						Class string    `json:"storageClass"`
					} `json:"dimensions"`
				} `json:"r2StorageAdaptiveGroups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	err := c.session.GraphQL(ctx, usageQuery, map[string]any{"account": accountID, "bucket": bucket.measured(),
		"since": now.Add(-24 * time.Hour).Format(time.RFC3339), "until": now.Format(time.RFC3339)}, &data)
	if err != nil {
		return Usage{}, err
	}
	var u Usage
	counted := map[string]bool{}
	for _, a := range data.Viewer.Accounts {
		// The newest come first, and each storage class is measured by itself.
		for _, g := range a.Groups {
			at, class := g.Dimensions.Time, g.Dimensions.Class
			if u.Measured.IsZero() {
				u.Measured = at
			}
			if counted[class] || u.Measured.Sub(at) > unmeasured {
				continue
			}
			counted[class] = true
			u.Objects += g.Max.Objects
			u.Size += g.Max.Payload + g.Max.Metadata
		}
	}
	return u, nil
}
