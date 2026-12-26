package dns_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

func ref[T any](v T) *T { return &v }

// TestBatch deletes and changes records at once, and none of them when Cloudflare refuses one.
func TestBatch(t *testing.T) {
	s := cftest.Demo()
	c, ctx := dns.NewClient(s.Session()), t.Context()
	www, staging, txt := record(t, c, "CNAME", "www.example.com"), record(t, c, "A", "staging.example.com"), record(t, c, "TXT", "example.com")
	if err := c.Batch(ctx, cftest.ZoneID, []string{txt.ID}, []dns.Change{{ID: www.ID, Proxied: ref(false), TTL: ref(300)}, {ID: staging.ID, Content: ref("not an address")}}); err == nil || !strings.Contains(err.Error(), "valid IPv4 address") {
		t.Fatalf("a refused batch answers %v", err)
	}
	if r := record(t, c, "CNAME", "www.example.com"); !r.Proxied {
		t.Fatalf("a refused batch changed %+v", r)
	}
	if err := c.Batch(ctx, cftest.ZoneID, []string{txt.ID}, []dns.Change{{ID: www.ID, Proxied: ref(false), TTL: ref(300)}, {ID: staging.ID, Content: ref("192.0.2.25")}}); err != nil {
		t.Fatal(err)
	}
	if r := record(t, c, "CNAME", "www.example.com"); r.Proxied || r.TTL != 300 || r.Content != www.Content {
		t.Errorf("www is now %+v", r)
	}
	if r := record(t, c, "A", "staging.example.com"); r.Content != "192.0.2.25" || len(r.Tags) != 2 {
		t.Errorf("staging is now %+v", r)
	}
	if list, err := c.List(ctx, cftest.ZoneID); err != nil || slices.ContainsFunc(list, func(r dns.Record) bool { return r.ID == txt.ID }) {
		t.Errorf("List = %+v, %v", list, err)
	}
	if err := c.Batch(ctx, cftest.ZoneID, []string{txt.ID}, nil); err == nil {
		t.Error("a record that is gone is deleted again")
	}
}

// TestTags keeps the tags and settings of a record through an edit that says nothing of them, sends them only when they change, and leaves alone a setting it does not know.
func TestTags(t *testing.T) {
	s := cftest.New()
	var sent map[string]json.RawMessage
	now := map[string]any{"id": "x", "type": "CNAME", "name": "www.example.com", "content": "example.com", "ttl": 1, "tags": []string{"b", "a:1"}, "settings": map[string]any{"flatten_cname": true, "future": 7}}
	s.Handle("GET /zones/{zone}/dns_records/{record}", func(*cftest.Request) cftest.Response { return cftest.Result(now) })
	s.Handle("PATCH /zones/{zone}/dns_records/{record}", func(r *cftest.Request) cftest.Response {
		sent = nil
		r.Decode(&sent)
		return cftest.Result(now)
	})
	c := dns.NewClient(s.Session())
	update := func(change func(*dns.Record)) dns.Record {
		t.Helper()
		r, err := c.Update(t.Context(), cftest.ZoneID, "x", func(r *dns.Record) error { change(r); return nil })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := update(func(r *dns.Record) { r.Tags = []string{"a:1", "b"} }); !slices.Equal(r.Tags, []string{"b", "a:1"}) || !r.Flatten || sent["tags"] != nil || sent["settings"] != nil {
		t.Errorf("the record is %+v, and %s was sent", r, sent)
	}
	update(func(r *dns.Record) { r.Tags, r.Flatten = nil, false })
	if string(sent["tags"]) != "[]" || string(sent["settings"]) != `{"flatten_cname":false,"future":7}` {
		t.Errorf("%s was sent", sent)
	}
	for _, null := range []string{`null`, `{"id":"x","type":"A","tags":null,"settings":null}`} {
		s.Handle("GET /zones/{zone}/dns_records/{record}", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(null)) })
		update(func(r *dns.Record) { r.IPv4Only = true })
		if string(sent["settings"]) != `{"ipv4_only":true}` {
			t.Errorf("%s: %s was sent", null, sent)
		}
	}
}

// TestEditTags keeps a tag that is typed and not entered, and shows what Cloudflare would not take.
func TestEditTags(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:docs >> nth=0", 5*time.Second)
	app.Press("id:record >> text:docs >> nth=0")
	if app.Exists("id:record-flatten") {
		t.Fatal("a proxied record is flattened by choice")
	}
	choose(app, "id:record-family", "role:option IPv6 only")
	app.Type("id:record-tags", "no spaces")
	if app.Enabled("id:record-form-submit") {
		t.Fatal("a tag with a space can be saved")
	}
	app.Key("Enter")
	app.WaitFor("text:/^Up to 20 tags/", 5*time.Second)
	app.Press("label:Remove no spaces")
	app.Type("id:record-tags", "team：docs")
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, c, "CNAME", "docs.example.com"); !slices.Equal(r.Tags, []string{"team:docs"}) || !r.IPv6Only || r.IPv4Only || r.Flatten {
		t.Fatalf("the record is %+v", r)
	}
	app.Type("id:search", "team:docs")
	app.WaitForGone("text:staging", 5*time.Second)
	app.WaitFor("id:record >> text:docs >> nth=0", 5*time.Second)
	app.Press("id:record >> text:docs >> nth=0")
	app.Press("id:record-proxied")
	app.Press("id:record-flatten")
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, c, "CNAME", "docs.example.com"); r.Proxied || !r.Flatten || !r.IPv6Only {
		t.Fatalf("the record is %+v", r)
	}
}

// TestFree offers what the free plan has.
func TestFree(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: other, ZoneName: "example.com", Free: true}
	}, nsgotest.Size(900, 700))
	app.WaitFor("id:empty", 5*time.Second)
	app.Press("id:add")
	choose(app, "id:record-type", "role:option CNAME")
	app.Type("id:record-name", "www")
	app.Type("id:record-content", "example.net")
	app.Press("id:record-proxied")
	if app.Exists("id:record-tags") || app.Exists("id:record-flatten") {
		t.Error("the free plan is offered tags or flattening")
	}
	app.Press("id:record-form-submit")
	app.WaitFor("text:example.net", 5*time.Second)
}

// check selects the record whose checkbox is called name.
func check(app *nsgotest.App, name string) { app.Press("label:Select " + name) }

func choose(app *nsgotest.App, list, option string) {
	app.Press(list)
	app.WaitFor(option, 5*time.Second)
	app.Press(option)
}

const (
	docsRow    = "CNAME docs.example.com, acme-docs.pages.dev"
	wwwRow     = "CNAME www.example.com, example.com"
	stagingRow = "A staging.example.com, 192.0.2.24"
)

// TestEditMany shows what becomes of each selected record before it is saved, and leaves the others alone.
func TestEditMany(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	for _, row := range []string{docsRow, wwwRow, stagingRow} {
		check(app, row)
	}
	app.WaitFor("text:3 selected", 5*time.Second)
	app.Press("id:edit-selected")
	app.WaitFor("text:Nothing changes", 5*time.Second)
	if app.Enabled("id:bulk-form-submit") || app.Exists("id:bulk-content") {
		t.Fatal("nothing can be saved, or records of two types get one content")
	}
	choose(app, "id:bulk-proxy", "role:option DNS only")
	app.WaitFor("text:2 records change", 5*time.Second)
	choose(app, "id:bulk-ttl", "role:option 300 seconds")
	app.WaitFor("text:3 records change", 5*time.Second)
	if n := len(app.Query("id:bulk-preview >> text:Proxied → DNS only")); n != 2 {
		t.Errorf("%d records are said to leave the proxy", n)
	}
	if n := len(app.Query("id:bulk-preview >> text:TTL Automatic → 300 seconds")); n != 3 {
		t.Errorf("%d records are said to get another TTL", n)
	}
	app.Press("id:bulk-form-submit")
	app.WaitForGone("id:bulk-form", 5*time.Second)
	app.WaitForGone("id:selected", 5*time.Second)
	for _, one := range [][2]string{{"CNAME", "docs.example.com"}, {"CNAME", "www.example.com"}, {"A", "staging.example.com"}} {
		if r := record(t, c, one[0], one[1]); r.Proxied || r.TTL != 300 {
			t.Errorf("%s is %+v", one, r)
		}
	}
	if r := record(t, c, "A", "example.com"); !r.Proxied || r.TTL != dns.Automatic {
		t.Errorf("the record nobody selected is %+v", r)
	}
	if n := posts(s, "/dns_records/batch"); n != 1 {
		t.Errorf("%d batches", n)
	}
}

// TestEditManyContent gives records of one type one content, and saves nothing when one was changed elsewhere until the user saw that.
func TestEditManyContent(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	check(app, docsRow)
	check(app, wwwRow)
	app.Press("id:edit-selected")
	app.Type("id:bulk-content", "elsewhere.example.net")
	app.WaitFor("text:acme-docs.pages.dev → elsewhere.example.net", 5*time.Second)
	if _, err := c.Update(t.Context(), cftest.ZoneID, record(t, c, "CNAME", "docs.example.com").ID, func(r *dns.Record) error { r.Content = "new-docs.pages.dev"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:bulk-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	if n := posts(s, "/dns_records/batch"); n != 0 {
		t.Fatalf("%d batches", n)
	}
	app.WaitFor("text:new-docs.pages.dev → elsewhere.example.net", 5*time.Second)
	app.Press("id:bulk-form-submit")
	app.WaitForGone("id:bulk-form", 5*time.Second)
	for _, name := range []string{"docs.example.com", "www.example.com"} {
		if r := record(t, c, "CNAME", name); r.Content != "elsewhere.example.net" || !r.Proxied {
			t.Errorf("%s is %+v", name, r)
		}
	}
}

// TestEditManyRefused says what Cloudflare said, and keeps the selection.
func TestEditManyRefused(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	check(app, stagingRow)
	app.Press("id:edit-selected")
	app.Type("id:bulk-content", "here")
	app.Press("id:bulk-form-submit")
	app.WaitFor("text:/valid IPv4 address/", 5*time.Second)
	app.Press("id:bulk-form-cancel")
	app.WaitFor("text:1 selected", 5*time.Second)
}

// TestDeleteMany names what goes, asks for the website's name, and passes over what somebody else deleted.
func TestDeleteMany(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	check(app, stagingRow)
	app.Press("id:select-all")
	app.WaitFor("text:12 selected", 5*time.Second)
	app.Press("id:select-all")
	app.WaitForGone("id:selected", 5*time.Second)
	check(app, stagingRow)
	app.Press("id:clear-selection")
	app.WaitForGone("id:selected", 5*time.Second)
	check(app, stagingRow)
	check(app, docsRow)
	if err := c.Delete(t.Context(), cftest.ZoneID, record(t, c, "CNAME", "docs.example.com").ID); err != nil {
		t.Fatal(err)
	}
	app.Press("id:delete-selected")
	app.WaitFor("text:Delete 2 records?", 5*time.Second)
	app.WaitFor("text:/(?s)CNAME docs.example.com\nA staging.example.com/", 5*time.Second)
	if app.Enabled("id:confirm-action") {
		t.Fatal("records go without the website's name")
	}
	app.Type("id:confirm-name", "example.com")
	app.Press("id:confirm-action")
	app.WaitForGone("text:staging", 5*time.Second)
	app.WaitForGone("id:selected", 5*time.Second)
	if list, err := c.List(t.Context(), cftest.ZoneID); err != nil || len(list) != 10 {
		t.Errorf("%d records are left, %v", len(list), err)
	}
}

// TestTooMany holds a selection that Cloudflare would not take at once.
func TestTooMany(t *testing.T) {
	s := cftest.New()
	all := make([]map[string]any, 201)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprint(i), "type": "A", "name": fmt.Sprintf("host-%03d.example.com", i), "content": "192.0.2.1", "ttl": 1}
	}
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: other, ZoneName: "example.com", Free: true}
	}, nsgotest.Size(900, 700))
	app.WaitFor("text:host-000", 5*time.Second)
	check(app, "A host-000.example.com, 192.0.2.1")
	app.Press("id:select-all")
	app.WaitFor("text:/up to 200 records/", 5*time.Second)
	if app.Enabled("id:edit-selected") || app.Enabled("id:delete-selected") {
		t.Error("201 records can be changed at once")
	}
	check(app, "A host-000.example.com, 192.0.2.1")
	app.WaitForGone("id:too-many", 5*time.Second)
	if !app.Enabled("id:edit-selected") {
		t.Error("200 records cannot be changed at once")
	}
}

// TestPhoneSelection has the selection's bar, its dialog and the import's within a phone's width, in both languages, every control with a name of its own.
func TestPhoneSelection(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-CN"} {
		s := cftest.Demo()
		app := nsgotest.Start(t, func(*core.Scope) core.Node {
			return dns.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
		}, nsgotest.Size(360, 700), nsgotest.Locale(locale))
		app.WaitFor("text:staging", 5*time.Second)
		for i := range app.Query("id:select") {
			app.Press(fmt.Sprintf("id:select >> nth=%d", i))
		}
		app.WaitFor("id:edit-selected", 5*time.Second)
		named(t, app.Find("id:dns"), 360)
		app.Press("id:edit-selected")
		app.WaitFor("id:bulk-form", 5*time.Second)
		choose(app, "id:bulk-proxy", "role:option >> nth=2")
		app.WaitFor("id:bulk-preview", 5*time.Second)
		named(t, app.Find("id:bulk-form"), 360)
	}
}

// pick hands over a zone file of one A record to the import.
func pick(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "zone.txt")
	if err := os.WriteFile(file, []byte(name+".\t1\tIN\tA\t192.0.2.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "zone.txt", Path: file}} }
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:More")
	app.Press("id:import")
	app.WaitFor("id:import-form >> text:zone.txt", 5*time.Second)
}

// TestImportProxied sends whether the file's records are proxied, and keeps the dialog when Cloudflare refuses the file.
func TestImportProxied(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	pick(t, app, "plain.example.com")
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", 5*time.Second)
	pick(t, app, "behind.example.com")
	app.Press("id:import-proxied")
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", 5*time.Second)
	if record(t, c, "A", "plain.example.com").Proxied || !record(t, c, "A", "behind.example.com").Proxied {
		t.Error("the import does not proxy what it is told to")
	}
	s.Handle("POST /zones/{zone}/dns_records/import", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 9100, "Error parsing the zone file.")
	})
	pick(t, app, "bad.example.com")
	if app.Find("id:import-proxied").Props.Checked {
		t.Error("the last import's choice stays")
	}
	app.Press("id:import-form-submit")
	app.WaitFor("text:Error parsing the zone file.", 5*time.Second)
}

// TestReturnToSelection comes back to selected records after a while: they are read again once nothing is selected any more.
func TestReturnToSelection(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 1000)
	app.WaitFor("label:Select "+stagingRow, 5*time.Second)
	check(app, stagingRow)
	app.WaitFor("text:1 selected", 5*time.Second)
	reads := func() (n int) {
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "GET ") && strings.Contains(r, "/dns_records") {
				n++
			}
		}
		return n
	}
	before := reads()
	for _, l := range []core.Lifecycle{core.LifecycleBackground, core.LifecycleActive} {
		app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Lifecycle: l})
		app.Advance(10 * time.Minute)
	}
	if n := reads(); n != before || !app.Exists("text:1 selected") {
		t.Errorf("%d requests under a selection", n-before)
	}
	app.Press("id:clear-selection")
	app.WaitUntil(5*time.Second, func() bool { return reads() > before })
}
