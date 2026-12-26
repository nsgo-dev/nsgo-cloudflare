package securitycenter_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/securitycenter"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

const insights = "/accounts/{account}/security-center/insights"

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
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return securitycenter.View{Session: s.Session(), AccountID: cftest.AccountID}
	},
		nsgotest.Size(l.width, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

func list(t *testing.T, s *cftest.Server, dismissed bool) []securitycenter.Insight {
	t.Helper()
	l, err := securitycenter.NewClient(s.Session()).List(t.Context(), cftest.AccountID, dismissed)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestClient(t *testing.T) {
	ctx, s := t.Context(), cftest.Demo()
	c := securitycenter.NewClient(s.Session())
	all := list(t, s, false)
	if len(all) != 7 || all[0].Severity != securitycenter.Critical || all[0].Subject != "old.example.com" || all[1].Severity != securitycenter.Critical || all[2].Severity != securitycenter.Moderate || all[6].Severity != securitycenter.Low || all[0].Since.Before(all[1].Since) {
		t.Fatalf("List = %+v", all)
	}
	one := all[0]
	if one.Title() != "A record dangling" || one.Type != securitycenter.Exposed || one.ZoneID != cftest.ZoneID || one.Method == "" || one.Advice == "" || !strings.HasPrefix(one.Link, "https://") || one.Dismissed || one.Resolved || one.Source != "cloudflare" || one.Checked.Before(one.Since) {
		t.Fatalf("the first is %+v", one)
	}
	if err := c.SetDismissed(ctx, cftest.AccountID, one.ID, true); err != nil {
		t.Fatal(err)
	}
	if now, away := list(t, s, false), list(t, s, true); len(now) != 6 || len(away) != 2 || away[0].ID != one.ID || !away[0].Dismissed {
		t.Fatalf("after dismissing: %+v and %+v", now, away)
	}
	if err := c.SetDismissed(ctx, cftest.AccountID, one.ID, false); err != nil || len(list(t, s, false)) != 7 {
		t.Fatalf("restoring: %v", err)
	}
	if err := c.SetDismissed(ctx, cftest.AccountID, "none", true); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("dismissing nothing: %v", err)
	}
	more := all[slices.IndexFunc(all, func(i securitycenter.Insight) bool { return i.More })]
	if text, err := c.Context(ctx, cftest.AccountID, more.ID); err != nil || !strings.Contains(text, "\n  \"users\": [") {
		t.Fatalf("Context = %q, %v", text, err)
	}
}

// TestPages reads every page, whatever the answers leave out, and stops at one that brings nothing new.
func TestPages(t *testing.T) {
	const n = 2300
	s := cftest.New()
	asked := 0
	s.Handle("GET "+insights, func(r *cftest.Request) cftest.Response {
		asked++
		page, size := 0, 0
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		_, _ = fmt.Sscan(r.URL.Query().Get("per_page"), &size)
		var issues []map[string]any
		// Each page repeats the end of the one before, as when another was archived meanwhile.
		for i := max((page-1)*size-1, 0); i < min(page*size, n); i++ {
			issues = append(issues, map[string]any{"id": fmt.Sprint(i), "severity": nil, "payload": nil, "since": nil})
		}
		return cftest.Result(map[string]any{"count": n, "issues": issues})
	})
	if l := list(t, s, false); len(l) != n || asked != 3 {
		t.Fatalf("%d insights in %d requests", len(l), asked)
	}
	for _, body := range []string{`{}`, `{"count":4,"issues":null}`} {
		s.Handle("GET "+insights, func(*cftest.Request) cftest.Response {
			return cftest.Raw("application/json", []byte(`{"success":true,"result":`+body+`}`))
		})
		if l := list(t, s, false); len(l) != 0 {
			t.Errorf("%s is %+v", body, l)
		}
	}
	s.Handle("GET "+insights+"/{insight}/context", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if text, err := securitycenter.NewClient(s.Session()).Context(t.Context(), "a", "i"); text != "" || err != nil {
		t.Errorf("Context = %q, %v", text, err)
	}
}

func TestTitle(t *testing.T) {
	for class, want := range map[string]string{"always_use_https_not_enabled": "Always use HTTPS not enabled", "a_record_dangling": "A record dangling", "aaaa_record_dangling": "AAAA record dangling", "no_dmarc_record": "No DMARC record", "__x": "X", "": "id"} {
		if got := (securitycenter.Insight{ID: "id", Class: class}).Title(); got != want {
			t.Errorf("%s is %q, not %q", class, got, want)
		}
	}
}

// TestFilters narrows the list by severity and by words.
func TestFilters(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	app.WaitFor("text:old.example.com", wait)
	app.Press("id:severity")
	app.WaitFor("id:severity-critical >> text:/Critical · 2/", wait)
	app.Press("id:severity-critical")
	app.WaitForGone("text:shop.example.com", wait)
	app.WaitFor("text:192.0.2.44", wait)
	app.Type("id:search", "RDP")
	app.WaitForGone("text:old.example.com", wait)
	app.WaitFor("text:192.0.2.44", wait)
	app.Type("id:search", " nowhere")
	app.WaitFor("id:no-match", wait)
}

// TestArchive archives from the list and restores from the archived ones, and both lists follow.
func TestArchive(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	const put = "label:Archive: A record dangling, old.example.com"
	app.WaitFor(put, wait)
	app.Press(put)
	app.WaitForGone("text:old.example.com", wait)
	app.WaitFor("text:Insight archived", wait)
	app.Press("id:tab-archived")
	app.WaitFor("text:old.example.com", wait)
	if n := len(list(t, s, true)); n != 2 {
		t.Fatalf("%d are archived", n)
	}
	app.Press("label:Restore: A record dangling, old.example.com")
	app.WaitForGone("text:old.example.com", wait)
	app.Press("id:tab-active")
	app.WaitFor("text:old.example.com", wait)
	if n := len(list(t, s, true)); n != 1 {
		t.Fatalf("%d are archived", n)
	}
}

// TestArchiveDuringLoad archives an insight while the archived ones load for the first time: an answer from before the change does not leave it out.
func TestArchiveDuringLoad(t *testing.T) {
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return securitycenter.View{Session: s.Session(), AccountID: cftest.AccountID}
	},
		nsgotest.Size(900, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	const put = "label:Archive: A record dangling, old.example.com"
	app.WaitFor(put, wait)
	old := s.Hold(http.MethodGet, "/insights")
	app.Press("id:tab-archived")
	old.Given()
	app.Press("id:tab-active")
	app.WaitFor(put, wait)
	app.Press(put)
	app.WaitFor("text:Insight archived", wait)
	old.Arrive()
	app.Press("id:tab-archived")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:loading") && app.Enabled("id:refresh") })
	app.WaitFor("text:Security TXT not configured", wait)
	if !app.Exists("text:old.example.com") {
		t.Fatal("the insight is in neither list")
	}
}

// TestInsight shows what is known of one, leads to where it is put right, and archives and restores it.
func TestInsight(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:Acme Labs", wait)
	app.Press("text:Acme Labs")
	app.WaitFor("id:insight-page", wait)
	app.WaitFor("id:method >> text:Members of the account sign in with a password alone.", wait)
	app.WaitFor("id:insight-page >> text:Weak authentication", wait)
	app.WaitFor("id:context", wait)
	app.Press("label:Copy Details")
	if !strings.Contains(app.Clipboard, `"email": "sam@example.com"`) {
		t.Fatalf("the details are %q", app.Clipboard)
	}
	app.Press("id:resolve")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/members") {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
	app.Press("id:put-one")
	app.WaitFor("id:put-one >> text:Restore", wait)
	app.Press("label:Back")
	app.WaitForGone("id:insight-page", wait)
	app.WaitForGone("text:Acme Labs", wait)
	app.Press("id:tab-archived")
	app.WaitFor("text:Acme Labs", wait)
	app.Press("text:Acme Labs")
	app.WaitFor("id:put-one >> text:Restore", wait)
	app.Press("id:put-one")
	app.WaitFor("id:put-one >> text:Archive", wait)
	if n := len(list(t, s, false)); n != 7 {
		t.Fatalf("%d are active", n)
	}
}

// TestSparse shows an insight with little in it, no place to go to that is not a website's, and not one that is resolved.
func TestSparse(t *testing.T) {
	s := cftest.New()
	s.Handle("GET "+insights, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"count": 2, "issues": []map[string]any{
			{"id": "1", "issue_class": "new_check", "issue_type": "something_new", "severity": "Grave", "source": "riskrecon", "resolve_text": "Look into it", "resolve_link": "javascript:alert(1)"},
			{"id": "2", "issue_class": "old_check", "status": "resolved"},
		}})
	})
	app := start(t, s, look{})
	app.WaitFor("text:New check", wait)
	if app.Exists("text:Old check") {
		t.Fatal("a resolved one is among those to act on")
	}
	app.Press("text:New check")
	app.WaitFor("id:insight-page", wait)
	for _, text := range []string{"Grave", "something_new", "riskrecon", "Look into it"} {
		app.WaitFor("id:insight-page >> text:"+text, wait)
	}
	if app.Exists("id:resolve") || app.Exists("id:context") {
		t.Fatal("it leads to what is no website, or has details without any")
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+insights, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "Something is off")
	})
	app := start(t, s, look{})
	app.WaitFor("text:/Something is off/", wait)
	s.Handle("GET "+insights, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"count": 0, "issues": []any{}})
	})
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)

	// One that cannot be archived stays where it is.
	s = cftest.Demo()
	s.Handle("PUT "+insights+"/{insight}/dismiss", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = start(t, s, look{})
	const put = "label:Archive: A record dangling, old.example.com"
	app.WaitFor(put, wait)
	app.Press(put)
	app.WaitFor("text:/Authentication error/", wait)
	app.WaitFor("text:old.example.com", wait)
}

// TestPhone has every row and page within a phone's width, with the row's button named for a screen reader.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 360})
	app.WaitFor("text:old.example.com", wait)
	for _, n := range app.Query("id:put") {
		if r := n.Bounds(); r.Origin.X < 0 || r.Origin.X+r.Size.Width > 360 || !strings.HasPrefix(n.Props.Label, "Archive: ") {
			t.Fatalf("%q is at %+v", n.Props.Label, r)
		}
	}
	app.Press("text:Acme Labs")
	app.WaitFor("id:context", wait)
	for _, id := range []string{"id:method", "id:advice", "id:context", "id:put-one"} {
		if r := app.Find(id).Bounds(); r.Origin.X < 0 || r.Origin.X+r.Size.Width > 360 {
			t.Fatalf("%s is at %+v", id, r)
		}
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, l := range map[string]look{"": {}, "phone-": {width: 360}, "dark-": {dark: true}, "chinese-": {locale: "zh-Hans-CN"}, "chinese-phone-": {width: 360, locale: "zh-Hans-CN"}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), l)
			app.WaitFor("text:old.example.com", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "insights")
			app.Press("text:Acme Labs")
			app.WaitFor("id:context", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "insight")
			app.Press("label:" + map[bool]string{true: "返回", false: "Back"}[l.locale != ""])
			app.WaitForGone("id:insight-page", wait)
			app.Press("id:tab-archived")
			app.WaitForGone("text:Acme Labs", wait)
			app.WaitForGone("id:loading", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "archived")
		})
	}
}

// TestItemUnread does not call an insight gone while the active ones cannot be read.
func TestItemUnread(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+insights, func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("dismissed") == "false" {
			return cftest.Refuse(http.StatusBadRequest, 1000, "Something is broken")
		}
		return cftest.Result(map[string]any{"count": 0, "issues": []any{}, "page": 1, "per_page": 100})
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return securitycenter.View{Session: s.Session(), AccountID: cftest.AccountID, Item: "6e2b7a90-41c3-4d5f-8e07-000000000a10"}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:retry", wait)
	app.WaitUntil(wait, func() bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r, "dismissed=true") })
	})
	app.Advance(time.Second)
	if app.Exists("text:Not found") {
		t.Error("an insight that could not be looked for is said to be gone")
	}
}
