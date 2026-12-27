package email

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	cfauth "github.com/cloudflare/cloudflare-go/v7/email_auth"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TXT is a zone's own TXT record that says something of its mail.
type TXT struct {
	ID, Name string
	// Content is its text, without the quotes of a zone file.
	Content string
}

// Authentication are the records by which receivers tell a zone's mail from mail that only claims to be. More than one record of a kind is as good as none.
type Authentication struct {
	// Name is the zone's domain, where SPF stands. DMARC stands at "_dmarc" under it.
	Name       string
	SPF, DMARC []TXT
	// Alias is where a CNAME record in the DMARC record's place points, whose record counts then.
	Alias string
}

// Authentication returns the zone's SPF and DMARC records. zoneName is the zone's domain, which is asked for when empty.
func (c *Client) Authentication(ctx context.Context, zoneID, zoneName string) (a Authentication, err error) {
	if a.Name, err = c.domain(ctx, zoneID, zoneName); err != nil {
		return Authentication{}, err
	}
	at, err := c.standing(ctx, zoneID, a.Name)
	if err != nil {
		return Authentication{}, err
	}
	for _, r := range at {
		if r.Type == "TXT" && isSPF(r.Content) {
			a.SPF = append(a.SPF, r.TXT)
		}
	}
	if at, err = c.standing(ctx, zoneID, "_dmarc."+a.Name); err != nil {
		return Authentication{}, err
	}
	for _, r := range at {
		switch {
		case r.Type == "TXT" && isDMARC(r.Content):
			a.DMARC = append(a.DMARC, r.TXT)
		case r.Type == "CNAME":
			a.Alias = r.Content
		}
	}
	return a, nil
}

// standing is a record of any type at a name.
type standing struct {
	TXT
	Type string
}

func (c *Client) standing(ctx context.Context, zoneID, name string) (at []standing, err error) {
	params := cfdns.RecordListParams{ZoneID: sdk.String(zoneID), PerPage: sdk.Float(500.0)}
	params.Name.Value, params.Name.Present = cfdns.RecordListParamsName{Exact: sdk.String(name)}, true
	found, err := session.All(ctx, c.records.ListAutoPaging(ctx, params))
	for _, r := range found {
		if strings.EqualFold(r.Name, name) {
			at = append(at, standing{TXT{ID: r.ID, Name: r.Name, Content: plain(string(r.Type), r.Content)}, string(r.Type)})
		}
	}
	return at, err
}

// ErrChanged is what SaveAuthentication returns when the zone has something else by now.
var ErrChanged = errors.New("email: the record was changed elsewhere")

// SaveAuthentication has content, the text of an SPF or DMARC record, in the place of the record was, whose TTL, comment and tags stay. A was without an ID is a new record at its Name. It saves nothing and returns ErrChanged when the record is no longer as was has it, or when there is one of its kind already.
func (c *Client) SaveAuthentication(ctx context.Context, zoneID string, was TXT, content string) error {
	_, err := c.saveAuthentication(ctx, zoneID, was, content)
	return err
}

// saveAuthentication is SaveAuthentication, and returns the record it made of was.
func (c *Client) saveAuthentication(ctx context.Context, zoneID string, was TXT, content string) (TXT, error) {
	if was.ID == "" {
		at, err := c.standing(ctx, zoneID, was.Name)
		if err != nil {
			return TXT{}, err
		}
		if slices.ContainsFunc(at, func(r standing) bool {
			return r.Type == "TXT" && txtKind(r.Content) == txtKind(content) || r.Type == "CNAME" && isDMARC(content)
		}) {
			return TXT{}, ErrChanged
		}
		body := cfdns.RecordNewParamsBody{Name: sdk.String(was.Name), Content: sdk.String(quoted(content))}
		body.Type.Value, body.Type.Present = cfdns.RecordNewParamsBodyTypeTXT, true
		body.TTL.Value, body.TTL.Present = cfdns.TTL1, true
		made, err := c.records.New(ctx, cfdns.RecordNewParams{ZoneID: sdk.String(zoneID), Body: body}, session.Once())
		if err != nil {
			return TXT{}, err
		}
		return TXT{ID: made.ID, Name: made.Name, Content: plain("TXT", made.Content)}, nil
	}
	now, err := c.records.Get(ctx, was.ID, cfdns.RecordGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return TXT{}, err
	}
	if now == nil || now.Type != cfdns.RecordResponseTypeTXT || !strings.EqualFold(now.Name, was.Name) || plain("TXT", now.Content) != was.Content {
		return TXT{}, ErrChanged
	}
	params := cfdns.RecordEditParamsBody{Name: sdk.String(now.Name), Content: sdk.String(quoted(content))}
	params.Type.Value, params.Type.Present = cfdns.RecordEditParamsBodyTypeTXT, true
	params.TTL.Value, params.TTL.Present = cmp.Or(now.TTL, cfdns.TTL1), true
	saved, err := c.records.Edit(ctx, was.ID, cfdns.RecordEditParams{ZoneID: sdk.String(zoneID), Body: params})
	if err != nil {
		return TXT{}, err
	}
	return TXT{ID: saved.ID, Name: saved.Name, Content: plain("TXT", saved.Content)}, nil
}

// quoted is a text as a TXT record holds it. Cloudflare splits a long one.
func quoted(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

// SPF is an SPF record in parts.
type SPF struct {
	// Terms are what stands before All, in order: the servers that may send, such as "include:_spf.example.net", "ip4:192.0.2.0/24" or "mx", and modifiers such as "redirect=example.net".
	Terms []string
	// All is what becomes of mail from any other server: one of the constants, or empty when the record does not say.
	All string
	// After is what follows All. A server there counts for nothing.
	After []string
}

// What SPF.All says.
const (
	AllFail     = "-all"
	AllSoftFail = "~all"
	AllNeutral  = "?all"
	AllPass     = "+all"
)

// ParseSPF takes the text of an SPF record apart.
func ParseSPF(content string) (s SPF) {
	fields := strings.Fields(content)
	if len(fields) > 0 && isSPF(fields[0]) {
		fields = fields[1:]
	}
	for _, f := range fields {
		all := strings.ToLower(f)
		if all == "all" {
			all = AllPass
		}
		switch {
		case s.All != "":
			s.After = append(s.After, f)
		case all == AllFail || all == AllSoftFail || all == AllNeutral || all == AllPass:
			s.All = all
		default:
			s.Terms = append(s.Terms, f)
		}
	}
	return s
}

// String is the text of the record.
func (s SPF) String() string {
	parts := append([]string{"v=spf1"}, s.Terms...)
	if s.All != "" {
		parts = append(parts, s.All)
	}
	return strings.Join(append(parts, s.After...), " ")
}

// term is what someone typed as a term of an SPF record, where an address stands for itself and a domain for an include. ok is false for what an SPF record cannot hold there.
func term(typed string) (t string, ok bool) {
	if name, host, colon := strings.Cut(typed, ":"); colon {
		typed = name + ":" + input.ASCII(host)
	} else {
		typed = input.ASCII(typed)
	}
	if v := ipVersion(typed); v != "" {
		return v + ":" + typed, true
	}
	bare := strings.TrimLeft(typed, "+-~?")
	end := strings.IndexAny(bare, ":=/")
	if end < 0 {
		end = len(bare)
	}
	name, rest := strings.ToLower(bare[:end]), bare[end:]
	switch {
	case bare == "" || len(typed)-len(bare) > 1:
		return typed, false
	case strings.HasPrefix(rest, "="):
		return typed, name != "" && name != "v" && len(rest) > 1 && bare == typed
	case name == "ip4" || name == "ip6":
		return typed, len(rest) > 1 && ipVersion(rest[1:]) == name
	case name == "include" || name == "exists":
		return typed, len(rest) > 1 && rest[0] == ':'
	case name == "a" || name == "mx" || name == "ptr":
		return typed, len(rest) != 1
	}
	// A domain ends in a letter, unlike an address with a slip in it.
	last := name[max(len(name)-1, 0):]
	return "include:" + typed, rest == "" && bare == typed && strings.Contains(name, ".") && !strings.ContainsAny(name, `@,;"`) && last >= "a" && last <= "z"
}

// ipVersion is "ip4" or "ip6" for an address or a range of them, and empty for anything else.
func ipVersion(s string) string {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return ""
		}
		addr = p.Addr()
	}
	switch {
	case addr.Zone() != "":
		return ""
	case addr.Is4():
		return "ip4"
	}
	return "ip6"
}

// DMARC is a DMARC record in parts.
type DMARC struct {
	// Policy is what receivers are asked to do with mail that fails the checks, and Subdomains the same for that of the domains under the zone's, where empty is no different. They are one of the constants, or something receivers do not know.
	Policy, Subdomains string
	// Reports are where receivers send their daily counts, such as "mailto:dmarc@example.com".
	Reports []string
	// Others are the record's other tags, such as "pct=50", in their order.
	Others []string
}

// What DMARC.Policy says.
const (
	PolicyNone       = "none"
	PolicyQuarantine = "quarantine"
	PolicyReject     = "reject"
)

// ParseDMARC takes the text of a DMARC record apart.
func ParseDMARC(content string) (d DMARC) {
	for tag := range strings.SplitSeq(content, ";") {
		tag = strings.TrimSpace(tag)
		name, value, _ := strings.Cut(tag, "=")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "", "v":
		case "p":
			d.Policy = strings.ToLower(value)
		case "sp":
			d.Subdomains = strings.ToLower(value)
		case "rua":
			for uri := range strings.SplitSeq(value, ",") {
				if uri = strings.TrimSpace(uri); uri != "" {
					d.Reports = append(d.Reports, uri)
				}
			}
		default:
			d.Others = append(d.Others, tag)
		}
	}
	return d
}

// String is the text of the record.
func (d DMARC) String() string {
	tags := []string{"v=DMARC1", "p=" + cmp.Or(d.Policy, PolicyNone)}
	if d.Subdomains != "" {
		tags = append(tags, "sp="+d.Subdomains)
	}
	if len(d.Reports) > 0 {
		tags = append(tags, "rua="+strings.Join(d.Reports, ","))
	}
	return strings.Join(append(tags, d.Others...), "; ")
}

// MaxLookups is how many DNS lookups an SPF record may take, those of the records it includes among them. Receivers treat one that takes more as broken.
const MaxLookups = 10

// SPFCheck is what Cloudflare finds as it follows an SPF record.
type SPFCheck struct {
	Lookups  int
	Problems []SPFProblem
}

// Fine reports whether receivers can use the record.
func (c SPFCheck) Fine() bool { return len(c.Problems) == 0 && c.Lookups <= MaxLookups }

// What SPFProblem.Code says. Cloudflare may give others.
const (
	SPFLookupFailed     = "lookup_failed"
	SPFNotFound         = "spf_not_found"
	SPFInvalid          = "invalid_spf"
	SPFInvalidDomain    = "invalid_domain"
	SPFLoop             = "loop_detected"
	SPFInvalidMechanism = "invalid_mechanism"
	SPFTooLarge         = "resource_limit_exceeded"
	SPFTooManyLookups   = "max_lookups"
)

// SPFProblem is something wrong with an SPF record, or with one it includes: Domain is whose.
type SPFProblem struct{ Code, Domain, Message string }

// CheckSPF has Cloudflare follow the zone's SPF record recordID.
func (c *Client) CheckSPF(ctx context.Context, zoneID, recordID string) (check SPFCheck, err error) {
	r, err := c.spf.Get(ctx, cfauth.SPFInspectGetParams{ZoneID: sdk.String(zoneID), ID: sdk.String(recordID)})
	if err != nil || r == nil {
		return SPFCheck{}, err
	}
	check.Lookups = int(r.TotalLookups)
	for _, e := range r.Errors {
		check.Problems = append(check.Problems, SPFProblem{Code: string(e.Code), Domain: e.Domain, Message: e.Message})
	}
	return check, nil
}

// DMARCReports is whether Cloudflare gets the DMARC reports of a zone's mail and counts them.
type DMARCReports struct {
	Enabled bool
	// Status is what keeps reports from coming: one of the constants or a word newer than this package, and empty when all is well.
	Status string
}

// What DMARCReports.Status says.
const (
	ReportsNoRecord    = "missing-dmarc-report"
	ReportsManyRecords = "multiple-dmarc-reports"
	ReportsNoAddress   = "missing-dmarc-rua"
	// ReportsAlias is a CNAME record that leads to no DMARC record. One that leads to a good one is fine.
	ReportsAlias         = "cname-on-dmarc-record"
	ReportsNotAuthorized = "unauthorized-reporting-domain"
)

// DMARCReports returns whether Cloudflare gets the zone's DMARC reports.
func (c *Client) DMARCReports(ctx context.Context, zoneID string) (DMARCReports, error) {
	r, err := c.reports.Get(ctx, cfauth.DMARCReportGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil || r == nil {
		return DMARCReports{}, err
	}
	return DMARCReports{Enabled: r.Enabled, Status: string(r.Status)}, nil
}

// SetDMARCReports has Cloudflare get the zone's DMARC reports, or not. On also puts Cloudflare's address into the zone's DMARC record, or makes a record with it.
func (c *Client) SetDMARCReports(ctx context.Context, zoneID string, on bool) (DMARCReports, error) {
	r, err := c.reports.Edit(ctx, cfauth.DMARCReportEditParams{ZoneID: sdk.String(zoneID), Enabled: sdk.Bool(on)})
	if err != nil || r == nil {
		return DMARCReports{Enabled: on}, err
	}
	return DMARCReports{Enabled: r.Enabled, Status: string(r.Status)}, nil
}
