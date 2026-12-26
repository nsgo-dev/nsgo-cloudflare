package dns_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

// samples are a record of each type with data.
var samples = []dns.Record{
	{Type: "CAA", Name: "example.com", Data: dns.CAA{Flags: 128, Tag: "issuewild", Value: "pki.example"}, Content: `128 issuewild "pki.example"`},
	{Type: "SRV", Name: "_xmpp._tcp.example.com", Data: dns.SRV{Priority: 0, Weight: 5, Port: 5223, Target: "chat.example.com"}, Content: "5 5223 chat.example.com"},
	{Type: "HTTPS", Name: "example.com", Data: dns.SVCB{Priority: 1, Target: ".", Value: `alpn="h3,h2"`}, Content: `1 . alpn="h3,h2"`},
	{Type: "SVCB", Name: "_dns.example.com", Data: dns.SVCB{Target: "dns.example.net"}, Content: "0 dns.example.net"},
	{Type: "TLSA", Name: "_443._tcp.example.com", Data: dns.TLSA{Usage: 3, Selector: 1, MatchingType: 1, Certificate: strings.Repeat("0a", 32)}, Content: "3 1 1 " + strings.Repeat("0a", 32)},
	{Type: "SMIMEA", Name: "c93f1e400f26708f98cb19d936620da35eec8f72e57f9eec01c1afd6._smimecert.example.com", Data: dns.TLSA{Usage: 3, Certificate: "3082"}, Content: "3 0 0 3082"},
	{Type: "DS", Name: "team.example.com", Data: dns.DS{KeyTag: 2371, Algorithm: 13, DigestType: 2, Digest: strings.Repeat("1f", 32)}, Content: "2371 13 2 " + strings.Repeat("1f", 32)},
	{Type: "DNSKEY", Name: "example.com", Data: dns.DNSKEY{Flags: 256, Protocol: 3, Algorithm: 13, PublicKey: "oJMRESz5E4gYzS/q6XDrvU1qMPYIjCWzJaOau8XNEZeqCYKD5ar0IRd8KqXXFJkqmVfRvMGPmM1x8fGAa2XhSA=="}, Content: "256 3 13 oJMRESz5E4gYzS/q6XDrvU1qMPYIjCWzJaOau8XNEZeqCYKD5ar0IRd8KqXXFJkqmVfRvMGPmM1x8fGAa2XhSA=="},
	{Type: "SSHFP", Name: "git.example.com", Data: dns.SSHFP{Algorithm: 4, Type: 2, Fingerprint: strings.Repeat("c4", 32)}, Content: "4 2 " + strings.Repeat("c4", 32)},
	{Type: "URI", Name: "_http._tcp.example.com", Priority: 10, Data: dns.URI{Weight: 1, Target: "https://example.com/start"}, Content: `1 "https://example.com/start"`},
	{Type: "NAPTR", Name: "tel.example.com", Data: dns.NAPTR{Order: 100, Preference: 10, Flags: "S", Service: "SIP+D2U", Replacement: "_sip._udp.example.com"}, Content: `100 10 "S" "SIP+D2U" "" _sip._udp.example.com`},
	{Type: "CERT", Name: "maya.example.com", Data: dns.CERT{Type: 1, KeyTag: 7, Algorithm: 8, Certificate: "MIIB"}, Content: "1 7 8 MIIB"},
	{Type: "LOC", Name: "example.com", Data: dns.LOC{LatDegrees: 37, LatMinutes: 46, LatSeconds: 29.744, LatDirection: "N", LongDegrees: 122, LongMinutes: 25, LongDirection: "W", Altitude: -2.5, Size: 1, PrecisionHorz: 10000, PrecisionVert: 10}, Content: "IN LOC 37 46 29.744 N 122 25 0 W -2.5m 1m 10000m 10m"},
}

// only is a server whose zone has r alone.
func only(t *testing.T, r dns.Record) *cftest.Server {
	t.Helper()
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	list, err := c.List(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range list {
		if err := c.Delete(t.Context(), cftest.ZoneID, old.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Create(t.Context(), cftest.ZoneID, r); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestData makes, reads and changes a record of each type with data.
func TestData(t *testing.T) {
	c := dns.NewClient(cftest.Demo().Session())
	for _, r := range samples {
		if !dns.Editable(r.Type) {
			t.Errorf("%s cannot be edited", r.Type)
		}
		made, err := c.Create(t.Context(), cftest.ZoneID, r)
		if err != nil || made.Data != r.Data || made.Content != r.Content || r.Type == "URI" && made.Priority != 10 {
			t.Errorf("Create = %+v, %v", made, err)
			continue
		}
		changed, err := c.Update(t.Context(), cftest.ZoneID, made.ID, func(r *dns.Record) error { r.Comment = "seen"; return nil })
		if err != nil || changed.Data != r.Data || changed.Comment != "seen" || changed.Priority != made.Priority {
			t.Errorf("Update = %+v, %v", changed, err)
		}
	}
	for _, typ := range dns.Types {
		plain := slices.Contains([]string{"A", "AAAA", "CNAME", "TXT", "MX", "NS", "PTR", "OPENPGPKEY"}, typ)
		if plain == slices.ContainsFunc(samples, func(r dns.Record) bool { return r.Type == typ }) {
			t.Errorf("%s has a sample: %v", typ, !plain)
		}
	}
	if _, err := c.Create(t.Context(), cftest.ZoneID, dns.Record{Type: "CAA", Name: "example.com", Content: `0 issue "pki.example"`}); err == nil || !strings.Contains(err.Error(), "flags is a required data field") {
		t.Errorf("a CAA record without data answers %v", err)
	}
}

// TestDataSent sends the data and leaves the content, which is Cloudflare's to write, out.
func TestDataSent(t *testing.T) {
	s := cftest.New()
	var sent map[string]any
	s.Handle("POST /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	if _, err := dns.NewClient(s.Session()).Create(t.Context(), cftest.ZoneID, samples[1]); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(sent)
	if want := `{"comment":"","data":{"port":5223,"priority":0,"target":"chat.example.com","weight":5},"name":"_xmpp._tcp.example.com","ttl":1,"type":"SRV"}`; err != nil || string(raw) != want {
		t.Errorf("sent %s, not %s", raw, want)
	}
}

// TestDataForm opens a record of each type at a phone's width: every field has a name and room, and saving keeps the data that nobody touched.
func TestDataForm(t *testing.T) {
	for _, want := range samples {
		t.Run(want.Type, func(t *testing.T) {
			s := only(t, want)
			app := start(t, s, 360)
			app.WaitFor("id:record >> role:button", 5*time.Second)
			app.Press("id:record >> role:button")
			app.WaitFor("id:record-form", 5*time.Second)
			app.Advance(time.Second)
			named(t, app.Find("id:record-form"), 360)
			if !app.Enabled("id:record-form-submit") {
				t.Fatal("the record cannot be saved as it is")
			}
			app.ScrollIntoView("id:record-comment")
			app.Type("id:record-comment", "seen")
			app.Press("id:record-form-submit")
			app.WaitForGone("id:record-form", 5*time.Second)
			if r := record(t, dns.NewClient(s.Session()), want.Type, want.Name); r.Data != want.Data || r.Comment != "seen" || r.Priority != want.Priority && want.Type != "SRV" {
				t.Errorf("the record is now %+v", r)
			}
		})
	}
}

// TestTallForm keeps the buttons of the longest form in a short window, and scrolls its fields.
func TestTallForm(t *testing.T) {
	loc := samples[len(samples)-1]
	for name, adapt := range map[string]ui.Adapt{"dialog": {}, "sheet": {Touch: ui.TouchOn, Compact: ui.CompactOn}} {
		t.Run(name, func(t *testing.T) {
			s := only(t, loc)
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				ui.SetAdapt(cx, adapt)
				return dns.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
			}, nsgotest.Size(360, 560), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			app.WaitFor("id:record >> role:button", 5*time.Second)
			app.Press("id:record >> role:button")
			app.WaitFor("id:record-form", 5*time.Second)
			app.Advance(time.Second)
			if f := app.Find("id:record-form-submit").WindowFrame(); f.Origin.Y < 0 || f.Origin.Y+f.Size.Height > 560 {
				t.Errorf("the button is at %+v", f)
			}
			app.ScrollIntoView("id:record-comment")
			app.Type("id:record-comment", "seen")
			app.Press("id:record-form-submit")
			app.WaitForGone("id:record-form", 5*time.Second)
		})
	}
}

// named checks that what is typed into or pressed in v has a name for a screen reader, one of its own, and stands within a window of width points, with room to type.
func named(t *testing.T, v *nsgotest.View, width core.Points) {
	t.Helper()
	seen := map[string]bool{}
	var walk func(v *nsgotest.View)
	walk = func(v *nsgotest.View) {
		if v.Kind == nsgotest.KindInput || v.Events.Has(nsgotest.EventPress) {
			name := v.Props.Label
			if name == "" || seen[name] {
				t.Errorf("%q is called %q", v.Props.TestID, name)
			}
			seen[name] = true
			if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width+0.5 || v.Kind == nsgotest.KindInput && f.Size.Width < 40 {
				t.Errorf("%q is at %+v", name, f)
			}
			return
		}
		for _, c := range v.Children {
			walk(c)
		}
	}
	walk(v)
}

// TestAddSRV fills in the fields of a type, which say what they take.
func TestAddSRV(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("id:add")
	app.Press("id:record-type")
	app.WaitFor("role:option SRV", 5*time.Second)
	app.Press("role:option SRV")
	app.WaitFor("id:record-port", 5*time.Second)
	if app.Exists("id:record-content") || app.Exists("id:record-proxied") {
		t.Error("an SRV record has a content or a proxy to set")
	}
	app.Type("id:record-name", "_minecraft._tcp.play")
	app.Type("id:record-target", "play.example.com")
	if app.Enabled("id:record-form-submit") {
		t.Error("a record without a port can be saved")
	}
	app.Type("id:record-port", "70000")
	app.WaitFor("text:From 0 to 65535", 5*time.Second)
	if app.Enabled("id:record-form-submit") {
		t.Error("a port of 70000 can be saved")
	}
	app.Clear("id:record-port")
	app.Type("id:record-port", "２５５６５")
	app.WaitForGone("text:From 0 to 65535", 5*time.Second)
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, dns.NewClient(s.Session()), "SRV", "_minecraft._tcp.play.example.com"); r.Data != (dns.SRV{Priority: 10, Port: 25565, Target: "play.example.com"}) {
		t.Errorf("the record is %+v", r)
	}
}

// TestRefusedData keeps the dialog and what it holds, with Cloudflare's reason.
func TestRefusedData(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:_sip._tcp", 5*time.Second)
	app.Press("text:_sip._tcp")
	app.Clear("id:record-target")
	app.Type("id:record-target", "192.0.2.1:5060")
	app.Press("id:record-form-submit")
	app.WaitFor("id:record-form-error", 5*time.Second)
	if got := app.Find("id:record-form-error").Text; !strings.Contains(got, "Target must be a hostname") {
		t.Errorf("the dialog says %q", got)
	}
	if got := app.Find("id:record-target").Text; got != "192.0.2.1:5060" {
		t.Errorf("the target is now %q", got)
	}
}

// TestDataStale refuses to put the fields of one version of a record over those of another.
func TestDataStale(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:_sip._tcp", 5*time.Second)
	app.Press("text:_sip._tcp")
	id := record(t, c, "SRV", "_sip._tcp.example.com").ID
	moved := dns.SRV{Priority: 10, Weight: 5, Port: 5061, Target: "sip.example.com"}
	if _, err := c.Update(t.Context(), cftest.ZoneID, id, func(r *dns.Record) error {
		if r.Data == nil {
			return errors.New("no data")
		}
		r.Data = moved
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app.Clear("id:record-target")
	app.Type("id:record-target", "sip2.example.com")
	app.Press("id:record-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	if r := record(t, c, "SRV", "_sip._tcp.example.com"); r.Data != moved {
		t.Errorf("the newer data was overwritten: %+v", r)
	}
}

// TestDigestPasted takes a fingerprint with the colons and spaces that tools print it with.
func TestDigestPasted(t *testing.T) {
	want := samples[slices.IndexFunc(samples, func(r dns.Record) bool { return r.Type == "SSHFP" })]
	s := only(t, want)
	app := start(t, s, 900)
	app.WaitFor("id:record >> role:button", 5*time.Second)
	app.Press("id:record >> role:button")
	app.Clear("id:record-fingerprint")
	app.Type("id:record-fingerprint", "ab:cd ef:01")
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, dns.NewClient(s.Session()), "SSHFP", want.Name); r.Data != (dns.SSHFP{Algorithm: 4, Type: 2, Fingerprint: "abcdef01"}) {
		t.Errorf("the record is %+v", r)
	}
}
