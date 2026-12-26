// Package dns shows and changes the DNS records of a zone: Client for a program's own use, View for an app's screen.
package dns

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Automatic is the TTL that leaves the time to Cloudflare.
const Automatic = 1

// Record is a DNS record.
type Record struct {
	ID       string
	Type     string
	Name     string
	Content  string
	TTL      int
	Priority int
	Proxied  bool
	// Proxiable is whether Cloudflare can proxy a record of this type and content.
	Proxiable bool
	Comment   string
	Modified  time.Time
}

// Types are the records Create and Update take. Others, such as SRV, hold structured data: they list and delete, but are edited in Cloudflare's dashboard.
var Types = []string{"A", "AAAA", "CNAME", "TXT", "MX", "NS", "PTR"}

// Editable reports whether Create and Update take records of type t.
func Editable(t string) bool { return slices.Contains(Types, t) }

// CanProxy reports whether Cloudflare can proxy records of type t.
func CanProxy(t string) bool { return t == "A" || t == "AAAA" || t == "CNAME" }

// Client reads and changes the records of zones.
type Client struct {
	records *cfdns.RecordService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{records: cfdns.NewRecordService(s.Options()...)}
}

func recordOf(r *cfdns.RecordResponse) Record {
	// The SDK tells no types apart and reads every record as an A record, which has no priority.
	priority := int(r.Priority)
	if f, ok := r.JSON.ExtraFields["priority"]; ok && !f.IsNull() {
		if n, err := strconv.ParseFloat(f.Raw(), 64); err == nil {
			priority = int(n)
		}
	} else if priority == 0 {
		if raw := r.JSON.RawJSON(); strings.Contains(raw, `"priority"`) {
			var mx struct {
				Priority float64 `json:"priority"`
			}
			_ = json.Unmarshal([]byte(raw), &mx)
			priority = int(mx.Priority)
		}
	}
	return Record{ID: r.ID, Type: string(r.Type), Name: r.Name, Content: r.Content, TTL: int(r.TTL), Priority: priority,
		Proxied: r.Proxied, Proxiable: r.Proxiable, Comment: r.Comment, Modified: r.ModifiedOn}
}

// perPage keeps a zone of ten thousand records to a few requests: Cloudflare allows millions in one, and 1,200 requests in five minutes.
const perPage = 5000

// List returns every record of the zone, by name and then type.
func (c *Client) List(ctx context.Context, zoneID string) ([]Record, error) {
	found, err := session.All(ctx, c.records.ListAutoPaging(ctx, cfdns.RecordListParams{ZoneID: cloudflare.F(zoneID), PerPage: cloudflare.F[float64](perPage)}))
	if err != nil {
		return nil, err
	}
	list := make([]Record, len(found))
	for i := range found {
		list[i] = recordOf(&found[i])
	}
	slices.SortStableFunc(list, func(a, b Record) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Type, b.Type), strings.Compare(a.Content, b.Content))
	})
	return list, nil
}

// Create adds r, whose ID is ignored, and returns it as Cloudflare keeps it.
func (c *Client) Create(ctx context.Context, zoneID string, r Record) (Record, error) {
	body := cfdns.RecordNewParamsBody{Name: cloudflare.F(r.Name), Type: cloudflare.F(cfdns.RecordNewParamsBodyType(r.Type)), Content: cloudflare.F(r.Content),
		TTL: cloudflare.F(cfdns.TTL(cmp.Or(r.TTL, Automatic))), Comment: cloudflare.F(r.Comment)}
	if CanProxy(r.Type) {
		body.Proxied = cloudflare.F(r.Proxied)
	}
	if r.Type == "MX" {
		body.Priority = cloudflare.F(float64(r.Priority))
	}
	made, err := c.records.New(ctx, cfdns.RecordNewParams{ZoneID: cloudflare.F(zoneID), Body: body}, session.Once())
	if err != nil {
		return Record{}, err
	}
	return recordOf(made), nil
}

// Update reads the record id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Record does not hold, such as tags. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, zoneID, id string, change func(*Record) error) (Record, error) {
	now, err := c.records.Get(ctx, id, cfdns.RecordGetParams{ZoneID: cloudflare.F(zoneID)})
	if err != nil {
		return Record{}, err
	}
	r := recordOf(now)
	if err := change(&r); err != nil {
		return Record{}, err
	}
	body := cfdns.RecordEditParamsBody{Name: cloudflare.F(r.Name), Type: cloudflare.F(cfdns.RecordEditParamsBodyType(r.Type)), Content: cloudflare.F(r.Content),
		TTL: cloudflare.F(cfdns.TTL(cmp.Or(r.TTL, Automatic))), Comment: cloudflare.F(r.Comment)}
	if CanProxy(r.Type) {
		body.Proxied = cloudflare.F(r.Proxied)
	}
	if r.Type == "MX" {
		body.Priority = cloudflare.F(float64(r.Priority))
	}
	changed, err := c.records.Edit(ctx, id, cfdns.RecordEditParams{ZoneID: cloudflare.F(zoneID), Body: body})
	if err != nil {
		return Record{}, err
	}
	return recordOf(changed), nil
}

// Delete removes the record id.
func (c *Client) Delete(ctx context.Context, zoneID, id string) error {
	_, err := c.records.Delete(ctx, id, cfdns.RecordDeleteParams{ZoneID: cloudflare.F(zoneID)})
	return session.Gone(err)
}

// Export returns the zone's records as a BIND file.
func (c *Client) Export(ctx context.Context, zoneID string) (string, error) {
	text, err := c.records.Export(ctx, cfdns.RecordExportParams{ZoneID: cloudflare.F(zoneID)})
	if err != nil || text == nil {
		return "", err
	}
	return *text, nil
}

// Import adds the records of a BIND file and returns how many it added.
func (c *Client) Import(ctx context.Context, zoneID, bind string, proxied bool) (int, error) {
	flag := "false"
	if proxied {
		flag = "true"
	}
	r, err := c.records.Import(ctx, cfdns.RecordImportParams{ZoneID: cloudflare.F(zoneID), File: cloudflare.F(bind), Proxied: cloudflare.F(flag)})
	if err != nil {
		return 0, err
	}
	return int(r.RecsAdded), nil
}
