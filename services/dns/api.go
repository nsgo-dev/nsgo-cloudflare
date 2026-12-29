// Package dns shows and changes the DNS records of a zone: Client for a program's own use, View for an app's screen.
package dns

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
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

// listRecordJSON decodes a DNS record for List without allocating a settings map per record.
type listRecordJSON struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Content   string          `json:"content"`
	TTL       float64         `json:"ttl"`
	Priority  float64         `json:"priority"`
	Proxied   bool            `json:"proxied"`
	Proxiable bool            `json:"proxiable"`
	Comment   string          `json:"comment"`
	Modified  time.Time       `json:"modified_on"`
	Data      json.RawMessage `json:"data"`
	Tags      []string        `json:"tags"`
	Settings  struct {
		FlattenCNAME bool `json:"flatten_cname"`
		IPv4Only     bool `json:"ipv4_only"`
		IPv6Only     bool `json:"ipv6_only"`
	} `json:"settings"`
}

func (r *listRecordJSON) record() Record {
	record := Record{ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: int(r.TTL), Priority: int(r.Priority),
		Proxied: r.Proxied, Proxiable: r.Proxiable, Comment: r.Comment, Tags: r.Tags, Flatten: r.Settings.FlattenCNAME, IPv4Only: r.Settings.IPv4Only, IPv6Only: r.Settings.IPv6Only, Modified: r.Modified}
	if read := structures[record.Type]; read != nil {
		record.Data = read(r.Data)
	}
	return record
}

// recordJSON decodes a DNS record directly without the SDK's 19-variant union reflection.
type recordJSON struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Content   string          `json:"content"`
	TTL       float64         `json:"ttl"`
	Priority  float64         `json:"priority"`
	Proxied   bool            `json:"proxied"`
	Proxiable bool            `json:"proxiable"`
	Comment   string          `json:"comment"`
	Modified  time.Time       `json:"modified_on"`
	Data      json.RawMessage `json:"data"`
	Tags      []string        `json:"tags"`
	Settings  map[string]any  `json:"settings"`
}

func (r *recordJSON) record() Record {
	set := func(name string) bool { on, _ := r.Settings[name].(bool); return on }
	record := Record{ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: int(r.TTL), Priority: int(r.Priority),
		Proxied: r.Proxied, Proxiable: r.Proxiable, Comment: r.Comment, Tags: r.Tags, Flatten: set("flatten_cname"), IPv4Only: set("ipv4_only"), IPv6Only: set("ipv6_only"), Modified: r.Modified}
	if read := structures[record.Type]; read != nil {
		record.Data = read(r.Data)
	}
	return record
}

func recordKey(r Record) string {
	if r.ID != "" {
		return r.ID
	}
	return r.Type + "\x00" + r.Name + "\x00" + r.Content
}

// perPage keeps a zone of ten thousand records to a few requests: Cloudflare allows millions in one, and 1,200 requests in five minutes.
const perPage = 5000

// List returns every record of the zone, by name and then type.
func (c *Client) List(ctx context.Context, zoneID string) ([]Record, error) {
	var list []Record
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []listRecordJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := cfdns.RecordListParams{ZoneID: sdk.String(zoneID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(perPage)}
		var resp *http.Response
		if _, err := c.records.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			list = make([]Record, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].record()
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				seen[recordKey(list[i])] = struct{}{}
			}
		}
		added := 0
		for i := range page.Result {
			r := page.Result[i].record()
			key := recordKey(r)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			list = append(list, r)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Record{}
	}
	return sorted(list), nil
}

// sorted puts list in the order the views show, by name and then type.
func sorted(list []Record) []Record {
	slices.SortStableFunc(list, func(a, b Record) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Type, b.Type), strings.Compare(a.Content, b.Content))
	})
	return list
}

// Create adds r, whose ID is ignored, and returns it as Cloudflare keeps it.
func (c *Client) Create(ctx context.Context, zoneID string, r Record) (Record, error) {
	body := cfdns.RecordNewParamsBody{Name: sdk.String(r.Name), Comment: sdk.String(r.Comment)}
	body.Type.Value, body.Type.Present = cfdns.RecordNewParamsBodyType(r.Type), true
	body.TTL.Value, body.TTL.Present = cfdns.TTL(cmp.Or(r.TTL, Automatic)), true
	if structured(r.Type) {
		body.Data.Value, body.Data.Present = r.Data, true
	} else {
		body.Content = sdk.String(r.Content)
	}
	if CanProxy(r.Type) {
		body.Proxied = sdk.Bool(r.Proxied)
	}
	if prioritized(r.Type) {
		body.Priority = sdk.Float(float64(r.Priority))
	}
	if len(r.Tags) > 0 {
		body.Tags.Value, body.Tags.Present = r.Tags, true
	}
	if settings, some := r.settings(Record{}, nil); some {
		body.Settings.Value, body.Settings.Present = settings, true
	}
	var made struct {
		sdk.Status
		Result recordJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.records.New(ctx, cfdns.RecordNewParams{ZoneID: sdk.String(zoneID), Body: body}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal, session.Once()); err != nil {
		return Record{}, err
	}
	if err := session.Read(resp, &made); err != nil {
		return Record{}, err
	}
	return made.Result.record(), nil
}

// Update reads the record id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Record does not hold. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, zoneID, id string, change func(*Record) error) (Record, error) {
	var now struct {
		sdk.Status
		Result recordJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.records.Get(ctx, id, cfdns.RecordGetParams{ZoneID: sdk.String(zoneID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return Record{}, err
	}
	if err := session.Read(resp, &now); err != nil {
		return Record{}, err
	}
	was := now.Result.record()
	r := was
	r.Tags = slices.Clone(was.Tags)
	if err := change(&r); err != nil {
		return Record{}, err
	}
	body := cfdns.RecordEditParamsBody{Name: sdk.String(r.Name), Comment: sdk.String(r.Comment)}
	body.Type.Value, body.Type.Present = cfdns.RecordEditParamsBodyType(r.Type), true
	body.TTL.Value, body.TTL.Present = cfdns.TTL(cmp.Or(r.TTL, Automatic)), true
	if structured(r.Type) {
		body.Data.Value, body.Data.Present = r.Data, true
	} else {
		body.Content = sdk.String(r.Content)
	}
	if CanProxy(r.Type) {
		body.Proxied = sdk.Bool(r.Proxied)
	}
	if prioritized(r.Type) {
		body.Priority = sdk.Float(float64(r.Priority))
	}
	// Only what changes: the free plan has neither, and refuses them.
	if !sameTags(r.Tags, was.Tags) {
		body.Tags.Value, body.Tags.Present = append([]string{}, r.Tags...), true
	}
	if settings, some := r.settings(was, now.Result.Settings); some {
		body.Settings.Value, body.Settings.Present = settings, true
	}
	var changed struct {
		sdk.Status
		Result recordJSON `json:"result"`
	}
	var editResp *http.Response
	if _, err := c.records.Edit(ctx, id, cfdns.RecordEditParams{ZoneID: sdk.String(zoneID), Body: body}, option.WithResponseBodyInto(&editResp), sdk.DeferRefusal); err != nil {
		return Record{}, err
	}
	if err := session.Read(editResp, &changed); err != nil {
		return Record{}, err
	}
	return changed.Result.record(), nil
}

// settings are now, a record's own, with what r has other than was. some is false when nothing is.
func (r Record) settings(was Record, now map[string]any) (all map[string]any, some bool) {
	if all = maps.Clone(now); all == nil {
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
	_, err := c.records.Delete(ctx, id, cfdns.RecordDeleteParams{ZoneID: sdk.String(zoneID)})
	return session.Gone(err)
}

// Export returns the zone's records as a BIND file.
func (c *Client) Export(ctx context.Context, zoneID string) (string, error) {
	text, err := c.records.Export(ctx, cfdns.RecordExportParams{ZoneID: sdk.String(zoneID)})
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
	r, err := c.records.Import(ctx, cfdns.RecordImportParams{ZoneID: sdk.String(zoneID), File: sdk.String(bind), Proxied: sdk.String(flag)})
	if err != nil {
		return 0, err
	}
	return int(r.RecsAdded), nil
}
