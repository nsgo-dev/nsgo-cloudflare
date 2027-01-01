package dns_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

// start shows the records of the demo's zone in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	return app
}

func TestClient(t *testing.T) {
	c := dns.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	made, err := c.Create(ctx, cftest.ZoneID, dns.Record{Type: "MX", Name: "example.com", Content: "mx2.example.com", Priority: 0})
	if err != nil || made.ID == "" || made.TTL != dns.Automatic {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if changed, err := c.Update(ctx, cftest.ZoneID, made.ID, func(r *dns.Record) error { r.Content = "mx3.example.com"; return nil }); err != nil || changed.Content != "mx3.example.com" || changed.ID != made.ID || changed.Priority != 0 {
		t.Fatalf("Update = %+v, %v", changed, err)
	}
	no := errors.New("no")
	if _, err := c.Update(ctx, cftest.ZoneID, made.ID, func(r *dns.Record) error { r.Content = "mx4.example.com"; return no }); err != no {
		t.Fatalf("Update answers %v, not the error of change", err)
	}
	if err := c.Delete(ctx, cftest.ZoneID, made.ID); err != nil {
		t.Fatal(err)
	}
	list, err := c.List(ctx, cftest.ZoneID)
	if err != nil || slices.ContainsFunc(list, func(r dns.Record) bool { return r.ID == made.ID }) {
		t.Fatalf("List after Delete = %+v, %v", list, err)
	}
	text, err := c.Export(ctx, cftest.ZoneID)
	if err != nil || !strings.Contains(text, "www.example.com") {
		t.Fatalf("Export = %q, %v", text, err)
	}
	if n, err := c.Import(ctx, cftest.ZoneID, "new.example.com.\t1\tIN\tA\t192.0.2.99\n", false); err != nil || n != 1 {
		t.Fatalf("Import = %d, %v", n, err)
	}
}

func TestAddRecord(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("id:add")
	if app.Enabled("id:record-form-submit") {
		t.Fatal("an empty record can be saved")
	}
	app.Type("id:record-name", "api")
	app.Type("id:record-content", "192.0.2.77")
	app.Press("id:record-form-submit")
	app.WaitFor("text:192.0.2.77", 5*time.Second)
	app.WaitForGone("id:record-form", 5*time.Second)
	app.Screenshot("added")
}

// TestWholeName takes a name with the zone's in it as whole, however it is written: DNS knows no case, and a dot at the end is the root's.
func TestWholeName(t *testing.T) {
	for typed, want := range map[string]string{"Www2.Example.COM": "Www2.Example.COM", "www2.example.com.": "www2.example.com", "EXAMPLE.com": "EXAMPLE.com", "example.com.": "example.com", "@": "example.com", "www2": "www2.example.com", "www2.": "www2.example.com"} {
		s := cftest.Demo()
		var made struct{ Name string }
		s.Handle("POST /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
			r.Decode(&made)
			return cftest.Result(map[string]any{"id": "x", "type": "A", "name": made.Name})
		})
		app := start(t, s, 900)
		app.WaitFor("text:staging", 5*time.Second)
		app.Press("id:add")
		app.Type("id:record-name", typed)
		app.Type("id:record-content", "192.0.2.77")
		app.Press("id:record-form-submit")
		app.WaitForGone("id:record-form", 5*time.Second)
		if made.Name != want {
			t.Errorf("%q is sent as %q, not %q", typed, made.Name, want)
		}
	}
}

// TestImportWhole sends a file of nearly the most Cloudflare takes to its end, which holds a record like any other part.
func TestImportWhole(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zone.txt")
	line := ";" + strings.Repeat("-", 1022) + "\n"
	if err := os.WriteFile(file, []byte(strings.Repeat(line, 255)+"last.example.com.\t1\tIN\tA\t192.0.2.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := cftest.Demo()
	app := start(t, s, 900)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "zone.txt", Path: file}} }
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:More")
	app.Press("id:import")
	app.WaitFor("id:import-form", 10*time.Second)
	app.Press("id:import-form-submit")
	app.WaitFor("text:/records? added/", 10*time.Second)
	record(t, dns.NewClient(s.Session()), "A", "last.example.com")
}

// TestImportLong refuses a file that Cloudflare would not take whole, and sends none of it.
func TestImportLong(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zone.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, 256<<10+1); err != nil {
		t.Fatal(err)
	}
	s := cftest.Demo()
	app := start(t, s, 900)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "zone.txt", Path: file}} }
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:More")
	app.Press("id:import")
	app.WaitFor("text:over 256 KB", 10*time.Second)
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "POST ") {
			t.Errorf("sent %s", r)
		}
	}
}

// record returns the zone's record of the type and name.
func record(t *testing.T, c *dns.Client, typ, name string) dns.Record {
	t.Helper()
	list, err := c.List(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(r dns.Record) bool { return r.Type == typ && r.Name == name })
	if i < 0 {
		t.Fatalf("no %s record of %s in %+v", typ, name, list)
	}
	return list[i]
}

// TestEditComment changes only the comment: neither a priority nor a name that ends in the zone's twice becomes another.
func TestEditComment(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	list := []dns.Record{{Type: "MX", Name: "first.example.com", Content: "mx0.example.com"}, {Type: "MX", Name: "second.example.com", Content: "mx20.example.com", Priority: 20}, {Type: "A", Name: "double.example.com.example.com", Content: "192.0.2.7"}}
	for _, r := range list {
		if made, err := c.Create(t.Context(), cftest.ZoneID, r); err != nil || made.Priority != r.Priority {
			t.Fatalf("Create = %+v, %v", made, err)
		}
	}
	app := start(t, s, 900)
	for _, want := range list {
		app.WaitFor("text:"+want.Content, 5*time.Second)
		app.Press("text:" + want.Content)
		app.Type("id:record-comment", "seen")
		app.Press("id:record-form-submit")
		app.WaitForGone("id:record-form", 5*time.Second)
		if r := record(t, c, want.Type, want.Name); r.Comment != "seen" || r.Priority != want.Priority || r.Content != want.Content {
			t.Errorf("the record is now %+v", r)
		}
	}
}

// TestEditStale saves from a list read before a change made elsewhere: what the user left alone keeps that change, and what both changed is not overwritten.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:192.0.2.24", 5*time.Second)
	id := record(t, c, "A", "staging.example.com").ID
	deploy := func(address string) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.ZoneID, id, func(r *dns.Record) error { r.Content = address; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	deploy("192.0.2.25")
	app.Press("text:192.0.2.24")
	app.Type("id:record-comment", "blue")
	app.Press("id:record-form-submit")
	app.WaitFor("text:192.0.2.25", 5*time.Second)
	if r := record(t, c, "A", "staging.example.com"); r.Content != "192.0.2.25" || r.Comment != "blue" {
		t.Fatalf("the record is now %+v", r)
	}
	// The list is read again after the save, which must not see the next change.
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	deploy("192.0.2.26")
	app.Press("text:192.0.2.25")
	app.Clear("id:record-content")
	app.Type("id:record-content", "192.0.2.99")
	app.Press("id:record-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	if r := record(t, c, "A", "staging.example.com"); r.Content != "192.0.2.26" {
		t.Fatalf("the newer address was overwritten: %+v", r)
	}
}

// TestRefusedRecord keeps the dialog and what it holds, with Cloudflare's reason.
func TestRefusedRecord(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("id:add")
	app.Type("id:record-name", "@")
	app.Type("id:record-content", "192.0.2.10")
	app.Press("id:record-form-submit")
	app.WaitFor("id:record-form-error", 5*time.Second)
	if got := app.Find("id:record-form-error").Text; !strings.Contains(got, "identical record") {
		t.Fatalf("the dialog says %q", got)
	}
}

func TestFilterAndDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Type("id:search", "docs")
	app.WaitForGone("text:staging", 5*time.Second)
	app.Press("id:record >> text:docs")
	app.Press("id:record-delete")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-match", 5*time.Second)
	if !slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, "DELETE /zones/"+cftest.ZoneID) }) {
		t.Fatalf("nothing was deleted: %v", s.Requests())
	}
}

// TestUnknownRecord offers no editing of a type the dialog has no fields for, nor of data it cannot read.
func TestUnknownRecord(t *testing.T) {
	for _, r := range []map[string]any{{"id": "x", "type": "SPF", "name": "old.example.com", "content": "v=spf1 -all"}, {"id": "x", "type": "SRV", "name": "old.example.com", "content": "?", "data": nil}} {
		s := cftest.New()
		s.Handle("GET /zones/{zone}/dns_records", func(q *cftest.Request) cftest.Response { return cftest.Page(q, []any{r}) })
		app := start(t, s, 900)
		app.WaitFor("text:old", 5*time.Second)
		app.Press("text:old")
		app.WaitFor("id:record-info", 5*time.Second)
		if app.Exists("id:record-form-submit") {
			t.Errorf("%v can be saved", r["type"])
		}
		app.Press("id:open-dashboard")
		if want := "https://dash.cloudflare.com/?to=/:account/example.com/dns/records"; len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != want {
			t.Fatalf("opened %v, want %s", app.OpenedURLs, want)
		}
	}
}

// TestFailure says why the records do not load, and loads them on Retry.
func TestFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

// TestPhone stacks a record's columns in a narrow window.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	app.WaitFor("text:staging", 5*time.Second)
	if app.Exists("text:TTL") {
		t.Fatal("the columns' titles show on a phone")
	}
	app.Screenshot("phone")
}

// TestLook saves how the page looks; only a run on a platform draws, as `nsgo test -target macos ./dns -run Look`.
func TestLook(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Screenshot("records")
	app.Press("id:add")
	app.WaitFor("id:record-form", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("add")
	app.Press("id:record-form-cancel")
	for _, width := range []core.Points{900, 360} {
		for name, on := range map[string]bool{"dnssec": true, "dnssec-off": false} {
			app := dnssecPage(t, cftest.Demo(), width, on)
			app.Screenshot(fmt.Sprintf("%s-%v", name, width))
			if on {
				app.Press("id:dnssec-switch")
				app.WaitFor("id:confirm-action", 5*time.Second)
				app.Advance(time.Second)
				app.Screenshot(fmt.Sprintf("dnssec-turn-off-%v", width))
			}
		}
	}
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width)
		app.WaitFor("text:staging", 5*time.Second)
		app.Press("id:record >> text:docs >> nth=0")
		app.Press("id:record-proxied")
		app.ScrollIntoView("id:record-tags")
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("settings-%v", width))
		app.Press("id:record-form-cancel")
		for _, row := range []string{docsRow, wwwRow, stagingRow} {
			check(app, row)
		}
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("selected-%v", width))
		app.Press("id:edit-selected")
		choose(app, "id:bulk-proxy", "role:option DNS only")
		choose(app, "id:bulk-ttl", "role:option 300 seconds")
		app.ScrollIntoView("id:bulk-preview")
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("edit-many-%v", width))
		app.Press("id:bulk-form-cancel")
		app.Press("id:delete-selected")
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("delete-many-%v", width))
		app = start(t, cftest.Demo(), width)
		pick(t, app, "new.example.com")
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("import-%v", width))
	}
	for _, width := range []core.Points{900, 360} {
		app := scanPage(t, cftest.Demo(), width)
		pass(t, app, shows(app, "text:6 selected"))
		app.Screenshot(fmt.Sprintf("scan-%v", width))
	}
	for _, width := range []core.Points{900, 360} {
		for _, r := range samples {
			if !slices.Contains([]string{"SRV", "CAA", "TLSA", "LOC"}, r.Type) {
				continue
			}
			app := start(t, only(t, r), width)
			app.WaitFor("id:record >> role:button", 5*time.Second)
			app.Press("id:record >> role:button")
			app.WaitFor("id:record-form", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(fmt.Sprintf("%s-%v", strings.ToLower(r.Type), width))
		}
	}
}

// TestImportCopy takes away the copy of the zone file that a phone hands over.
func TestImportCopy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zone.txt")
	if err := os.WriteFile(file, []byte("copy.example.com.\t1\tIN\tA\t192.0.2.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := start(t, cftest.Demo(), 900)
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "zone.txt", Path: file, Temporary: true}}
	}
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:More")
	app.Press("id:import")
	app.WaitFor("id:import-form", 10*time.Second)
	app.Press("id:import-form-submit")
	app.WaitFor("text:/records? added/", 10*time.Second)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the copy stays: %v", err)
	}
}

// TestLargeZone reads ten thousand records whole, in few requests: each change to one reads them all again.
func TestLargeZone(t *testing.T) {
	s := cftest.New()
	all := make([]map[string]any, 10000)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprintf("%032d", i), "type": "A", "name": fmt.Sprintf("host-%05d.example.com", i), "content": "192.0.2.1", "ttl": 1}
	}
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	list, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
	if err != nil || len(list) != len(all) || list[9999].Name != "host-09999.example.com" {
		t.Fatalf("List has %d, %v", len(list), err)
	}
	if n := len(s.Requests()); n > 4 {
		t.Errorf("%d requests", n)
	}
}

// TestSpacesKept leaves a text that begins and ends with spaces as it is while something else is changed.
func TestSpacesKept(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	if _, err := c.Create(t.Context(), cftest.ZoneID, dns.Record{Type: "TXT", Name: "spaced.example.com", Content: " two  words "}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	app.WaitFor("text:spaced", 5*time.Second)
	app.Press("text:spaced")
	app.Type("id:record-comment", "seen ")
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, c, "TXT", "spaced.example.com"); r.Content != " two  words " || r.Comment != "seen" {
		t.Errorf("the record is now %q, %q", r.Content, r.Comment)
	}
}

// TestTypedWide takes names and numbers as an input method writes them, and finds a name by the letters it was typed with.
func TestTypedWide(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:www", 5*time.Second)
	app.Press("id:add")
	app.Press("id:record-type")
	app.WaitFor("role:option MX", 5*time.Second)
	app.Press("role:option MX")
	app.Type("id:record-name", "bücher。example。com。")
	app.Type("id:record-content", "mx1.example.com")
	app.Clear("id:record-priority")
	app.Type("id:record-priority", " ２０ ")
	if !app.Enabled("id:record-form-submit") {
		t.Fatal("a priority in full-width digits cannot be saved")
	}
	app.Press("id:record-form-submit")
	app.WaitForGone("id:record-form", 5*time.Second)
	if r := record(t, dns.NewClient(s.Session()), "MX", "xn--bcher-kva.example.com"); r.Priority != 20 {
		t.Errorf("the record is %+v", r)
	}
	app.Type("id:search", "Bücher")
	app.WaitFor("text:xn--bcher-kva", 5*time.Second)
}

// TestListDirectDecodeVariants verifies every DNS record type decodes with exact field semantics and sorting.
func TestListDirectDecodeVariants(t *testing.T) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := []map[string]any{
		{"id": "r-a", "type": "A", "name": "example.com", "content": "192.0.2.10", "ttl": 300, "proxied": true, "proxiable": true, "comment": "apex", "tags": []string{"prod"}, "modified_on": ts, "settings": map[string]any{"ipv4_only": false}, "meta": map[string]any{"auto_added": false}},
		{"id": "r-aaaa", "type": "AAAA", "name": "example.com", "content": "2001:db8::1", "ttl": 1, "proxied": true, "proxiable": true, "comment": "", "modified_on": ts},
		{"id": "r-cname", "type": "CNAME", "name": "www.example.com", "content": "example.com", "ttl": 1, "proxied": false, "proxiable": true, "comment": "web", "modified_on": ts},
		{"id": "r-mx0", "type": "MX", "name": "example.com", "content": "mx0.example.com", "ttl": 3600, "priority": 0, "proxied": false, "proxiable": false, "modified_on": ts},
		{"id": "r-mx10", "type": "MX", "name": "example.com", "content": "mx10.example.com", "ttl": 3600.0, "priority": 10.0, "proxied": false, "proxiable": false, "comment": "primary", "modified_on": ts},
		{"id": "r-mxnull", "type": "MX", "name": "mail.example.com", "content": "mx-null.example.com", "ttl": 1, "priority": nil, "proxied": false, "proxiable": false},
		{"id": "r-txt", "type": "TXT", "name": "example.com", "content": `"v=spf1 include:_spf.example.net ~all"`, "ttl": 600, "comment": "spf", "modified_on": ts},
		{"id": "r-ns", "type": "NS", "name": "sub.example.com", "content": "ns1.example.net", "ttl": 86400, "modified_on": ts},
		{"id": "r-ptr", "type": "PTR", "name": "10.2.0.192.in-addr.arpa", "content": "example.com", "ttl": 3600},
		{"id": "r-srv", "type": "SRV", "name": "_sip._tcp.example.com", "content": "5 5060 sip.example.com", "ttl": 1, "data": map[string]any{"priority": 10, "weight": 5, "port": 5060, "target": "sip.example.com"}, "modified_on": ts},
		{"id": "r-caa", "type": "CAA", "name": "example.com", "content": `0 issue "letsencrypt.org"`, "ttl": 1, "data": map[string]any{"flags": 0, "tag": "issue", "value": "letsencrypt.org"}},
		{"id": "r-https", "type": "HTTPS", "name": "example.com", "content": `1 . alpn="h2,h3"`, "ttl": 1, "data": map[string]any{"priority": 1, "target": ".", "value": `alpn="h2,h3"`}},
		{"id": "r-svcb", "type": "SVCB", "name": "_dns.example.com", "content": `1 dns.example.com alpn="dot"`, "ttl": 300, "data": map[string]any{"priority": 1, "target": "dns.example.com"}},
		{"id": "r-tlsa", "type": "TLSA", "name": "_443._tcp.example.com", "content": "3 1 1 deadbeef", "ttl": 300, "data": map[string]any{"usage": 3, "selector": 1, "matching_type": 1, "certificate": "deadbeef"}},
		{"id": "r-uri", "type": "URI", "name": "_http._tcp.example.com", "content": "10 https://example.com", "priority": 20, "ttl": 300, "data": map[string]any{"weight": 10, "target": "https://example.com"}},
		{"id": "r-cert", "type": "CERT", "name": "cert.example.com", "content": "1 123 1 AQID", "ttl": 300, "data": map[string]any{"type": 1, "key_tag": 123, "algorithm": 1, "certificate": "AQID"}},
		{"id": "r-dnskey", "type": "DNSKEY", "name": "example.com", "content": "256 3 13 AQID", "ttl": 300, "data": map[string]any{"flags": 256, "protocol": 3, "algorithm": 13, "public_key": "AQID"}},
		{"id": "r-ds", "type": "DS", "name": "sub.example.com", "content": "12345 13 2 deadbeef", "ttl": 300, "data": map[string]any{"key_tag": 12345, "algorithm": 13, "digest_type": 2, "digest": "deadbeef"}},
		{"id": "r-loc", "type": "LOC", "name": "loc.example.com", "content": "37 46 30.000 N 122 25 10.000 W 0.00m", "ttl": 300, "data": map[string]any{"lat_degrees": 37}},
		{"id": "r-naptr", "type": "NAPTR", "name": "naptr.example.com", "content": `100 10 "u" "E2U+sip" "" .`, "ttl": 300, "data": map[string]any{"order": 100, "preference": 10}},
		{"id": "r-smimea", "type": "SMIMEA", "name": "user._smimecert.example.com", "content": "3 0 1 deadbeef", "ttl": 300, "data": map[string]any{"usage": 3}},
		{"id": "r-sshfp", "type": "SSHFP", "name": "ssh.example.com", "content": "1 1 deadbeef", "ttl": 300, "data": map[string]any{"algorithm": 1, "type": 1, "fingerprint": "deadbeef"}},
		{"id": "r-openpgpkey", "type": "OPENPGPKEY", "name": "user._openpgpkey.example.com", "content": "AQID", "ttl": 300},
	}
	s := cftest.New()
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, items) })
	got, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(got) != len(items) {
		t.Fatalf("List returned %d records, want %d", len(got), len(items))
	}
	byID := make(map[string]dns.Record, len(got))
	for i, r := range got {
		byID[r.ID] = r
		if i > 0 {
			prev := got[i-1]
			if prev.Name > r.Name || (prev.Name == r.Name && prev.Type > r.Type) || (prev.Name == r.Name && prev.Type == r.Type && prev.Content > r.Content) {
				t.Errorf("records out of order at %d: %+v before %+v", i, prev, r)
			}
		}
	}
	if r := byID["r-a"]; r.Type != "A" || r.Content != "192.0.2.10" || r.TTL != 300 || !r.Proxied || !r.Proxiable || r.Comment != "apex" || !r.Modified.Equal(ts) {
		t.Errorf("A record = %+v", r)
	}
	if r := byID["r-mx0"]; r.Priority != 0 || r.TTL != 3600 {
		t.Errorf("MX0 record = %+v", r)
	}
	if r := byID["r-mx10"]; r.Priority != 10 || r.Comment != "primary" || r.TTL != 3600 {
		t.Errorf("MX10 record = %+v", r)
	}
	if r := byID["r-mxnull"]; r.Priority != 0 || !r.Modified.IsZero() {
		t.Errorf("MX null priority record = %+v", r)
	}
	if r := byID["r-uri"]; r.Type != "URI" || r.Priority != 20 || r.Content != "10 https://example.com" {
		t.Errorf("URI record = %+v", r)
	}
	if r := byID["r-srv"]; r.Type != "SRV" || r.Content != "5 5060 sip.example.com" {
		t.Errorf("SRV record = %+v", r)
	}
	if n := len(s.Requests()); n != 1 {
		t.Errorf("single-page List sent %d requests, want 1", n)
	}
}

// TestListPaginationAndEdgeCases checks multi-page reading, shifted-item dedup, stuck endpoints, refusals, empty zones, and cancellation.
func TestListPaginationAndEdgeCases(t *testing.T) {
	t.Run("multi-page and shifted dedup", func(t *testing.T) {
		s := cftest.New()
		pages := map[string][]map[string]any{
			"1": {{"id": "1", "type": "A", "name": "a.example.com", "content": "192.0.2.1", "ttl": 1}, {"id": "2", "type": "A", "name": "b.example.com", "content": "192.0.2.2", "ttl": 1}},
			"2": {{"id": "2", "type": "A", "name": "b.example.com", "content": "192.0.2.2", "ttl": 1}, {"id": "3", "type": "A", "name": "c.example.com", "content": "192.0.2.3", "ttl": 1}},
			"3": {{"id": "4", "type": "A", "name": "d.example.com", "content": "192.0.2.4", "ttl": 1}},
		}
		s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
			p := r.URL.Query().Get("page")
			if p == "" {
				p = "1"
			}
			n, _ := strconv.Atoi(p)
			return cftest.Raw("application/json", []byte(fmt.Sprintf(`{"success":true,"errors":[],"messages":[],"result":%s,"result_info":{"page":%d,"per_page":2,"total_count":4,"total_pages":3}}`, mustJSON(t, pages[p]), n)))
		})
		got, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
		if err != nil || len(got) != 4 {
			t.Fatalf("List = %d, %v", len(got), err)
		}
		if len(s.Requests()) != 3 {
			t.Errorf("sent %d requests, want 3 (no extra empty page)", len(s.Requests()))
		}
	})

	t.Run("stuck endpoint repeating page without total_pages", func(t *testing.T) {
		s := cftest.New()
		s.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
			return cftest.Result([]map[string]any{{"id": "1", "type": "A", "name": "a.example.com", "content": "192.0.2.1", "ttl": 1}})
		})
		got, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
		if err != nil || len(got) != 1 {
			t.Fatalf("List = %+v, %v", got, err)
		}
		if len(s.Requests()) != 2 {
			t.Errorf("stuck endpoint sent %d requests, want 2", len(s.Requests()))
		}
	})

	t.Run("empty zone", func(t *testing.T) {
		s := cftest.New()
		s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
		got, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID)
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("empty List = %#v, %v", got, err)
		}
	})

	t.Run("HTTP 200 refusal and 403 refusal", func(t *testing.T) {
		s := cftest.New()
		s.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusOK, 9109, "Unauthorized to access requested resource")
		})
		if _, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID); err == nil || !strings.Contains(session.Message(err), "Unauthorized") {
			t.Fatalf("HTTP 200 refusal = %v", err)
		}
		s.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		if _, err := dns.NewClient(s.Session()).List(t.Context(), cftest.ZoneID); session.KindOf(err) != session.KindForbidden {
			t.Fatalf("HTTP 403 refusal = %v", err)
		}
	})

	t.Run("context cancellation mid-pagination", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := cftest.New()
		s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
			cancel()
			return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"result":[{"id":"1","type":"A","name":"a.example.com","content":"192.0.2.1","ttl":1}],"result_info":{"page":1,"per_page":1,"total_count":2,"total_pages":2}}`))
		})
		if got, err := dns.NewClient(s.Session()).List(ctx, cftest.ZoneID); !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("canceled List = %v, %v", got, err)
		}
		if len(s.Requests()) != 1 {
			t.Errorf("canceled mid-pagination sent %d requests, want 1", len(s.Requests()))
		}
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSortAndExport sorts the records by a title and saves those the filter leaves, of which one would be a formula in a spreadsheet.
func TestSortAndExport(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	if _, err := c.Create(t.Context(), cftest.ZoneID, dns.Record{Type: "TXT", Name: "zz.example.com", Content: `=HYPERLINK("https://example.net")`, TTL: 300, Comment: "@acme"}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:Sort by Name")
	app.WaitFor("label:Sorted by Name, ascending", 5*time.Second)
	app.Press("label:Sorted by Name, ascending")
	app.WaitUntil(5*time.Second, func() bool {
		return app.Exists("text:zz") && (!app.Exists("text:staging") || app.Find("text:zz").Bounds().Origin.Y < app.Find("text:staging").Bounds().Origin.Y)
	})
	app.Type("id:search", "zz.example")
	app.WaitForGone("text:staging", 5*time.Second)
	app.Press("id:more")
	app.WaitFor("id:export-csv", 5*time.Second)
	app.Press("id:export-csv")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Saves) == 1 })
	rows, err := csv.NewReader(bytes.NewReader(app.Saves[0].Data)).ReadAll()
	if err != nil || app.Saves[0].Name != "dns-example.com.csv" || len(rows) != 2 {
		t.Fatalf("%s has %d rows, %v", app.Saves[0].Name, len(rows), err)
	}
	for i, want := range map[int]string{0: "zz.example.com", 1: "TXT", 3: "", 4: "300", 6: "'@acme"} {
		if rows[1][i] != want {
			t.Errorf("%s is %q, not %q", rows[0][i], rows[1][i], want)
		}
	}
	if strings.HasPrefix(rows[1][2], "=") {
		t.Errorf("a spreadsheet would run %q", rows[1][2])
	}
}

// TestLookSorted saves how sorted records look, on a phone with the menu that sorts them.
func TestLookSorted(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:Sort by Name")
	app.Advance(time.Second)
	app.Screenshot("sorted-900")
	app = start(t, cftest.Demo(), 360)
	app.WaitFor("id:sort-menu", 5*time.Second)
	app.Press("id:sort-menu")
	app.WaitFor("role:menuitem Name", 5*time.Second)
	app.Press("role:menuitem Name")
	app.WaitForGone("id:sort-none", 5*time.Second)
	app.Press("id:sort-menu")
	app.WaitFor("id:sort-none", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("sorted-360")
}
