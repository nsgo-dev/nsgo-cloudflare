package email_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// demoSPF is the demo's SPF record.
const demoSPF = "v=spf1 include:_spf.mx.cloudflare.net include:_spf.example.net ~all"

func TestParseSPF(t *testing.T) {
	for content, want := range map[string]email.SPF{
		demoSPF:                                {Terms: []string{"include:_spf.mx.cloudflare.net", "include:_spf.example.net"}, All: email.AllSoftFail},
		"v=spf1 redirect=_spf.example.net":     {Terms: []string{"redirect=_spf.example.net"}},
		"v=spf1 mx -all exp=why.example.com a": {Terms: []string{"mx"}, All: email.AllFail, After: []string{"exp=why.example.com", "a"}},
		"v=spf1 ip4:192.0.2.1 new:thing ?all":  {Terms: []string{"ip4:192.0.2.1", "new:thing"}, All: email.AllNeutral},
		"v=spf1":                               {},
	} {
		got := email.ParseSPF(content)
		if !slices.Equal(got.Terms, want.Terms) || got.All != want.All || !slices.Equal(got.After, want.After) || got.String() != content {
			t.Errorf("%q is %+v, which writes %q", content, got, got)
		}
	}
	if got := email.ParseSPF("V=SPF1  A  All"); got.All != email.AllPass || got.String() != "v=spf1 A +all" {
		t.Errorf("a record in capitals writes %q", got)
	}
	if got := email.ParseSPF(""); got.String() != "v=spf1" {
		t.Errorf("nothing writes %q", got)
	}
}

func TestParseDMARC(t *testing.T) {
	d := email.ParseDMARC("v=DMARC1;p=Reject; pct=50 ;rua=mailto:a@example.com, mailto:b@example.net!10m; adkim=s; new=tag;")
	if d.Policy != email.PolicyReject || d.Subdomains != "" || !slices.Equal(d.Reports, []string{"mailto:a@example.com", "mailto:b@example.net!10m"}) || !slices.Equal(d.Others, []string{"pct=50", "adkim=s", "new=tag"}) {
		t.Fatalf("ParseDMARC = %+v", d)
	}
	d.Subdomains = email.PolicyNone
	if got := d.String(); got != "v=DMARC1; p=reject; sp=none; rua=mailto:a@example.com,mailto:b@example.net!10m; pct=50; adkim=s; new=tag" {
		t.Errorf("it writes %q", got)
	}
	if got := email.ParseDMARC("").String(); got != "v=DMARC1; p=none" {
		t.Errorf("nothing writes %q", got)
	}
}

// TestAuthenticationUnicode asks for the records of a website whose name is not ASCII by the Punycode that DNS has.
func TestAuthenticationUnicode(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "r1", "type": "TXT", "name": r.URL.Query().Get("name.exact"), "content": `"v=spf1 -all"`}})
	})
	a, err := email.NewClient(s.Session()).Authentication(t.Context(), cftest.ZoneID, "b\u00fccher.example")
	if err != nil || a.Name != "xn--bcher-kva.example" || len(a.SPF) != 1 || a.SPF[0].Name != a.Name || a.SPF[0].Content != "v=spf1 -all" {
		t.Fatalf("Authentication = %+v, %v", a, err)
	}
}

// add makes a record in the demo's zone.
func add(t *testing.T, s *cftest.Server, r dns.Record) dns.Record {
	t.Helper()
	made, err := dns.NewClient(s.Session()).Create(t.Context(), cftest.ZoneID, r)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

// texts are the TXT records of the demo's zone at name, without quotes.
func texts(t *testing.T, s *cftest.Server, name string) (at []dns.Record) {
	t.Helper()
	list, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.Type == "TXT" && r.Name == name {
			r.Content = strings.Trim(r.Content, `"`)
			at = append(at, r)
		}
	}
	return at
}

func TestAuthentication(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	mx := func() (all []dns.Record) {
		list, err := dns.NewClient(s.Session()).List(ctx, cftest.ZoneID)
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(list, func(r dns.Record) bool { return r.Type != "MX" })
	}
	before := len(mx())
	a, err := c.Authentication(ctx, cftest.ZoneID, "")
	if err != nil || a.Name != "example.com" || len(a.SPF) != 1 || a.SPF[0].Content != demoSPF || len(a.DMARC) != 0 || a.Alias != "" {
		t.Fatalf("Authentication = %+v, %v", a, err)
	}
	add(t, s, dns.Record{Type: "TXT", Name: "example.com", Content: "site-verification=v=spf1"})
	policy := email.DMARC{Policy: email.PolicyNone}.String()
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, email.TXT{Name: "_dmarc.example.com"}, policy); err != nil {
		t.Fatal(err)
	}
	// Two of them would be as good as none.
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, email.TXT{Name: "_dmarc.example.com"}, policy); !errors.Is(err, email.ErrChanged) {
		t.Errorf("a second DMARC record answers %v", err)
	}
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, email.TXT{Name: "example.com"}, "v=spf1 -all"); !errors.Is(err, email.ErrChanged) {
		t.Errorf("a second SPF record answers %v", err)
	}
	// What the record has beside its text stays.
	records := dns.NewClient(s.Session())
	if _, err := records.Update(ctx, cftest.ZoneID, a.SPF[0].ID, func(r *dns.Record) error { r.TTL, r.Comment = 300, "mail"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, a.SPF[0], "v=spf1 mx -all"); err != nil {
		t.Fatal(err)
	}
	if now := texts(t, s, "example.com"); len(now) != 2 || now[0].Content != "v=spf1 mx -all" || now[0].TTL != 300 || now[0].Comment != "mail" {
		t.Errorf("the records are %+v", now)
	}
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, a.SPF[0], "v=spf1 a -all"); !errors.Is(err, email.ErrChanged) {
		t.Errorf("a record changed since answers %v", err)
	}
	if a, err = c.Authentication(ctx, cftest.ZoneID, "example.com"); err != nil || len(a.SPF) != 1 || a.SPF[0].Content != "v=spf1 mx -all" || len(a.DMARC) != 1 || a.DMARC[0].Content != policy {
		t.Fatalf("Authentication = %+v, %v", a, err)
	}
	if n := len(mx()); n != before {
		t.Fatalf("%d MX records of %d", n, before)
	}
	// One whose record is gone, or whose answer was lost, is not made again.
	if err := records.Delete(ctx, cftest.ZoneID, a.DMARC[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, a.DMARC[0], policy); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a deleted record answers %v", err)
	}
	broken := faulty.New(cftest.Demo())
	lost := broken.Fail(faulty.Writes, faulty.Lost)
	if err := email.NewClient(broken.Session()).SaveAuthentication(ctx, cftest.ZoneID, email.TXT{Name: "_dmarc.example.com"}, policy); err == nil || lost.Hits() != 1 {
		t.Errorf("a lost answer is %v after %d requests", err, lost.Hits())
	}
}

func TestCheckSPF(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	check := func() email.SPFCheck {
		t.Helper()
		r, err := c.CheckSPF(ctx, cftest.ZoneID, texts(t, s, "example.com")[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := check(); r.Lookups != 4 || !r.Fine() {
		t.Errorf("CheckSPF = %+v", r)
	}
	a, err := c.Authentication(ctx, cftest.ZoneID, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SaveAuthentication(ctx, cftest.ZoneID, a.SPF[0], "v=spf1"+strings.Repeat(" mx a", 6)+" include:gone.invalid -all"); err != nil {
		t.Fatal(err)
	}
	if r := check(); r.Fine() || r.Lookups != 13 || len(r.Problems) != 2 || r.Problems[0].Code != email.SPFNotFound || r.Problems[0].Domain != "gone.invalid" || r.Problems[1].Code != email.SPFTooManyLookups {
		t.Errorf("CheckSPF = %+v", r)
	}
	if _, err := c.CheckSPF(ctx, cftest.ZoneID, "0123456789abcdef0123456789abcdef"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("an unknown record answers %v", err)
	}
}

func TestDMARCReports(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	if r, err := c.DMARCReports(ctx, cftest.ZoneID); err != nil || r.Enabled || r.Status != email.ReportsNoRecord {
		t.Fatalf("DMARCReports = %+v, %v", r, err)
	}
	made := add(t, s, dns.Record{Type: "TXT", Name: "_dmarc.example.com", Content: "v=DMARC1; p=reject; rua=mailto:dmarc@example.com"})
	if r, err := c.SetDMARCReports(ctx, cftest.ZoneID, true); err != nil || !r.Enabled || r.Status != "" {
		t.Fatalf("SetDMARCReports = %+v, %v", r, err)
	}
	a, err := c.Authentication(ctx, cftest.ZoneID, "example.com")
	if err != nil || len(a.DMARC) != 1 || a.DMARC[0].ID != made.ID {
		t.Fatalf("Authentication = %+v, %v", a, err)
	}
	if d := email.ParseDMARC(a.DMARC[0].Content); d.Policy != email.PolicyReject || len(d.Reports) != 2 {
		t.Errorf("the record is %+v", d)
	}
	if r, err := c.SetDMARCReports(ctx, cftest.ZoneID, false); err != nil || r.Enabled {
		t.Fatalf("SetDMARCReports = %+v, %v", r, err)
	}
}

// TestAuthenticationNulls reads answers with null for what they need not hold.
func TestAuthenticationNulls(t *testing.T) {
	for name, fault := range map[string]faulty.Fault{"fields": faulty.NullFields, "lists": faulty.NullLists(true), "result": faulty.NullResult} {
		s := faulty.New(cftest.Demo())
		id := texts(t, s.Server, "example.com")[0].ID
		s.Fail(faulty.Every, fault)
		c := email.NewClient(s.Session())
		if _, err := c.Authentication(t.Context(), cftest.ZoneID, "example.com"); err != nil {
			t.Errorf("%s: Authentication: %v", name, err)
		}
		if _, err := c.CheckSPF(t.Context(), cftest.ZoneID, id); err != nil {
			t.Errorf("%s: CheckSPF: %v", name, err)
		}
		if _, err := c.DMARCReports(t.Context(), cftest.ZoneID); err != nil {
			t.Errorf("%s: DMARCReports: %v", name, err)
		}
		if _, err := c.SetDMARCReports(t.Context(), cftest.ZoneID, true); err != nil {
			t.Errorf("%s: SetDMARCReports: %v", name, err)
		}
	}
}

// authTab opens the tab of the demo's zone.
func authTab(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width)
	app.WaitFor("text:hello@example.com", wait)
	app.ScrollIntoView("id:tab-authentication")
	app.Press("id:tab-authentication")
	app.WaitFor("id:spf", wait)
	return app
}

// TestEditSPF takes what stands for a server as it is typed, and shows the check of the new record.
func TestEditSPF(t *testing.T) {
	s := cftest.Demo()
	app := authTab(t, s, 900)
	app.WaitFor("id:spf-check >> text:4 of 10", wait)
	app.WaitFor("text:Mail from other servers: Suspicious", wait)
	if got := app.Find("id:spf-record-edit").Props.Label; got != "Edit SPF record" {
		t.Errorf("a screen reader reads %q", got)
	}
	app.Press("id:spf-record-edit")
	app.WaitFor("id:spf-form", wait)
	if app.Enabled("id:spf-form-submit") {
		t.Fatal("a record without a change can be saved")
	}
	for _, bad := range []string{"192.0.2.300", "someone@example.net", "ip4:2001:db8::1", "include:", "-all", "v=spf1", "mail"} {
		app.Clear("id:spf-servers")
		app.Type("id:spf-servers", bad)
		if app.Enabled("id:spf-form-submit") || !app.Exists("text:/Write one on each line/") || app.Exists("id:spf-preview") {
			t.Errorf("%q can be saved", bad)
		}
	}
	app.Clear("id:spf-servers")
	app.Type("id:spf-servers", "_spf.example.org\n192.0.2.0/24 2001:db8::1\nmx\nMX\na:b\u00fccher.example\n-ip4:192.0.2.7")
	pick(app, "spf-all", "Fails")
	const want = "v=spf1 include:_spf.example.org ip4:192.0.2.0/24 ip6:2001:db8::1 mx a:xn--bcher-kva.example -ip4:192.0.2.7 -all"
	if got := app.Find("id:spf-preview").Text; got != want {
		t.Fatalf("the form makes %q", got)
	}
	app.Press("id:spf-form-submit")
	app.WaitForGone("id:spf-form", wait)
	app.WaitFor("text:Mail from other servers: Fails", wait)
	app.WaitFor("id:spf-check >> text:3 of 10", wait)
	if now := texts(t, s, "example.com"); len(now) != 1 || now[0].Content != want {
		t.Fatalf("the records are %+v", now)
	}
}

// TestEditSPFStale does not overwrite what was changed elsewhere, and asks before it drops what was typed.
func TestEditSPFStale(t *testing.T) {
	s := cftest.Demo()
	app := authTab(t, s, 900)
	app.WaitFor("id:spf-record-edit", wait)
	app.Press("id:spf-record-edit")
	app.WaitFor("id:spf-form", wait)
	records(t, s, "TXT", func(c *dns.Client, r dns.Record) error {
		_, err := c.Update(t.Context(), cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "v=spf1 a ~all"; return nil })
		return err
	})
	pick(app, "spf-all", "Fails")
	app.Press("id:spf-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if now := texts(t, s, "example.com"); now[0].Content != "v=spf1 a ~all" {
		t.Fatalf("the record is %+v", now)
	}
	app.Press("id:spf-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:spf-form", wait)
}

// TestAddDMARC makes the record, warns of an address at another domain, and keeps the tags the form has no field for.
func TestAddDMARC(t *testing.T) {
	s := cftest.Demo()
	app := authTab(t, s, 900)
	app.WaitFor("id:dmarc-add", wait)
	app.Press("id:dmarc-add")
	app.WaitFor("id:dmarc-form", wait)
	if got := app.Find("id:dmarc-preview").Text; got != "v=DMARC1; p=none" {
		t.Fatalf("the form begins with %q", got)
	}
	app.Type("id:dmarc-reports", "dmarc")
	if app.Enabled("id:dmarc-form-submit") || !app.Exists("text:/one email address on each line/") {
		t.Fatal("a name without a domain can be saved")
	}
	app.Clear("id:dmarc-reports")
	app.Type("id:dmarc-reports", "dmarc@example.com\nreports@example.net")
	if got := app.Find("id:dmarc-elsewhere").Text; !strings.Contains(got, "example.net") {
		t.Errorf("another domain is noted as %q", got)
	}
	pick(app, "dmarc-policy", "Treated as spam")
	pick(app, "dmarc-subdomains", "Rejected")
	app.Press("id:dmarc-form-submit")
	app.WaitForGone("id:dmarc-form", wait)
	app.WaitFor("text:Mail that fails the checks: Treated as spam", wait)
	now := texts(t, s, "_dmarc.example.com")
	if len(now) != 1 || now[0].Content != "v=DMARC1; p=quarantine; sp=reject; rua=mailto:dmarc@example.com,mailto:reports@example.net" || now[0].TTL != dns.Automatic {
		t.Fatalf("the records are %+v", now)
	}

	if _, err := dns.NewClient(s.Session()).Update(t.Context(), cftest.ZoneID, now[0].ID, func(r *dns.Record) error { r.Content = `"v=DMARC1; pct=20; p=none; aspf=s"`; return nil }); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:Mail that fails the checks: Delivered as usual", wait)
	app.Press("id:dmarc-record-edit")
	app.WaitFor("id:dmarc-form", wait)
	pick(app, "dmarc-policy", "Rejected")
	app.Press("id:dmarc-form-submit")
	app.WaitForGone("id:dmarc-form", wait)
	if now := texts(t, s, "_dmarc.example.com"); now[0].Content != "v=DMARC1; p=reject; pct=20; aspf=s" {
		t.Fatalf("the record is %+v", now)
	}
}

// TestReportsSwitch asks before it changes the DMARC record, and puts Cloudflare's address back on request.
func TestReportsSwitch(t *testing.T) {
	s := cftest.Demo()
	app := authTab(t, s, 900)
	app.WaitFor("id:reports", wait)
	app.Press("id:reports")
	app.WaitFor("text:/adds an address of its own to the DMARC record of example.com/", wait)
	if len(texts(t, s, "_dmarc.example.com")) != 0 {
		t.Fatal("the record is made before the question is answered")
	}
	app.Press("id:confirm-action")
	app.WaitFor("id:dmarc-record", wait)
	app.WaitForGone("id:confirm", wait)
	now := texts(t, s, "_dmarc.example.com")
	if len(now) != 1 || !strings.Contains(now[0].Content, "@dmarc-reports.cloudflare.net") {
		t.Fatalf("the records are %+v", now)
	}
	app.Press("id:dmarc-record-edit")
	app.WaitFor("id:dmarc-form", wait)
	if app.Exists("id:dmarc-elsewhere") {
		t.Error("Cloudflare's own address is noted as another domain's")
	}
	app.Clear("id:dmarc-reports")
	app.Press("id:dmarc-form-submit")
	app.WaitForGone("id:dmarc-form", wait)
	app.WaitFor("text:/does not name Cloudflare's address/", wait)
	app.Press("id:reports-add")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:reports-add", wait)
	app.WaitForGone("id:confirm", wait)
	app.Press("id:reports")
	app.WaitFor("text:DMARC reports are off", wait)
	if r, err := email.NewClient(s.Session()).DMARCReports(t.Context(), cftest.ZoneID); err != nil || r.Enabled {
		t.Fatalf("DMARCReports = %+v, %v", r, err)
	}
}

// TestAuthenticationTrouble shows a zone with everything wrong, and refusals in the place of what they keep from showing.
func TestAuthenticationTrouble(t *testing.T) {
	s := cftest.Demo()
	add(t, s, dns.Record{Type: "TXT", Name: "example.com", Content: "v=spf1 include:gone.invalid -all"})
	add(t, s, dns.Record{Type: "CNAME", Name: "_dmarc.example.com", Content: "policy.example.net"})
	if _, err := email.NewClient(s.Session()).SetDMARCReports(t.Context(), cftest.ZoneID, true); err != nil {
		t.Fatal(err)
	}
	app := authTab(t, s, 900)
	app.WaitFor("text:/Only one SPF record may stand at a name/", wait)
	app.WaitFor("id:spf-problem >> text:gone.invalid", wait)
	app.WaitFor("id:dmarc-alias >> text:policy.example.net", wait)
	app.WaitFor("id:reports-row >> text:The CNAME record leads to no DMARC record.", wait)
	if app.Exists("id:dmarc-add") || app.Exists("id:reports-add") {
		t.Fatal("a record can be added beside the alias")
	}

	// The record that an alias leads to is not changed from here.
	s = cftest.Demo()
	add(t, s, dns.Record{Type: "CNAME", Name: "_dmarc.example.com", Content: "policy.example.com"})
	add(t, s, dns.Record{Type: "TXT", Name: "policy.example.com", Content: "v=DMARC1; p=reject"})
	if r, err := email.NewClient(s.Session()).SetDMARCReports(t.Context(), cftest.ZoneID, true); err != nil || r.Status != email.ReportsNoAddress {
		t.Fatalf("SetDMARCReports = %+v, %v", r, err)
	}
	app = authTab(t, s, 900)
	app.WaitFor("id:dmarc-alias >> text:policy.example.com", wait)
	app.WaitFor("id:reports-row >> text:/does not name Cloudflare's address/", wait)
	if app.Exists("id:dmarc-add") || app.Exists("id:reports-add") {
		t.Fatal("Cloudflare's address can be added beside the alias")
	}

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/email/auth/spf/inspect", denied)
	s.Handle("GET /zones/{zone}/email/auth/dmarc-reports", denied)
	app = authTab(t, s, 900)
	app.WaitFor("id:spf-check >> text:Not checked", wait)
	app.WaitFor("id:failure", wait)
	s.Handle("PATCH /zones/{zone}/dns_records/{record}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1004, "DNS Validation Error")
	})
	app.Press("id:spf-record-edit")
	app.WaitFor("id:spf-form", wait)
	pick(app, "spf-all", "Neutral")
	app.Press("id:spf-form-submit")
	app.WaitFor("id:spf-form-error", wait)
	if got := app.Find("id:spf-form-error").Text; !strings.Contains(got, "DNS Validation Error") {
		t.Errorf("the refusal reads %q", got)
	}

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/dns_records", denied)
	app = start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-authentication")
	app.WaitFor("id:failure", wait)
	app.WaitFor("id:reports", wait)
}

// TestLongRecord keeps the buttons in the window under the text of a long record.
func TestLongRecord(t *testing.T) {
	s := cftest.Demo()
	servers := ""
	for i := range 90 {
		servers += fmt.Sprintf(" ip4:192.0.2.%d", i)
	}
	records(t, s, "TXT", func(c *dns.Client, r dns.Record) error {
		_, err := c.Update(t.Context(), cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "v=spf1" + servers + " ~all"; return nil })
		return err
	})
	app := authTab(t, s, 360)
	app.WaitFor("id:spf-record-edit", wait)
	app.Press("id:spf-record-edit")
	app.WaitFor("id:spf-preview", wait)
	app.Advance(time.Second)
	within(t, app, "id:spf-form-submit", 700)
}

func TestAuthenticationPhone(t *testing.T) {
	s := cftest.Demo()
	add(t, s, dns.Record{Type: "TXT", Name: "_dmarc.example.com", Content: "v=DMARC1; p=reject; rua=mailto:dmarc@example.com"})
	app := authTab(t, s, 360)
	app.WaitFor("id:spf-check >> text:4 of 10", wait)
	app.WaitFor("id:reports", wait)
	for _, id := range []string{"spf-record", "spf-record-edit", "spf-lookups", "dmarc-record-edit", "reports"} {
		app.ScrollIntoView("id:" + id)
		fits(t, app, "id:"+id, 360)
	}
	app.Press("id:dmarc-record-edit")
	app.WaitFor("id:dmarc-form", wait)
	app.Type("id:dmarc-reports", "\nreports@example.net")
	for _, id := range []string{"dmarc-policy", "dmarc-subdomains", "dmarc-reports", "dmarc-preview", "dmarc-form-submit"} {
		fits(t, app, "id:"+id, 360)
	}
	app.Press("id:dmarc-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:dmarc-form", wait)
	app.ScrollIntoView("id:spf-record-edit")
	app.Press("id:spf-record-edit")
	app.WaitFor("id:spf-form", wait)
	for _, id := range []string{"spf-servers", "spf-all", "spf-preview", "spf-form-submit"} {
		fits(t, app, "id:"+id, 360)
	}
}
