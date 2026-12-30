package email

import (
	"context"
	"net/http"
	"slices"
	"strings"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	cfemail "github.com/cloudflare/cloudflare-go/v7/email_routing"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// State is whether a zone has a DNS record that Email Routing or Email Sending needs.
type State uint8

const (
	// StateUnknown is a record that could not be looked for.
	StateUnknown State = iota
	StateFound
	StateMissing
	// StateDiffers has another record in its place, which Enable does not touch: an SPF record without Cloudflare's servers, more than one SPF or DMARC record, or another key.
	StateDiffers
)

// Record is a DNS record that Email Routing or Email Sending needs, or one in its way.
type Record struct {
	Type, Name, Content string
	Priority            int
	State               State
	// Now is what the zone has instead when State is StateDiffers.
	Now string
}

// DNS are the records behind a zone's Email Routing, or behind one of its sending domains.
type DNS struct {
	// Records are those it needs.
	Records []Record
	// Others are the MX records of other mail servers, beside which Cloudflare does not turn Email Routing on. A sending domain's are not looked for.
	Others []Record
	// Checked is whether the zone's own records could be read, which takes another permission. Without them no state is known.
	Checked bool
}

// Missing reports whether Enable has records to add.
func (d DNS) Missing() bool {
	return slices.ContainsFunc(d.Records, func(r Record) bool { return r.State == StateMissing })
}

// DNS returns the records the zone's Email Routing needs, compared with those it has. zoneName is the zone's domain, which is asked for when empty.
func (c *Client) DNS(ctx context.Context, zoneID, zoneName string) (DNS, error) {
	zoneName, err := c.domain(ctx, zoneID, zoneName)
	if err != nil {
		return DNS{}, err
	}
	needed, err := c.routing.DNS.Get(ctx, cfemail.DNSGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return DNS{}, err
	}
	var list []cfemail.DNSRecord
	if needed != nil {
		list = *needed
	}
	d, has, err := c.compared(ctx, zoneID, zoneName, list)
	for _, r := range has {
		if r.Type != "MX" {
			continue
		}
		at, same := false, false
		for _, n := range d.Records {
			if n.Type == "MX" && strings.EqualFold(n.Name, r.Name) {
				at, same = true, same || strings.EqualFold(n.Content, r.Content)
			}
		}
		if at && !same && !cloudflares(r.Content) {
			d.Others = append(d.Others, r)
		}
	}
	return d, err
}

// domain is the zone's, as DNS has it: name, or what Cloudflare calls the zone when that is empty.
func (c *Client) domain(ctx context.Context, zoneID, name string) (string, error) {
	if name != "" {
		return input.ASCII(name), nil
	}
	s, err := c.Settings(ctx, zoneID)
	return input.ASCII(s.Name), err
}

// compared are the needed records with their state in the zone, and the zone's own of the same types.
func (c *Client) compared(ctx context.Context, zoneID, zoneName string, needed []cfemail.DNSRecord) (d DNS, has []Record, err error) {
	zoneName = input.ASCII(zoneName)
	var types []string
	for _, r := range needed {
		d.Records = append(d.Records, Record{Type: string(r.Type), Name: fullName(r.Name, zoneName), Content: plain(string(r.Type), r.Content), Priority: int(r.Priority)})
		if !slices.Contains(types, string(r.Type)) {
			types = append(types, string(r.Type))
		}
	}
	for _, t := range types {
		var seen map[string]struct{}
		for pageNum := 1; ; pageNum++ {
			var page struct {
				sdk.Status
				Result []struct {
					ID       string  `json:"id"`
					Type     string  `json:"type"`
					Name     string  `json:"name"`
					Content  string  `json:"content"`
					Priority float64 `json:"priority"`
				} `json:"result"`
				Info struct {
					TotalPages int `json:"total_pages"`
				} `json:"result_info"`
			}
			params := cfdns.RecordListParams{ZoneID: sdk.String(zoneID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(500.0)}
			params.Type.Value, params.Type.Present = cfdns.RecordListParamsType(t), true
			var resp *http.Response
			_, err := c.records.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
			if err == nil {
				err = session.Read(resp, &page)
			}
			if kind := session.KindOf(err); kind == session.KindForbidden || kind == session.KindSignedOut {
				return d, nil, nil
			}
			if err != nil {
				return DNS{}, nil, err
			}
			if len(page.Result) == 0 {
				break
			}
			if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
				seen = make(map[string]struct{}, len(page.Result))
			}
			added := 0
			for _, r := range page.Result {
				if seen != nil {
					key := r.ID
					if key == "" {
						key = r.Type + "\x00" + r.Name + "\x00" + r.Content
					}
					if _, dup := seen[key]; dup {
						continue
					}
					seen[key] = struct{}{}
				}
				if r.Type == t {
					has = append(has, Record{Type: t, Name: r.Name, Content: plain(t, r.Content), Priority: int(r.Priority)})
				}
				added++
			}
			if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
				break
			}
		}
	}
	d.Checked = true
	for i := range d.Records {
		compare(&d.Records[i], has)
	}
	return d, has, nil
}

// cloudflares reports whether host is one of Email Routing's servers. Their names differ between zones, so one of them may not be among those needed now, and it still takes the zone's mail.
func cloudflares(host string) bool {
	return strings.HasSuffix(strings.ToLower(host), ".mx.cloudflare.net")
}

// compare sets the state of the needed record r in a zone that has these.
func compare(r *Record, has []Record) {
	var beside []string
	for _, h := range has {
		if h.Type != r.Type || !strings.EqualFold(h.Name, r.Name) {
			continue
		}
		if h.Content == r.Content || r.Type != "TXT" && strings.EqualFold(h.Content, r.Content) {
			r.State = StateFound
		}
		if kind := txtKind(r.Content); r.Type == "TXT" && kind != "" && kind == txtKind(h.Content) {
			beside = append(beside, h.Content)
		}
	}
	switch {
	case (isSPF(r.Content) || isDMARC(r.Content)) && len(beside) > 1:
		// Two of them at one name are as good as none.
		r.State = StateDiffers
	case isDMARC(r.Content) && len(beside) == 1:
		// Cloudflare asks for a DMARC record and leaves the policy to the zone.
		r.State, r.Content = StateFound, beside[0]
		return
	case r.State == StateFound:
		return
	case isSPF(r.Content) && len(beside) == 1 && includes(beside[0], r.Content):
		r.State = StateFound
		return
	case len(beside) == 0:
		r.State = StateMissing
		return
	default:
		r.State = StateDiffers
	}
	r.Now = strings.Join(beside, "\n")
}

// txtKind is what a TXT record is for, such as "v=spf1", empty when it does not say.
func txtKind(content string) string {
	first, _, _ := strings.Cut(content, " ")
	first, _, _ = strings.Cut(strings.ToLower(first), ";")
	if strings.HasPrefix(first, "v=") {
		return first
	}
	return ""
}

func isSPF(content string) bool { return txtKind(content) == "v=spf1" }

func isDMARC(content string) bool { return txtKind(content) == "v=dmarc1" }

// Includes are the "include:" parts of an SPF record, which a zone's own SPF record needs to have.
func (r Record) Includes() []string {
	if !isSPF(r.Content) {
		return nil
	}
	return slices.DeleteFunc(strings.Fields(r.Content), func(f string) bool { return !strings.HasPrefix(strings.ToLower(f), "include:") })
}

// includes reports whether the SPF record spf allows all the servers that needed includes.
func includes(spf, needed string) bool {
	has := strings.Fields(strings.ToLower(spf))
	for _, f := range (Record{Content: needed}).Includes() {
		if !slices.Contains(has, strings.ToLower(f)) {
			return false
		}
	}
	return true
}

// fullName is a record's name with the zone's, which the API may leave out or write as "@".
func fullName(name, zone string) string {
	name = strings.TrimSuffix(name, ".")
	switch {
	case zone == "" || strings.EqualFold(name, zone) || strings.HasSuffix(strings.ToLower(name), "."+strings.ToLower(zone)):
		return name
	case name == "@" || name == "":
		return zone
	}
	return name + "." + zone
}

// plain is a record's content as one text: a TXT record's may come in quotes, and a long one in several pieces, and a host may end in a dot.
func plain(typ, content string) string {
	content = strings.TrimSpace(content)
	if typ != "TXT" {
		return strings.TrimSuffix(content, ".")
	}
	if len(content) < 2 || content[0] != '"' || content[len(content)-1] != '"' {
		return content
	}
	var b strings.Builder
	quoted := false
	for i := 0; i < len(content); i++ {
		switch c := content[i]; {
		case c == '"':
			quoted = !quoted
		case c == '\\' && quoted && i+1 < len(content):
			i++
			b.WriteByte(content[i])
		case quoted:
			b.WriteByte(c)
		}
	}
	return b.String()
}
