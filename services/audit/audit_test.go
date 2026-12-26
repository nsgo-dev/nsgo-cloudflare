package audit_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

type look struct {
	width  core.Points
	dark   bool
	locale string
}

func start(t *testing.T, s *cftest.Server, l look) *nsgotest.App {
	t.Helper()
	if l.width == 0 {
		l.width = 900
	}
	if l.locale == "" {
		l.locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return audit.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(l.width, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

// withoutV2 is the demo account with only version 1 of the log.
func withoutV2() *cftest.Server {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 7000, "No route for that URI")
	})
	return s
}

// asked are the queries sent to path, in order.
func asked(s *cftest.Server, path string) []url.Values {
	var list []url.Values
	for _, r := range s.Requests() {
		_, at, _ := strings.Cut(r, " ")
		if u, err := url.Parse(at); err == nil && strings.HasSuffix(u.Path, path) {
			list = append(list, u.Query())
		}
	}
	return list
}

func TestClient(t *testing.T) {
	c := audit.NewClient(cftest.Demo().Session())
	var all []audit.Entry
	var at audit.Cursor
	f := audit.Filter{Before: time.Now(), Since: time.Now().Add(-60 * 24 * time.Hour)}
	for pages := 1; ; pages++ {
		p, err := c.List(t.Context(), cftest.AccountID, f, at)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p.Entries...)
		if !p.More {
			if pages != 2 {
				t.Fatalf("%d pages", pages)
			}
			break
		}
		at = p.Next
	}
	if len(all) != 139 || !slices.IsSortedFunc(all, func(a, b audit.Entry) int { return b.Time.Compare(a.Time) }) {
		t.Fatalf("%d entries, or out of order", len(all))
	}
	e := all[0]
	if e.Action != audit.Updated || e.Failed || e.Legacy || e.Actor.Email != "dana@example.com" || e.Actor.Name() != "dana@example.com" || e.ZoneName != "example.com" || e.Resource.Type != "dns_records" || e.Resource.Scope != "zones" || e.Request.Status != 200 || !strings.Contains(e.Request.Body, `"ttl": 1`) || !json.Valid([]byte(e.Raw)) {
		t.Fatalf("the newest entry is %+v", e)
	}
	if i := slices.IndexFunc(all, func(e audit.Entry) bool { return e.Actor.Context == "api_token" }); i < 0 || all[i].Actor.TokenName != "CI deploys" || all[i].Actor.TokenID == "" || all[i].Actor.Name() != "CI deploys" {
		t.Fatal("what a token did does not say which one")
	}
	if slices.ContainsFunc(all, func(e audit.Entry) bool { return e.Action == audit.Viewed }) {
		t.Fatal("changes include what was only looked at")
	}
	for f, want := range map[audit.Filter]int{{Action: audit.ActionAll}: 1, {Action: audit.Viewed}: 1, {Action: audit.Deleted, Actor: " dana@example.com "}: 2, {Actor: "2001:db8::4c1e"}: 2, {Actor: "CI deploys", Action: audit.Deleted}: 0} {
		p, err := c.List(t.Context(), cftest.AccountID, f, audit.Cursor{})
		if err != nil {
			t.Fatal(err)
		}
		got := len(p.Entries)
		if f.Action == audit.ActionAll {
			got = len(slices.DeleteFunc(p.Entries, func(e audit.Entry) bool { return e.Action != audit.Viewed }))
		}
		if got != want {
			t.Errorf("%+v finds %d, not %d", f, got, want)
		}
	}
}

// TestLegacy reads version 1 where there is no other, page after page, and asks the other only once.
func TestLegacy(t *testing.T) {
	s := withoutV2()
	c := audit.NewClient(s.Session())
	p, err := c.List(t.Context(), cftest.AccountID, audit.Filter{}, audit.Cursor{})
	if err != nil || !p.Legacy || p.More || len(p.Entries) != 3 {
		t.Fatalf("%+v, %v", p, err)
	}
	e := p.Entries[0]
	if !e.Legacy || e.Action != "change_setting" || e.Failed || e.Old != "medium" || e.New != "high" || e.ZoneName != "example.com" || e.Actor.IP != "192.0.2.14" || e.Metadata == "" {
		t.Fatalf("the newest entry is %+v", e)
	}
	if last := p.Entries[2]; !last.Failed || last.Metadata != "" || last.Old != "" {
		t.Fatalf("the login is %+v", last)
	}
	if _, err := c.Before(t.Context(), cftest.AccountID, e); !errors.Is(err, audit.ErrNoBefore) {
		t.Fatalf("Before = %v", err)
	}
	if p, err := c.List(t.Context(), cftest.AccountID, audit.Filter{Action: "rec_set", Actor: "192.0.2.14"}, audit.Cursor{}); err != nil || len(p.Entries) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
	s.Handle("GET /accounts/{account}/audit_logs", func(r *cftest.Request) cftest.Response {
		n, _ := strconv.Atoi(r.URL.Query().Get("page"))
		return cftest.Result(slices.Repeat([]any{map[string]any{"id": "x" + strconv.Itoa(n), "when": "2026-01-02T03:04:05Z"}}, map[bool]int{true: audit.PageSize, false: 7}[n < 3]))
	})
	s.Requests()
	before, total := len(asked(s, "/logs/audit")), 0
	var at audit.Cursor
	for {
		p, err := c.List(t.Context(), cftest.AccountID, audit.Filter{}, at)
		if err != nil {
			t.Fatal(err)
		}
		total += len(p.Entries)
		if at = p.Next; !p.More {
			break
		}
	}
	if total != 2*audit.PageSize+7 || len(asked(s, "/logs/audit"))-before != 1 {
		t.Fatalf("%d entries, version 2 asked %d times", total, len(asked(s, "/logs/audit"))-before)
	}
}

// TestErrors does not take a refusal for a missing API.
func TestErrors(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1000, "bad filter")
	})
	if _, err := audit.NewClient(s.Session()).List(t.Context(), cftest.AccountID, audit.Filter{}, audit.Cursor{}); err == nil || !strings.Contains(err.Error(), "bad filter") {
		t.Fatalf("List = %v", err)
	}
	if len(asked(s, "/audit_logs")) != 0 {
		t.Fatal("a refused request went to the other version")
	}
}

func TestBefore(t *testing.T) {
	s := cftest.Demo()
	c := audit.NewClient(s.Session())
	p, err := c.List(t.Context(), cftest.AccountID, audit.Filter{Actor: "dana@example.com"}, audit.Cursor{})
	if err != nil || len(p.Entries) != 5 {
		t.Fatalf("%d entries, %v", len(p.Entries), err)
	}
	update, failed, remove := p.Entries[0], p.Entries[1], p.Entries[2]
	old, err := c.Before(t.Context(), cftest.AccountID, update)
	if err != nil {
		t.Fatal(err)
	}
	want := []audit.Change{{Path: "content", Old: "origin.example.com", New: "acme-web.pages.dev"}, {Path: "proxied", Old: "false", New: "true"}, {Path: "ttl", Old: "300", New: "1"}}
	if got, told := audit.ChangesSince(old, update); !told || !slices.Equal(got, want) {
		t.Fatalf("the changes are %+v", got)
	}
	old, err = c.Before(t.Context(), cftest.AccountID, remove)
	if got, _ := audit.ChangesSince(old, remove); err != nil || len(got) != 4 || got[0] != (audit.Change{Path: "content", Old: "192.0.2.80"}) {
		t.Fatalf("the deletion took %+v, %v", got, err)
	}
	if _, err := c.Before(t.Context(), cftest.AccountID, failed); !errors.Is(err, audit.ErrNoBefore) {
		t.Fatalf("Before = %v", err)
	}
	// A guess of Cloudflare's about another resource is no earlier state of this one.
	other := update
	s.Handle("GET /accounts/{account}/logs/audit/{entry}/history", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"result":[{"id":"o","action":{"type":"update","result":"success","time":"2026-01-02T03:04:05Z"},"resource":{"id":"another"}}],"result_info":{"count":1,"history_status":"approximate"}}`))
	})
	if _, err := c.Before(t.Context(), cftest.AccountID, other); !errors.Is(err, audit.ErrNoBefore) {
		t.Fatalf("Before = %v", err)
	}
}

func TestChanges(t *testing.T) {
	for name, c := range map[string]struct {
		old, new string
		want     []audit.Change
	}{
		"same":   {"x", "x", nil},
		"plain":  {"medium", "high", []audit.Change{{Old: "medium", New: "high"}}},
		"nested": {`{"a":{"b":[1,"x"]},"c":true}`, `{"a":{"b":[1,"y",2]},"d":null}`, []audit.Change{{"a.b[1]", "x", "y"}, {"a.b[2]", "", "2"}, {"c", "true", ""}}},
		"new":    {"", `{"a":12345678901234567890}`, []audit.Change{{Path: "a", New: "12345678901234567890"}}},
	} {
		if got := audit.Changes(c.old, c.new); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A request for one field says nothing of the others.
	whole := audit.Entry{Request: audit.Request{Answer: `{"result":{"id":"r","ttl":1,"content":"a"}}`}}
	part := audit.Entry{Action: audit.Updated, Request: audit.Request{Body: `{"ttl":2,"comment":"x"}`, Answer: `{"result":{"id":"r"}}`}}
	if got, _ := audit.ChangesSince(whole, part); !slices.Equal(got, []audit.Change{{"ttl", "1", "2"}}) {
		t.Errorf("a part changed %+v", got)
	}
}

const newest = "text:Update DNS record >> nth=0"

// TestFilters narrows the list by each filter, and keeps what was typed.
func TestFilters(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor(newest, wait)
	last := func() url.Values { l := asked(s, "/logs/audit"); return l[len(l)-1] }
	if q := last(); q.Get("action_type.not") != "view" || q.Get("direction") != "desc" {
		t.Fatalf("asked for %v", q)
	}
	app.Press("id:action")
	app.WaitFor("id:action-delete", wait)
	app.Press("id:action-delete")
	app.WaitFor("text:Delete R2 bucket", wait)
	app.WaitForGone("text:Update DNS record", wait)
	app.WaitFor("text:Failed", wait)
	app.Type("id:actor", "lee@example.com")
	n := len(asked(s, "/logs/audit"))
	app.Submit("id:actor")
	app.WaitFor("id:empty", wait)
	if q := last(); q.Get("actor_email") != "lee@example.com" || q.Get("action_type") != "delete" || len(asked(s, "/logs/audit")) != n+1 {
		t.Fatalf("asked for %v", q)
	}
	app.Clear("id:actor")
	app.WaitFor("text:Delete R2 bucket", wait)
	app.Press("id:period")
	app.WaitFor("text:Last 24 hours", wait)
	app.Press("text:Last 24 hours")
	app.WaitForGone("text:Delete DNS record", wait)
	since, _ := time.Parse(time.RFC3339, last().Get("since"))
	before, _ := time.Parse(time.RFC3339, last().Get("before"))
	if before.Sub(since) != 24*time.Hour {
		t.Fatalf("asked for %v", last())
	}
}

// TestDates asks for the chosen days once both are there.
func TestDates(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor(newest, wait)
	app.Press("id:period")
	app.WaitFor("id:dates", wait)
	app.Press("id:dates")
	app.WaitFor("id:dates-field", wait)
	if n := len(asked(s, "/logs/audit")); n != 1 {
		t.Fatalf("asked %d times before there were dates", n)
	}
	app.Press("id:dates-field")
	now := time.Now()
	today := now.Format("label:/January 2, 2006/ >> nth=0")
	app.WaitFor(today, wait)
	app.Press(today)
	app.Press(today)
	app.WaitUntil(wait, func() bool { return len(asked(s, "/logs/audit")) == 2 })
	q := asked(s, "/logs/audit")[1]
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if q.Get("since") != midnight.UTC().Format(time.RFC3339) || q.Get("before") != midnight.AddDate(0, 0, 1).UTC().Format(time.RFC3339) {
		t.Fatalf("asked for %v", q)
	}
}

// TestMore goes on past the first page.
func TestMore(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor(newest, wait)
	app.Press("id:period")
	app.WaitFor("text:Last 30 days", wait)
	app.Press("text:Last 30 days")
	// The week's list shows, and scrolls no further than its own end, until the month's comes.
	app.WaitUntil(wait, func() bool { return len(asked(s, "/logs/audit")) == 2 && app.Enabled("id:refresh") })
	c := audit.NewClient(cftest.Demo().Session())
	page, err := c.List(t.Context(), cftest.AccountID, audit.Filter{}, audit.Cursor{})
	if err == nil {
		page, err = c.List(t.Context(), cftest.AccountID, audit.Filter{}, page.Next)
	}
	if err != nil || len(page.Entries) < 20 {
		t.Fatalf("the second page has %d entries, %v", len(page.Entries), err)
	}
	app.Scroll("id:entry", 5000)
	app.WaitFor("id:entry-"+page.Entries[0].ID, wait)
	app.Scroll("id:entry", 5000)
	app.WaitFor("id:entry-"+page.Entries[len(page.Entries)-1].ID, wait)
}

func open(t *testing.T, app *nsgotest.App, what string) {
	t.Helper()
	app.WaitFor(what, wait)
	app.Press(what)
	app.WaitFor("id:entry-page", wait)
}

// TestEntry shows an entry with what it changed, and copies it.
func TestEntry(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	open(t, app, newest)
	app.WaitFor("id:change >> text:acme-web.pages.dev", wait)
	app.WaitFor("text:origin.example.com", wait)
	for _, text := range []string{"Dashboard", "192.0.2.14", "PATCH", "Ray ID"} {
		app.WaitFor("text:"+text, wait)
	}
	if !strings.Contains(app.Find("id:request-body").Text, `"proxied": true`) {
		t.Fatal("the request's body is missing")
	}
	app.Press("id:copy-json")
	app.WaitUntil(wait, func() bool {
		return json.Valid([]byte(app.Clipboard)) && strings.Contains(app.Clipboard, "dns_records")
	})
}

// TestEntryAlone has entries there is nothing earlier to compare with, or for which comparing fails.
func TestEntryAlone(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "text:Renew edge certificate")
	app.WaitFor("text:Cloudflare has no earlier change to compare with", wait)
	app.WaitFor("text:Cloudflare system", wait)
	s.Handle("GET /accounts/{account}/logs/audit/{entry}/history", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 971, "Rate limited")
	})
	app = start(t, s, look{})
	open(t, app, newest)
	app.WaitFor("id:retry", wait)
	app.WaitFor("text:192.0.2.14", wait)
	app = start(t, s, look{})
	open(t, app, "text:Delete R2 bucket")
	app.WaitFor("text:Failed", wait)
	if app.Exists("text:Changes") || app.Exists("id:retry") {
		t.Fatal("a failure is said to have changed something")
	}
}

// TestLegacyView has a field for the actions, which are version 1's own words, and shows its old and new values.
func TestLegacyView(t *testing.T) {
	s := withoutV2()
	app := start(t, s, look{})
	app.WaitFor("id:action-type", wait)
	app.WaitFor("text:change setting zone", wait)
	app.Type("id:action-type", "rec_set")
	app.Submit("id:action-type")
	app.WaitForGone("text:change setting zone", wait)
	open(t, app, "text:rec set DNS record")
	app.WaitFor("text:192.0.2.10", wait)
	app.WaitFor("text:192.0.2.20", wait)
	if app.Exists("text:300") {
		t.Fatal("a value that stayed is among the changes")
	}
}

func TestLocked(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, look{})
	app.WaitFor("id:locked", wait)
	if app.Exists("id:retry") || app.Exists("id:period") {
		t.Fatal("a session without the permission is offered to try")
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "Something is off")
	})
	app := start(t, s, look{})
	app.WaitFor("text:/Something is off/", wait)
	s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 390})
	open(t, app, newest)
	app.WaitFor("id:change >> text:acme-web.pages.dev", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, l := range map[string]look{"desktop": {}, "phone": {width: 390}, "dark": {dark: true}, "chinese": {locale: "zh-Hans"}, "chinese-phone": {width: 390, locale: "zh-Hans"}} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			app := start(t, s, l)
			app.WaitFor(newest, wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-list")
			app.Press("id:filters")
			app.WaitUntil(wait, func() bool { return app.Exists("id:product") && app.Enabled("id:product") })
			app.Press("id:result-filter")
			app.WaitFor("id:result-failure", wait)
			app.Press("id:result-failure")
			app.WaitForGone(newest, wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-filters")
			app.Press("id:export")
			app.WaitFor("id:export-csv", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-export")
			release := make(chan struct{})
			s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response {
				<-release
				return cftest.Page(r, []any{})
			})
			app.Press("id:export-csv")
			app.WaitFor("id:exporting", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-exporting")
			app.Press("id:export-stop")
			app.WaitForGone("id:exporting", wait)
			close(release)
			app = start(t, cftest.Demo(), l)
			app.WaitFor(newest, wait)
			app.Press(newest)
			app.WaitFor("text:origin.example.com", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-entry")
			app.ScrollIntoView("id:answer")
			app.Advance(time.Second)
			app.Screenshot(name + "-request")
			app.Press("id:entry-page >> role:button >> nth=0")
			app.WaitForGone("id:entry-page", wait)
			app.Advance(time.Second)
			// Another app coming to the front closes a popup.
			app.WaitUntil(4*wait, func() bool {
				if app.Exists("id:dates-field") {
					return true
				}
				if !app.Exists("id:dates") {
					app.Press("id:period")
				} else {
					app.Press("id:dates")
				}
				app.Advance(time.Second)
				return app.Exists("id:dates-field")
			})
			app.Screenshot(name + "-dates")
		})
	}
	t.Run("legacy", func(t *testing.T) {
		app := start(t, withoutV2(), look{})
		app.WaitFor("id:action-type", wait)
		app.Advance(time.Second)
		app.Screenshot("legacy")
	})
}
