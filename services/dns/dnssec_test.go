package dns_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

// other is a zone of the demo that never had DNSSEC on.
const other = "00000000000000000000000000000001"

// dnssecPage opens the page of a zone whose DNSSEC is on or was never.
func dnssecPage(t *testing.T, s *cftest.Server, width core.Points, on bool) *nsgotest.App {
	t.Helper()
	id := other
	if on {
		id = cftest.ZoneID
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: id, ZoneName: "example.com"}
	}, nsgotest.Size(width, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("label:More", 5*time.Second)
	app.Press("label:More")
	app.Press("id:open-dnssec")
	app.WaitFor("id:dnssec-switch", 5*time.Second)
	app.Advance(time.Second)
	return app
}

func TestDNSSECClient(t *testing.T) {
	c := dns.NewClient(cftest.Demo().Session())
	d, err := c.DNSSEC(t.Context(), cftest.ZoneID)
	if err != nil || d.Status != dns.DNSSECActive || d.KeyTag != 16953 || d.Algorithm != "13" || d.DigestType != "2" || d.Flags != 257 || !strings.HasSuffix(d.DS, " IN DS 16953 13 2 "+d.Digest) || d.PublicKey == "" {
		t.Fatalf("DNSSEC = %+v, %v", d, err)
	}
	for _, step := range []struct {
		zone string
		on   bool
		want string
	}{{cftest.ZoneID, false, dns.DNSSECLeaving}, {cftest.ZoneID, true, dns.DNSSECActive}, {other, true, dns.DNSSECPending}, {other, false, dns.DNSSECDisabled}} {
		if d, err := c.SetDNSSEC(t.Context(), step.zone, step.on); err != nil || d.Status != step.want {
			t.Errorf("SetDNSSEC(%s, %v) = %+v, %v; want %s", step.zone, step.on, d, err, step.want)
		}
	}
	if d, err := c.DNSSEC(t.Context(), strings.Repeat("9", 32)); err != nil || d != (dns.DNSSEC{Status: dns.DNSSECDisabled}) {
		t.Errorf("a zone that never had it on answers %+v, %v", d, err)
	}
}

// TestDNSSECOn turns it on and copies what the registrar asks for: the numbers without the names beside them.
func TestDNSSECOn(t *testing.T) {
	app := dnssecPage(t, cftest.Demo(), 900, false)
	if app.Exists("id:ds") {
		t.Error("there is a DS record before DNSSEC is on")
	}
	app.Press("id:dnssec-switch")
	app.WaitFor("id:ds", 5*time.Second)
	app.WaitFor("id:dnssec-state >> text:Pending", 5*time.Second)
	app.WaitFor("text:/Add the DS record/", 5*time.Second)
	for name, want := range map[string]string{"Copy Whole record": "example.com. 3600 IN DS 16953 13 2 48E939042E82C22542CB377B580DFDC52A361CEFDC72E7F9107E2B6BD9306A45", "Copy Key tag": "16953", "Copy Algorithm": "13", "Copy Digest type": "2",
		"Copy Digest": "48E939042E82C22542CB377B580DFDC52A361CEFDC72E7F9107E2B6BD9306A45", "Copy Flags": "257"} {
		button := "label:/^" + name + "$/"
		app.ScrollIntoView(button)
		app.Press(button)
		if app.Clipboard != want {
			t.Errorf("%s copies %q, not %q", name, app.Clipboard, want)
		}
	}
}

// TestDNSSECOff says what comes first, and changes nothing when the user says no.
func TestDNSSECOff(t *testing.T) {
	s := cftest.Demo()
	app := dnssecPage(t, s, 900, true)
	changes := func() int {
		return len(slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.HasPrefix(r, "PATCH ") }))
	}
	app.Press("id:dnssec-switch")
	app.WaitFor("text:/First remove the DS record at the domain's registrar/", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", 5*time.Second)
	if n := changes(); n != 0 {
		t.Fatalf("%d changes after no", n)
	}
	app.Press("id:dnssec-switch")
	app.Press("id:confirm-action")
	app.WaitFor("text:Turning off", 5*time.Second)
	app.WaitFor("text:/The registrar still has the DS record/", 5*time.Second)
	if !app.Exists("id:ds") {
		t.Error("the record to remove is gone from the page")
	}
	if n := changes(); n != 1 {
		t.Errorf("%d changes", n)
	}
}

// TestDNSSECFails says why the state does not load, and why a change does not happen.
func TestDNSSECFails(t *testing.T) {
	refused := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s := cftest.Demo()
	s.Handle("PATCH /zones/{zone}/dnssec", refused)
	app := dnssecPage(t, s, 900, false)
	app.Press("id:dnssec-switch")
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	if app.Exists("id:ds") || !app.Enabled("id:dnssec-switch") {
		t.Error("the page changed")
	}
	s.Handle("GET /zones/{zone}/dnssec", refused)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:failure", 5*time.Second)
}

// TestDNSSECPhone fits a phone, and names what can be pressed.
func TestDNSSECPhone(t *testing.T) {
	app := dnssecPage(t, cftest.Demo(), 360, true)
	named(t, app.Find("id:dnssec"), 360)
	if d := app.Find("text:/IN DS/").WindowFrame(); d.Origin.X+d.Size.Width > 360 || d.Size.Height < 30 {
		t.Errorf("the DS record is at %+v", d)
	}
	app.Back()
	app.WaitFor("id:record", 5*time.Second)
}
