package r2

import (
	"context"
	"net/url"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/basin_catalog"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Catalog is Basin Catalog of a bucket, once R2 Data Catalog: its Apache Iceberg tables, for engines such as Spark and DuckDB to read and write.
type Catalog struct {
	On bool
	// URI and Warehouse are what an engine connects with, beside a token. A bucket whose catalog was never on has none.
	URI, Warehouse string
}

// CatalogTable is a table of a catalog.
type CatalogTable struct {
	Name string
	// Namespace is the path of the namespace it is in.
	Namespace []string
	// Location is where its files are, and Metadata the file that describes it. A table that is staged has no Metadata.
	Location, Metadata string
	// Updated is zero for a table that never was.
	Created, Updated time.Time
}

// changed is when the table last did.
func (t CatalogTable) changed() time.Time {
	if t.Updated.IsZero() {
		return t.Created
	}
	return t.Updated
}

// catalogPageSize is how many namespaces or tables Cloudflare gives at a time.
const catalogPageSize = 1000

// Catalog returns the bucket's catalog. One that was never on is off. The API has no way to name a jurisdiction, so the bucket is one without: what Cloudflare documents for buckets held to FedRAMP, in beta, is out of reach.
func (c *Client) Catalog(ctx context.Context, accountID, bucket string) (Catalog, error) {
	got, err := c.catalogs.Get(ctx, url.PathEscape(bucket), basin_catalog.BasinCatalogGetParams{AccountID: cloudflare.F(accountID)})
	if session.KindOf(err) == session.KindNotFound {
		return Catalog{}, nil
	}
	if err != nil {
		return Catalog{}, err
	}
	return Catalog{On: got.Status == basin_catalog.BasinCatalogGetResponseStatusActive, URI: got.CatalogURI, Warehouse: got.Name}, nil
}

// SetCatalog turns the bucket's catalog on or off. Off, engines no longer reach its tables, whose files stay in the bucket and which are back when it is on again.
func (c *Client) SetCatalog(ctx context.Context, accountID, bucket string, on bool) error {
	if on {
		_, err := c.catalogs.Enable(ctx, url.PathEscape(bucket), basin_catalog.BasinCatalogEnableParams{AccountID: cloudflare.F(accountID)})
		return err
	}
	return c.catalogs.Disable(ctx, url.PathEscape(bucket), basin_catalog.BasinCatalogDisableParams{AccountID: cloudflare.F(accountID)})
}

// Namespaces returns the paths of the namespaces directly in parent, or of those in none when parent is nil.
func (c *Client) Namespaces(ctx context.Context, accountID, bucket string, parent []string) ([][]string, error) {
	params := basin_catalog.NamespaceListParams{AccountID: cloudflare.F(accountID), PageSize: cloudflare.F(int64(catalogPageSize))}
	if len(parent) > 0 {
		params.Parent = cloudflare.F(joinNamespace(parent))
	}
	var list [][]string
	for {
		page, err := c.catalogs.Namespaces.List(ctx, url.PathEscape(bucket), params)
		if err != nil {
			return nil, err
		}
		list = append(list, page.Namespaces...)
		if page.NextPageToken == "" {
			return list, nil
		}
		params.PageToken = cloudflare.F(page.NextPageToken)
	}
}

// Tables returns the tables directly in the namespace at a path.
func (c *Client) Tables(ctx context.Context, accountID, bucket string, namespace []string) ([]CatalogTable, error) {
	params := basin_catalog.NamespaceTableListParams{AccountID: cloudflare.F(accountID), PageSize: cloudflare.F(int64(catalogPageSize)), ReturnDetails: cloudflare.F(true)}
	var list []CatalogTable
	for {
		page, err := c.catalogs.Namespaces.Tables.List(ctx, url.PathEscape(bucket), url.PathEscape(joinNamespace(namespace)), params)
		if err != nil {
			return nil, err
		}
		about := map[string]basin_catalog.NamespaceTableListResponseDetail{}
		for _, d := range page.Details {
			about[d.Identifier.Name] = d
		}
		for _, t := range page.Identifiers {
			d := about[t.Name]
			list = append(list, CatalogTable{Name: t.Name, Namespace: namespace, Location: d.Location, Metadata: d.MetadataLocation, Created: d.CreatedAt, Updated: d.UpdatedAt})
		}
		if page.NextPageToken == "" {
			return list, nil
		}
		params.PageToken = cloudflare.F(page.NextPageToken)
	}
}

// namespaceSeparator is between the parts of a namespace's path in a request.
const namespaceSeparator = "\x1f"

func joinNamespace(path []string) string { return strings.Join(path, namespaceSeparator) }
