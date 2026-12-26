// Package dns shows and changes the DNS records of a zone: Client for a program's own use, View for an app's screen.
package dns

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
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
	ID   string
	Type string
	Name string
	// Content is what the record holds as text. Create and Update make it from Data for the types that have some.
	Content string
	// Data is what a record of several fields holds: a CAA, SRV, SVCB (of HTTPS records too), TLSA (of SMIMEA records too), DS, DNSKEY, SSHFP, URI, NAPTR, CERT or LOC, and nil for the other types.
	Data any
	TTL  int
	// Priority is that of an MX or URI record. An SRV, HTTPS or SVCB record has its own in Data.
	Priority int
	Proxied  bool
	// Proxiable is whether Cloudflare can proxy a record of this type and content.
	Proxiable bool
	Comment   string
	// Tags are names with a value after a colon, or names alone. A zone on a free plan has none.
	Tags []string
	// Flatten has Cloudflare answer with the addresses that a CNAME record leads to, in place of its content. A proxied one and one at the zone's top are always answered so.
	Flatten bool
	// IPv4Only and IPv6Only leave the other kind of address out of the answers for a proxied record.
	IPv4Only, IPv6Only bool
	Modified           time.Time
}

// Types are the records Create and Update take, all that Cloudflare's API writes: the common ones first.
var Types = []string{"A", "AAAA", "CNAME", "TXT", "MX", "NS", "SRV", "CAA", "HTTPS", "SVCB", "PTR", "TLSA", "SSHFP", "DS", "URI", "NAPTR", "LOC", "CERT", "SMIMEA", "OPENPGPKEY", "DNSKEY"}

// Editable reports whether Create and Update take records of type t.
func Editable(t string) bool { return slices.Contains(Types, t) }

// prioritized reports whether records of type t have a Priority.
func prioritized(t string) bool { return t == "MX" || t == "URI" }

// CanProxy reports whether Cloudflare can proxy records of type t.
func CanProxy(t string) bool { return t == "A" || t == "AAAA" || t == "CNAME" }

// Client reads and changes the records of zones, their DNSSEC and their DNS settings, and counts the queries for them.
type Client struct {
	session  *session.Session
	records  *cfdns.RecordService
	dnssec   *cfdns.DNSSECService
	settings *cfdns.SettingZoneService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, records: cfdns.NewRecordService(s.Options()...), dnssec: cfdns.NewDNSSECService(s.Options()...), settings: cfdns.NewSettingZoneService(s.Options()...)}
}

func recordOf(r *cfdns.RecordResponse) Record {
	// The SDK tells no types apart and reads every record as an A record, which has neither of these two and no Flatten.
	var more struct {
		Priority float64         `json:"priority"`
		Data     json.RawMessage `json:"data"`
		Tags     []string        `json:"tags"`
		Settings struct {
			Flatten  bool `json:"flatten_cname"`
			IPv4Only bool `json:"ipv4_only"`
			IPv6Only bool `json:"ipv6_only"`
		} `json:"settings"`
	}
	_ = json.Unmarshal([]byte(r.JSON.RawJSON()), &more)
	record := Record{ID: r.ID, Type: string(r.Type), Name: r.Name, Content: r.Content, TTL: int(r.TTL), Priority: int(more.Priority),
		Proxied: r.Proxied, Proxiable: r.Proxiable, Comment: r.Comment, Tags: more.Tags, Flatten: more.Settings.Flatten, IPv4Only: more.Settings.IPv4Only, IPv6Only: more.Settings.IPv6Only, Modified: r.ModifiedOn}
	if read := structures[record.Type]; read != nil {
		record.Data = read(more.Data)
	}
	return record
}

// perPage keeps a zone of ten thousand records to a few requests: Cloudflare allows millions in one, and 1,200 requests in five minutes.
const perPage = 5000

// List returns every record of the zone, by name and then type.
func (c *Client) List(ctx context.Context, zoneID string) ([]Record, error) {
	found, err := session.All(ctx, c.records.ListAutoPaging(ctx, cfdns.RecordListParams{ZoneID: cloudflare.F(zoneID), PerPage: cloudflare.F[float64](perPage)}))
	if err != nil {
		return nil, err
	}
	return sorted(found), nil
}

func sorted(found []cfdns.RecordResponse) []Record {
	list := make([]Record, len(found))
	for i := range found {
		list[i] = recordOf(&found[i])
	}
	slices.SortStableFunc(list, func(a, b Record) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Type, b.Type), strings.Compare(a.Content, b.Content))
	})
	return list
}

// Create adds r, whose ID is ignored, and returns it as Cloudflare keeps it.
func (c *Client) Create(ctx context.Context, zoneID string, r Record) (Record, error) {
	body := cfdns.RecordNewParamsBody{Name: cloudflare.F(r.Name), Type: cloudflare.F(cfdns.RecordNewParamsBodyType(r.Type)),
		TTL: cloudflare.F(cfdns.TTL(cmp.Or(r.TTL, Automatic))), Comment: cloudflare.F(r.Comment)}
	if structured(r.Type) {
		body.Data = cloudflare.F(r.Data)
	} else {
		body.Content = cloudflare.F(r.Content)
	}
	if CanProxy(r.Type) {
		body.Proxied = cloudflare.F(r.Proxied)
	}
	if prioritized(r.Type) {
		body.Priority = cloudflare.F(float64(r.Priority))
	}
	if len(r.Tags) > 0 {
		body.Tags = cloudflare.F[any](r.Tags)
	}
	if settings, some := r.settings(Record{}, nil); some {
		body.Settings = cloudflare.F[any](settings)
	}
	made, err := c.records.New(ctx, cfdns.RecordNewParams{ZoneID: cloudflare.F(zoneID), Body: body}, session.Once())
	if err != nil {
		return Record{}, err
	}
	return recordOf(made), nil
}

// Update reads the record id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Record does not hold. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, zoneID, id string, change func(*Record) error) (Record, error) {
	now, err := c.records.Get(ctx, id, cfdns.RecordGetParams{ZoneID: cloudflare.F(zoneID)})
	if err != nil {
		return Record{}, err
	}
	was := recordOf(now)
	r := was
	r.Tags = slices.Clone(was.Tags)
	if err := change(&r); err != nil {
		return Record{}, err
	}
	body := cfdns.RecordEditParamsBody{Name: cloudflare.F(r.Name), Type: cloudflare.F(cfdns.RecordEditParamsBodyType(r.Type)),
		TTL: cloudflare.F(cfdns.TTL(cmp.Or(r.TTL, Automatic))), Comment: cloudflare.F(r.Comment)}
	if structured(r.Type) {
		body.Data = cloudflare.F(r.Data)
	} else {
		body.Content = cloudflare.F(r.Content)
	}
	if CanProxy(r.Type) {
		body.Proxied = cloudflare.F(r.Proxied)
	}
	if prioritized(r.Type) {
		body.Priority = cloudflare.F(float64(r.Priority))
	}
	// Only what changes: the free plan has neither, and refuses them.
	if !sameTags(r.Tags, was.Tags) {
		body.Tags = cloudflare.F[any](append([]string{}, r.Tags...))
	}
	if settings, some := r.settings(was, []byte(now.JSON.RawJSON())); some {
		body.Settings = cloudflare.F[any](settings)
	}
	changed, err := c.records.Edit(ctx, id, cfdns.RecordEditParams{ZoneID: cloudflare.F(zoneID), Body: body})
	if err != nil {
		return Record{}, err
	}
	return recordOf(changed), nil
}

// settings are those in raw, a record's JSON, with what r has other than was. some is false when nothing is.
func (r Record) settings(was Record, raw []byte) (all map[string]any, some bool) {
	var now struct{ Settings map[string]any }
	_ = json.Unmarshal(raw, &now)
	if all = now.Settings; all == nil {
		all = map[string]any{}
	}
	for _, one := range []struct {
		name    string
		was, is bool
	}{{"flatten_cname", was.Flatten, r.Flatten}, {"ipv4_only", was.IPv4Only, r.IPv4Only}, {"ipv6_only", was.IPv6Only, r.IPv6Only}} {
		if one.is != one.was {
			all[one.name], some = one.is, true
		}
	}
	return all, some
}

// sameTags reports whether a and b are the same tags, whose order means nothing.
func sameTags(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(t string) bool { return !slices.Contains(b, t) })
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
