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
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// scanPage opens the scan of a zone without records, right away as after the zone was added.
func scanPage(t *testing.T, s interface{ Session() *session.Session }, width core.Points) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: other, ZoneName: "example.com", Scan: true}
	}, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// pass lets the time between the looks at a scan go by until done.
func pass(t *testing.T, app *nsgotest.App, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the scan does not come to this")
		}
		app.Advance(time.Second)
	}
}

func shows(app *nsgotest.App, selector string) func() bool {
	return func() bool { return app.Exists(selector) }
}

// ended reports whether the page no longer asks for what the scan finds.
func ended(app *nsgotest.App) func() bool {
	return func() bool { return !app.Exists("id:scan-again >> role:progressbar") }
}

func posts(s *cftest.Server, to string) int {
	return len(slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.HasPrefix(r, "POST ") || !strings.HasSuffix(r, to) }))
}

func TestScanClient(t *testing.T) {
	c, ctx := dns.NewClient(cftest.Demo().Session()), t.Context()
	if list, err := c.Found(ctx, other); err != nil || len(list) != 0 {
		t.Fatalf("Found before a scan = %+v, %v", list, err)
	}
	if err := c.Scan(ctx, other); err != nil {
		t.Fatal(err)
	}
	var found []dns.Record
	for range 3 {
		var err error
		if found, err = c.Found(ctx, other); err != nil {
			t.Fatal(err)
		}
	}
	at := func(typ string) dns.Record {
		return found[slices.IndexFunc(found, func(r dns.Record) bool { return r.Type == typ })]
	}
	if len(found) != 6 || at("MX").Priority != 10 {
		t.Fatalf("Found = %+v", found)
	}
	web := at("CNAME")
	web.Proxied, web.Comment = false, "moved"
	added, err := c.Review(ctx, other, []dns.Record{web, at("MX")}, []string{at("TXT").ID})
	if err != nil || len(added) != 2 || added[0].ID == "" || added[0].Priority != 10 || added[1].Proxied || added[1].Comment != "moved" {
		t.Fatalf("Review = %+v, %v", added, err)
	}
	if list, err := c.List(ctx, other); err != nil || len(list) != 2 {
		t.Errorf("List = %+v, %v", list, err)
	}
	if list, err := c.Found(ctx, other); err != nil || len(list) != 3 {
		t.Errorf("Found after Review = %+v, %v", list, err)
	}
	if _, err := c.Review(ctx, other, []dns.Record{{Type: "A", Name: web.Name, Content: "192.0.2.1"}}, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("an address beside an alias answers %v", err)
	}
}

// TestReviewOnce does not send records again whose answer was lost: they may be there.
func TestReviewOnce(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /zones/{zone}/dns_records/scan/review", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadGateway, 1, "no")
	})
	if _, err := dns.NewClient(s.Session()).Review(t.Context(), other, []dns.Record{{Type: "A", Name: "example.com", Content: "192.0.2.1"}}, nil); err == nil || posts(s, "/review") != 1 {
		t.Errorf("sent %d times, %v", posts(s, "/review"), err)
	}
}

// TestScan adds some of what the scan finds, and discards the rest.
func TestScan(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: other, ZoneName: "example.com"}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:scan-empty", 5*time.Second)
	app.Press("id:scan-empty")
	app.WaitFor("id:scanning", 5*time.Second)
	pass(t, app, shows(app, "text:2 selected"))
	app.Press("label:/^Select A example.com, /")
	app.WaitFor("text:1 selected", 5*time.Second)
	// What comes later comes checked, and leaves the others as they are.
	pass(t, app, shows(app, "text:5 selected"))
	app.Press("id:scan-add")
	app.WaitFor("text:5 records added", 5*time.Second)
	app.WaitFor("text:0 selected", 5*time.Second)
	if app.Enabled("id:scan-add") || app.Enabled("id:scan-discard") {
		t.Error("nothing can be added or discarded")
	}
	app.Press("id:select-all")
	app.Press("id:scan-discard")
	app.WaitFor("text:Discard 1 record?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:select-all", 5*time.Second)
	pass(t, app, shows(app, "id:scan-none"))
	if n := posts(s, "/trigger"); n != 1 {
		t.Errorf("%d scans", n)
	}
	list, err := dns.NewClient(s.Session()).List(t.Context(), other)
	if err != nil || len(list) != 5 || slices.ContainsFunc(list, func(r dns.Record) bool { return r.Content == "198.51.100.7" }) {
		t.Errorf("the records are %+v, %v", list, err)
	}
	app.Press("id:scan-again")
	pass(t, app, shows(app, "id:selected"))
	if n := posts(s, "/trigger"); n != 2 {
		t.Errorf("%d scans", n)
	}
}

// TestScanAll goes back to the zone's records once all that was found is among them.
func TestScanAll(t *testing.T) {
	s := cftest.Demo()
	app := scanPage(t, s, 900)
	pass(t, app, shows(app, "text:6 selected"))
	pass(t, app, ended(app))
	// By name _dmarc comes first, but it was found last.
	if last := app.Find("id:found >> text:_dmarc").Frame.Origin.Y; last < app.Find("id:found >> text:www").Frame.Origin.Y {
		t.Error("a record found later is above those that were there")
	}
	app.Press("id:scan-add")
	app.WaitForGone("id:scan", 5*time.Second)
	app.WaitFor("id:record >> text:_dmarc", 5*time.Second)
}

// TestScanEarlier shows what an earlier scan found and goes on finding instead of another scan, without what the zone has already.
func TestScanEarlier(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	if err := c.Scan(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	for _, r := range []dns.Record{{Type: "A", Name: "example.com", Content: "198.51.100.7"}, {Type: "TXT", Name: "example.com", Content: `"v=spf1 mx -all"`}} {
		if _, err := c.Create(t.Context(), other, r); err != nil {
			t.Fatal(err)
		}
	}
	app := scanPage(t, s, 900)
	app.WaitFor("text:1 selected", 5*time.Second)
	pass(t, app, ended(app))
	if !app.Exists("text:4 selected") {
		t.Errorf("the page has %q", app.Find("id:selected").Text)
	}
	if app.Exists("id:found >> text:198.51.100.7") || app.Exists("id:found >> text:/spf1/") {
		t.Error("a record that the zone has can be added")
	}
	if n := posts(s, "/trigger"); n != 1 {
		t.Errorf("%d scans", n)
	}
}

// TestScanAgain leaves unchecked what the user unchecked, though another scan gives it another ID.
func TestScanAgain(t *testing.T) {
	s := cftest.Demo()
	app := scanPage(t, s, 900)
	pass(t, app, shows(app, "text:6 selected"))
	pass(t, app, ended(app))
	app.Press("label:/^Select A example.com, /")
	app.WaitFor("text:5 selected", 5*time.Second)
	app.Press("id:scan-again")
	pass(t, app, func() bool { return posts(s, "/trigger") == 2 && ended(app)() })
	if !app.Exists("text:5 selected") {
		t.Errorf("the page has %q", app.Find("id:selected").Text)
	}
}

// TestDiscardLate does not bring back what was discarded with an answer from before that.
func TestDiscardLate(t *testing.T) {
	s := late.New(cftest.Demo())
	app := scanPage(t, s, 900)
	asked := func() int {
		return len(slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.HasPrefix(r, "GET ") || !strings.HasSuffix(r, "/scan/review") }))
	}
	// One before the scan and fifteen after it: the last has none behind it to put it right.
	pass(t, app, func() bool { return asked() == 15 && app.Exists("text:6 selected") })
	last := s.Hold(http.MethodGet, "/scan/review")
	pass(t, app, func() bool { return asked() == 16 })
	last.Given()
	app.Press("id:scan-discard")
	app.Press("id:confirm-action")
	app.WaitForGone("id:selected", 5*time.Second)
	last.Arrive()
	app.WaitFor("id:scan-none", 5*time.Second)
}

// TestScanLeft leaves the page before the answer to what it adds has come: the zone's list has the records.
func TestScanLeft(t *testing.T) {
	s := late.New(cftest.Demo())
	app := scanPage(t, s, 900)
	pass(t, app, shows(app, "text:6 selected"))
	added := s.Hold(http.MethodPost, "/scan/review")
	app.Press("id:scan-add")
	added.Given()
	app.Back()
	app.WaitForGone("id:scan", 5*time.Second)
	app.WaitFor("id:record >> text:_dmarc", 5*time.Second)
}

// TestScanFails says why there is no scan, and why records are not added, which stay there to try again.
func TestScanFails(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /zones/{zone}/dns_records/scan/trigger", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := scanPage(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /zones/{zone}/dns_records/scan/review", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"id": "x", "type": "A", "name": "example.com", "content": "198.51.100.7", "ttl": 1}})
	})
	s.Handle("POST /zones/{zone}/dns_records/scan/review", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 81053, "An A, AAAA, or CNAME record with that host already exists.")
	})
	app.Press("id:retry")
	pass(t, app, shows(app, "id:selected"))
	app.Press("id:scan-add")
	app.WaitFor("text:/record with that host already exists/", 5*time.Second)
	if !app.Exists("text:1 selected") {
		t.Error("the refused record is gone")
	}
}

// TestScanPhone fits a phone, and names what can be pressed.
func TestScanPhone(t *testing.T) {
	app := scanPage(t, cftest.Demo(), 360)
	pass(t, app, shows(app, "text:6 selected"))
	named(t, app.Find("id:scan"), 360)
}
