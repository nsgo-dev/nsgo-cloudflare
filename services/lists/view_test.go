package lists_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

const wait = 5 * time.Second

// start shows the account's lists in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *session.Session, width core.Points, dark ...bool) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return lists.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: len(dark) > 0}))
	app.WaitFor("id:list", wait)
	return app
}

// open goes to a list's page.
func open(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.Press("id:list >> text:" + name)
	app.WaitFor("id:count", wait)
	app.Advance(time.Second)
}

func fill(app *nsgotest.App, id, text string) {
	app.Clear("id:" + id)
	app.Type("id:"+id, text)
}

func TestCreateAndDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900)
	app.Press("id:add")
	fill(app, "list-name", "blocked-ips")
	if app.Enabled("id:list-form-submit") || !app.Exists("text:Letters, digits and underscores only.") {
		t.Fatal("a name with a hyphen can be sent")
	}
	fill(app, "list-name", "office_ips")
	app.Press("id:list-form-submit")
	app.WaitFor("id:list-form-error", wait)
	fill(app, "list-name", "blocked_ips")
	app.Type("id:list-description", "Abuse")
	app.Press("id:list-form-submit")
	app.WaitFor("id:no-items", wait)
	if !app.Exists("text:blocked_ips") {
		t.Fatalf("the new list's page is not open: %v", app.Texts())
	}

	app.Press("id:more")
	app.Press("id:copy-expression")
	if got := app.Clipboard; got != "ip.src in $blocked_ips" {
		t.Errorf("the expression is %q", got)
	}
	app.Press("id:more")
	app.Press("id:describe")
	app.WaitUntil(wait, func() bool { return app.Find("id:list-description").Text == "Abuse" })
	fill(app, "list-description", "Spam")
	app.Press("id:list-form-submit")
	app.WaitForGone("id:list-form", wait)

	app.Press("id:more")
	app.Press("id:delete-list")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a list can be deleted without typing its name")
	}
	app.Type("id:confirm-name", "blocked_ips")
	app.Press("id:confirm-action")
	app.WaitForGone("id:items", wait)
	app.WaitForGone("id:list >> text:blocked_ips", wait)
}

// TestUsedList says that rules use a list before Cloudflare refuses to delete it.
func TestUsedList(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900)
	open(t, app, "office_ips")
	app.Press("id:more")
	app.Press("id:delete-list")
	app.WaitFor("text:/^2 rules use this list/", wait)
	app.Type("id:confirm-name", "office_ips")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
}

// TestAddItems takes several items at once, and only once every line is one.
func TestAddItems(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900)
	open(t, app, "office_ips")
	app.Press("id:add-items")
	app.Type("id:adding-text", "198.51.100.77, Printer\n198.51.100.300")
	app.WaitFor("text:/^Line 2: “198.51.100.300” is no IP address/", wait)
	if app.Enabled("id:adding-form-submit") {
		t.Fatal("a line that is no address can be sent")
	}
	if app.Find("id:adding-state").Props.Role != core.RoleStatus {
		t.Error("a screen reader does not say why the items cannot be sent")
	}
	fill(app, "adding-text", "198.51.100.77, Printer\nAS1")
	fill(app, "adding-text", "198.51.100.77, Printer\n2001:DB8::7\n192.0.2.17,Porto")
	if got := app.Find("id:adding-state").Text; got != "3 addresses" {
		t.Errorf("the text holds %q", got)
	}
	app.Press("id:adding-form-submit")
	app.WaitForGone("id:adding-form", wait)
	app.WaitFor("id:item >> text:Printer", wait)
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "6 addresses" })
	if app.Exists("id:item >> text:Lisbon") || !app.Exists("id:item >> text:Porto") {
		t.Errorf("the address that was there is not replaced: %v", app.Texts())
	}

	// Closing the dialog with something in it asks.
	app.Press("id:add-items")
	if got := app.Find("id:adding-text").Text; got != "" {
		t.Errorf("the dialog still holds %q", got)
	}
	app.Type("id:adding-text", "192.0.2.9")
	app.Press("id:adding-form-cancel")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:adding-form", wait)
}

// TestImport reads a file of redirects, says which line is wrong, and adds those of another.
func TestImport(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900)
	open(t, app, "uk_offers")
	file := filepath.Join(t.TempDir(), "redirects.csv")
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "redirects.csv", Path: file}}
	}
	choose := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		app.Press("id:choose-file")
		app.WaitFor("id:adding-file", wait)
	}
	app.Press("id:more")
	app.Press("id:import")
	choose("example.com/a,https://example.com/b\nexample.com/c,https://example.com/d,303\n")
	app.WaitFor("text:/^Line 2: the status is/", wait)
	if app.Enabled("id:adding-form-submit") {
		t.Fatal("a file with a bad line can be sent")
	}
	app.Press("id:remove-file")
	var b strings.Builder
	for i := range 700 {
		fmt.Fprintf(&b, "example.com/%d,https://example.com/new/%d,301,TRUE\n", i, i)
	}
	choose(b.String())
	app.WaitUntil(wait, func() bool { return app.Find("id:adding-state").Text == "700 redirects" })
	app.Press("id:adding-form-submit")
	app.WaitForGone("id:adding-form", wait)
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "First 500 redirects" })
	app.Press("id:load-more")
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "701 redirects" })
}

// TestFailedOperation shows why Cloudflare could not do what it had taken.
func TestFailedOperation(t *testing.T) {
	for why, want := range map[string]string{"the quota of list items is reached": "the quota of list items is reached", "": "Cloudflare could not finish the change and gave no reason."} {
		s := cftest.Demo()
		s.Handle("GET /accounts/{account}/rules/lists/bulk_operations/{operation}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"id": "x", "status": "failed", "error": why})
		})
		app := start(t, s.Session(), 900)
		open(t, app, "office_ips")
		app.Press("id:add-items")
		app.Type("id:adding-text", "192.0.2.9")
		app.Press("id:adding-form-submit")
		app.WaitFor("id:adding-form-error", wait)
		if got := app.Find("id:adding-form-error").Text; got != want || app.Find("id:adding-text").Text != "192.0.2.9" {
			t.Errorf("the dialog says %q", got)
		}
	}
}

// TestUnknownOperation loads the items again after a change of which nobody can say whether it is done.
func TestUnknownOperation(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/rules/lists/bulk_operations/{operation}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900)
	open(t, app, "office_ips")
	app.Press("id:add-items")
	app.Type("id:adding-text", "192.0.2.9")
	app.Press("id:adding-form-submit")
	app.WaitFor("id:adding-form-error", wait)
	if got := app.Find("id:adding-form-error").Text; got != "Cloudflare took the change, but did not say whether it is done. Authentication error (10000)" {
		t.Errorf("the dialog says %q", got)
	}
	// The demo account takes a moment to do it.
	time.Sleep(150 * time.Millisecond)
	app.Press("id:adding-form-cancel")
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return app.Exists("id:count") && app.Find("id:count").Text == "5 addresses" })
}

// TestSearch asks Cloudflare, once typing rests, for what it can look for.
func TestSearch(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900)
	open(t, app, "scrapers")
	if got := app.Find("id:count").Text; got != "First 500 addresses" {
		t.Errorf("the count says %q", got)
	}
	app.Press("id:load-more")
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "620 addresses" })
	before := len(s.Requests())
	app.Type("id:search", "203.0.115.12")
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "2 addresses" })
	if sent := s.Requests()[before:]; len(sent) != 1 || !strings.Contains(sent[0], "search=203.0.115.12") {
		t.Errorf("typing sent %v", sent)
	}
	app.Type("id:search", "z")
	app.WaitFor("id:no-item-match", wait)
	app.Press("label:Back")
	app.WaitForGone("id:items", wait)
	open(t, app, "hosting_networks")
	app.Type("id:search", "as64511")
	app.WaitUntil(wait, func() bool { return app.Exists("id:count") && app.Find("id:count").Text == "1 AS number" })
}

func TestDeleteItems(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900)
	open(t, app, "scrapers")
	app.Press("id:load-more")
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "620 addresses" })
	app.Press("label:Select 203.0.113.1")
	app.Press("label:Select 203.0.113.3")
	app.Press("id:delete-items")
	app.WaitFor("text:203.0.113.1 and 203.0.113.3", wait)
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return app.Exists("id:count") && app.Find("id:count").Text == "618 addresses" })
	if app.Exists("id:selected") || app.Exists("id:item >> text:/^203.0.113.3$/") {
		t.Error("a deleted address is still there")
	}
	app.Press("id:item >> text:/^203.0.113.2$/")
	app.Press("id:item-delete")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return app.Find("id:count").Text == "617 addresses" })
}

// TestRedirect adds a redirect and changes it.
func TestRedirect(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	app := start(t, s.Session(), 900)
	open(t, app, "uk_offers")
	app.Press("id:add-items")
	app.Type("id:item-source", "example.com:8443/old")
	app.Type("id:item-target", "example.com/new")
	if app.Enabled("id:item-form-submit") || !app.Exists("text:/^A host and a path/") || !app.Exists("text:/^A whole URL/") {
		t.Fatal("URLs that Cloudflare refuses can be sent")
	}
	fill(app, "item-source", "Example.com/old")
	fill(app, "item-target", "https://example.com/new")
	app.Press("id:item-status")
	app.Press("role:option >> text:308")
	app.Press("id:subpaths")
	app.WaitFor("id:keep-path", wait)
	app.Press("id:item-form-submit")
	app.WaitForGone("id:item-form", wait)
	app.WaitFor("id:item >> text:example.com/old", wait)
	l := find(t, c, "uk_offers")
	want := lists.Redirect{Target: "https://example.com/new", Status: 308, Subpaths: true, KeepPath: true}
	if got := items(t, c, l, "example.com/old"); len(got) != 1 || got[0].Redirect != want {
		t.Errorf("the redirect is %+v", got)
	}

	app.Press("id:item >> text:example.com/old")
	app.WaitUntil(wait, func() bool { return app.Find("id:item-target").Text == want.Target })
	fill(app, "item-target", "https://example.com/newer")
	app.Press("id:keep-query")
	app.Type("id:item-comment", "Spring")
	// Meanwhile someone else changes the same redirect, which is not lost.
	id := items(t, c, l, "example.com/old")[0].ID
	if err := c.Update(t.Context(), cftest.AccountID, l.ID, l.Kind, id, func(i *lists.Item) error { i.Redirect.Status = 302; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:item-form-submit")
	app.WaitFor("id:item-form-error", wait)
	// Closing the dialog loads what is there now.
	app.Press("id:item-form-cancel")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:item >> text:example.com/old")
	app.Type("id:item-comment", "Spring")
	app.Press("id:item-form-submit")
	app.WaitForGone("id:item-form", wait)
	if got := items(t, c, l, "example.com/old")[0]; got.Redirect.Status != 302 || got.Comment != "Spring" {
		t.Errorf("the redirect is %+v", got)
	}
}

// TestWildcard has a wildcard mean its domain too.
func TestWildcard(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	app := start(t, s.Session(), 900)
	open(t, app, "partner_hosts")
	if !app.Exists("text:*.example.org, example.org") {
		t.Errorf("a wildcard that means its domain too does not say so: %v", app.Texts())
	}
	app.Press("id:item >> text:*.partners.example.net")
	app.Press("id:apex")
	app.Press("id:item-form-submit")
	app.WaitForGone("id:item-form", wait)
	if got := items(t, c, find(t, c, "partner_hosts"), "partners"); !got[0].Apex {
		t.Errorf("the hostname is %+v", got[0])
	}
	app.WaitUntil(wait, func() bool { return app.Exists("id:item >> text:status.example.net") })
	app.Press("id:item >> text:status.example.net")
	if app.Exists("id:apex") {
		t.Error("a hostname without a wildcard has the setting too")
	}
}

// TestSwitch turns a list of redirects on and off, by the rule another program made when there is one.
func TestSwitch(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	if _, err := c.Create(t.Context(), cftest.AccountID, lists.List{Name: "fresh", Kind: lists.Redirects}); err != nil {
		t.Fatal(err)
	}
	of := func(name string) []lists.Rule {
		set, err := c.Rules(t.Context(), cftest.AccountID)
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(set.Rules, func(r lists.Rule) bool { return r.List != name })
	}
	app := start(t, s.Session(), 900)
	open(t, app, "uk_offers")
	app.WaitUntil(wait, func() bool { return app.Exists("id:rule-asks") && app.Enabled("id:redirecting") })
	if got := app.Find("id:rule-asks").Text; !strings.HasPrefix(got, "ip.src.country eq") {
		t.Errorf("the rule asks for %q", got)
	}
	before := of("uk_offers")[0]
	app.Press("id:redirecting")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:redirecting") })
	if now := of("uk_offers"); len(now) != 1 || !now[0].Enabled || now[0].Expression != before.Expression || now[0].Key != before.Key {
		t.Errorf("the rules are %+v", now)
	}
	app.Press("label:Back")
	app.WaitForGone("id:items", wait)

	app.Press("id:list >> text:fresh")
	app.WaitFor("id:no-items", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:redirecting") })
	app.Press("id:redirecting")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:redirecting") && len(of("fresh")) == 1 })
	if r := of("fresh")[0]; !r.Enabled || r.Expression != "http.request.full_uri in $fresh" {
		t.Errorf("the new rule is %+v", r)
	}
	if _, err := c.AddRule(t.Context(), cftest.AccountID, lists.Rule{Expression: `http.host eq "a.example.com" and http.request.full_uri in $fresh`, List: "fresh", Key: lists.FullURI}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:1 of 2 rules are on", wait)
	app.Press("id:show-rules")
	app.WaitUntil(wait, func() bool { return app.Exists("id:rule >> text:Old shop") })
}

// TestRules adds a rule, moves it to another list and deletes it.
func TestRulesTab(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	if _, err := c.Create(t.Context(), cftest.AccountID, lists.List{Name: "fresh", Kind: lists.Redirects}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s.Session(), 900)
	app.Press("id:tab-rules")
	app.WaitFor("id:rule >> text:Old shop", wait)
	app.Press("id:add-rule")
	app.WaitUntil(wait, func() bool { return app.Find("id:rule-expression").Text == "http.request.full_uri in $fresh" })
	app.Type("id:rule-name", "Mine")
	fill(app, "rule-expression", "true")
	if app.Enabled("id:rule-form-submit") || !app.Exists("id:expression-problem") {
		t.Fatal("an expression without the list can be sent")
	}
	fill(app, "rule-expression", `http.host eq "a.example.com" and raw.http.request.full_uri in $fresh`)
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	app.WaitFor("id:rule >> text:Mine", wait)
	app.Press("id:rule >> text:Mine")
	app.Press("id:rule-list")
	app.Press("role:option >> text:uk_offers")
	app.WaitUntil(wait, func() bool { return strings.HasSuffix(app.Find("id:rule-expression").Text, "in $uk_offers") })
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	set, err := c.Rules(t.Context(), cftest.AccountID)
	if err != nil || len(set.Rules) != 3 || set.Rules[2].List != "uk_offers" || set.Rules[2].Key != lists.RawFullURI || set.Rules[2].Expression != `http.host eq "a.example.com" and raw.http.request.full_uri in $uk_offers` {
		t.Fatalf("the rules are %+v, %v", set.Rules, err)
	}
	app.Press("label:Enable Mine")
	app.WaitUntil(wait, func() bool { return app.Enabled("label:Enable Mine") })
	app.Press("id:rule >> text:Mine")
	app.Press("id:rule-delete")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule >> text:Mine", wait)
}

// TestNoRules shows the tab of an account that never had a bulk redirect rule.
func TestNoRules(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 10003, "could not find entrypoint ruleset")
	})
	app := start(t, s.Session(), 900)
	app.Press("id:tab-rules")
	app.WaitFor("id:no-rules", wait)
}

// TestRuleWithoutLists does not take lists that are late or failed to load for an account without any.
func TestRuleWithoutLists(t *testing.T) {
	const all = "/rules/lists"
	s := late.New(cftest.Demo())
	held := s.Hold(http.MethodGet, all)
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return lists.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760))
	app.Press("id:tab-rules")
	app.WaitFor("id:rule", wait)
	if app.Enabled("id:add-rule") {
		t.Error("a rule can be added before the lists are there")
	}
	held.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:add-rule") })

	broken := cftest.Demo()
	broken.Handle("GET /accounts/{account}/rules/lists", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = nsgotest.Start(t, func(*core.Scope) core.Node { return lists.View{Session: broken.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760))
	app.WaitFor("id:failure", wait)
	app.Press("id:tab-rules")
	app.WaitFor("id:rule", wait)
	app.Press("id:add-rule")
	app.WaitFor("text:/lacks the permission/", wait)
}

// TestTrouble shows a list whose rules cannot be read, and says why nothing loads without the permission for lists.
func TestTrouble(t *testing.T) {
	s := cftest.Demo()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s.Handle("GET /accounts/{account}/rulesets/phases/{phase}/entrypoint", refuse)
	app := start(t, s.Session(), 900)
	open(t, app, "old_shop")
	app.WaitFor("id:trouble", wait)
	if app.Enabled("id:redirecting") {
		t.Error("the redirects can be turned on without knowing whether they are")
	}
	s.Handle("GET /accounts/{account}/rules/lists/{list}/{part}", refuse)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:failure", wait)
	if !app.Exists("id:retry") {
		t.Error("nothing asks for the items again")
	}
}

// TestOldAnswer keeps an added item when an answer from before it comes last.
func TestOldAnswer(t *testing.T) {
	s := late.New(cftest.Demo())
	app := start(t, s.Session(), 900)
	open(t, app, "office_ips")
	app.Press("label:Select 198.51.100.4")
	old := s.Hold(http.MethodGet, "/items")
	app.Press("id:delete-items")
	app.WaitFor("id:confirm", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	old.Given()
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	app.WaitForGone("id:item >> text:198.51.100.4", wait)
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if app.Exists("id:item >> text:198.51.100.4") {
		t.Error("the older answer brought a deleted address back")
	}
}

// TestPhone finds everything within a narrow window, and says a row in full.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width)
	within := func(ids ...string) {
		t.Helper()
		app.Advance(time.Second)
		for _, id := range ids {
			if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%s stands from %v for %v points", id, b.Origin.X, b.Size.Width)
			}
		}
	}
	within("add", "refresh", "search")
	app.Press("id:add")
	within("list-name", "list-kind", "list-description", "list-form-cancel", "list-form-submit")
	app.Press("id:list-form-cancel")
	app.Press("id:list >> text:old_shop")
	app.WaitFor("id:count", wait)
	within("add-items", "more", "redirecting", "search", "count")
	app.Press("label:Select shop.example.com/sale")
	within("select-all", "clear-selection", "delete-items")
	app.Press("id:clear-selection")
	app.Press("id:item >> text:shop.example.com/sale")
	within("item-target", "item-status", "keep-query", "item-comment", "item-delete", "item-form-cancel", "item-form-submit")
	app.Press("id:item-form-cancel")
	app.Press("id:more")
	app.Press("id:import")
	within("adding-text", "choose-file", "adding-form-submit")
	app.Press("id:adding-form-cancel")
	app.Press("label:Back")
	app.WaitForGone("id:items", wait)
	app.Press("id:tab-rules")
	app.WaitFor("id:rule", wait)
	within("add-rule", "rule-enabled >> nth=0")
	app.Press("id:rule >> text:uk_offers")
	within("rule-name", "rule-list", "rule-expression", "rule-delete", "rule-form-cancel", "rule-form-submit")
}

// TestLabels has every row and control say what it is.
func TestLabels(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900)
	row := func(list, text string) string {
		t.Helper()
		for _, v := range app.Query("id:" + list + " >> role:button") {
			if strings.HasPrefix(v.Props.Label, text) {
				return v.Props.Label
			}
		}
		t.Fatalf("no row begins with %q", text)
		return ""
	}
	if got := row("list", "office_ips"); !strings.Contains(got, "Content 4 addresses") || !strings.Contains(got, "Rules 2") {
		t.Errorf("a list is called %q", got)
	}
	app.Press("id:tab-rules")
	app.WaitFor("id:rule", wait)
	if got := row("rule", "Old shop"); !strings.HasSuffix(got, "Enabled On") {
		t.Errorf("a rule is called %q", got)
	}
	app.Press("id:tab-lists")
	open(t, app, "old_shop")
	if got := row("item", "shop.example.com/sale"); !strings.Contains(got, "Target URL https://example.com/shop/spring") || !strings.Contains(got, "Status 302") {
		t.Errorf("a redirect is called %q", got)
	}
	for _, label := range []string{"Search URLs", "Redirect visitors", "Select shop.example.com/sale", "More"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %q", label)
		}
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		dark  []bool
	}{"": {900, nil}, "phone-": {390, nil}, "dark-": {900, []bool{true}}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.dark...)
			shot := func(what string) {
				app.Advance(time.Second)
				app.Screenshot(name + what)
			}
			shot("lists")
			app.Press("id:add")
			shot("create")
			app.Press("id:list-form-cancel")
			app.Press("id:tab-rules")
			app.WaitFor("id:rule", wait)
			shot("rules")
			app.Press("id:rule >> text:uk_offers")
			shot("rule")
			app.Press("id:rule-form-cancel")
			app.Press("id:tab-lists")
			open(t, app, "office_ips")
			shot("addresses")
			app.Press("id:add-items")
			app.Type("id:adding-text", "203.0.113.7\n198.51.100.0/24, Lisbon")
			shot("add")
			app.Press("id:adding-form-cancel")
			app.Press("id:confirm-action")
			app.WaitForGone("id:adding-form", wait)
			app.Press("label:Select 192.0.2.17")
			shot("selected")
			app.Press("id:clear-selection")
			app.Press("label:Back")
			app.WaitForGone("id:items", wait)
			open(t, app, "old_shop")
			shot("redirects")
			app.Press("id:item >> text:shop.example.com/sale")
			shot("redirect")
			app.Press("id:item-form-cancel")
			app.Press("id:more")
			app.Press("id:import")
			shot("import")
		})
	}
}
