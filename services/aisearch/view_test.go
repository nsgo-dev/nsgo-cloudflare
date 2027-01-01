package aisearch_test

import (
	"io"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 5 * time.Second
	// long is enough for a sync to end, which the page looks for less and less often.
	long    = 30 * time.Second
	website = "id:instance >> text:acme-docs"
	bucket  = "id:instance >> text:support-assistant"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return aisearch.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// open starts the view in English with an instance's page at one of its tabs.
func open(t *testing.T, s *session.Session, width core.Points, row, tab string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, "en-US", false)
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitFor("id:instance-page", wait)
	app.WaitFor("id:count-completed", wait)
	app.Press("id:tab-" + tab)
	return app
}

func send(app *nsgotest.App, text string) {
	app.Type("id:composer-input", text)
	app.Press("text:Send")
}

// TestCreateWebsite holds what cannot be sent, says in words why Cloudflare refuses, and follows the first sync of what it made.
func TestCreateWebsite(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	app.Press("id:create")
	app.WaitFor("id:instance-form", wait)
	app.Press("id:source-website")
	app.Type("id:instance-name", "Acme Shop")
	app.Type("id:website", "no address")
	app.WaitFor("role:alert Up to 64 lowercase letters, digits and _, with single hyphens between them", wait)
	if app.Enabled("id:instance-form-submit") {
		t.Fatal("a name with spaces can be created")
	}
	app.Clear("id:instance-name")
	app.Type("id:instance-name", "acme-docs")
	if app.Enabled("id:instance-form-submit") {
		t.Fatal("what is no address can be created")
	}
	for _, c := range [][3]string{
		{"acme-docs", "example.com", "This namespace already has an instance with this name."},
		{"acme-shop", "https://example.net/shop", "The website's domain is not on this account."},
		{"acme-shop", "https://acme-shop.example", "The website has no sitemap that AI Search can find. Find its pages by links as well."},
	} {
		app.Clear("id:instance-name")
		app.Type("id:instance-name", c[0])
		app.Clear("id:website")
		app.Type("id:website", c[1])
		app.Press("id:instance-form-submit")
		app.WaitFor("text:"+c[2], wait)
	}
	app.Press("id:discovery")
	app.Press("id:discovery-links")
	app.Press("id:instance-form-submit")
	app.WaitFor("id:instance-page", wait)
	app.WaitFor("text:https://acme-shop.example", wait)
	app.WaitFor("id:last-sync >> text:Under way", wait)
	app.WaitFor("id:count-queued >> text:3", wait)
	if app.Enabled("id:sync") {
		t.Fatal("a sync can start while one goes on")
	}
	app.WaitForGone("id:last-sync >> text:Under way", long)
	app.WaitFor("id:count-completed >> text:3", wait)
	app.WaitForGone("id:count-queued", wait)
	app.Press("label:Back")
	app.WaitFor("id:instance-acme-shop", wait)
}

// TestCreateBucket picks a bucket in a jurisdiction, and sends which.
func TestCreateBucket(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	var body string
	s.Handle("POST "+instancePath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Refuse(http.StatusBadRequest, 7012, "ai_search_instance_invalid_token")
	})
	app.Press("id:create")
	app.Type("id:instance-name", "records")
	if app.Enabled("id:instance-form-submit") {
		t.Fatal("an instance without a bucket can be created")
	}
	app.WaitUntil(wait, func() bool {
		app.Press("id:bucket")
		return app.Exists("id:bucket-acme-customer-records")
	})
	app.Press("id:bucket-acme-customer-records")
	if app.Exists("id:no-token") {
		t.Fatal("an account with a service token is told to get one")
	}
	app.Press("id:instance-form-submit")
	app.WaitFor("id:instance-form-error", wait)
	app.WaitFor("text:/needs a service token to read R2/", wait)
	if want := `{"id":"records","source":"acme-customer-records","source_params":{"r2_jurisdiction":"eu"},"type":"r2"}`; body != want {
		t.Fatalf("sent %s", body)
	}
}

// TestCreateUnread asks for the bucket's name where the token cannot list them, and says what an account without a service token lacks.
func TestCreateUnread(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/r2/buckets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	s.Handle("GET /accounts/{account}/ai-search/tokens", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	app.Press("id:create")
	app.WaitFor("id:no-token", wait)
	app.WaitFor("id:bucket-name", wait)
	app.Type("id:instance-name", "backups")
	app.Type("id:bucket-name", "acme-backups")
	app.Press("id:instance-form-submit")
	app.WaitFor("id:instance-page", wait)
	app.WaitFor("text:acme-backups", wait)
}

// TestFailedItems goes from the count of failures to them, shows what went wrong with one, and has it indexed again.
func TestFailedItems(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900, website, "overview")
	app.WaitFor("id:count-error >> text:2", wait)
	app.Press("id:count-error")
	app.WaitFor("text:2 items", wait)
	app.WaitFor("id:item >> text:blocked_by_turnstile", wait)
	app.Press("id:item >> text:http_5xx")
	app.WaitFor("id:item-info >> text:https://docs.example.com/status/history", wait)
	app.WaitFor("id:event >> text:The server answered 503 Service Unavailable", wait)
	app.Press("id:index-again")
	app.WaitForGone("id:item-info", wait)
	app.WaitFor("text:1 item", wait)
	app.Press("id:status")
	app.Press("id:status-queued")
	app.WaitFor("id:item >> text:https://docs.example.com/status/history", wait)
}

func TestItemList(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900, website, "items")
	app.WaitFor("text:50 of 60 items", wait)
	app.Press("id:load-more")
	app.WaitFor("text:60 items", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitForGone("id:loading", wait)
	app.WaitFor("text:60 items", wait)
	app.Type("id:search", "refunds")
	app.WaitFor("text:1 item", wait)
	app.Type("id:search", " of nothing")
	app.WaitFor("id:no-item-match", wait)
}

// TestSyncView follows a sync until its items are in, and says in words that the next one comes too soon.
func TestSyncView(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), 900, website, "overview")
	app.WaitFor("id:count-outdated", wait)
	app.WaitUntil(wait, func() bool { return len(app.Query("id:job")) == 5 })
	if !app.Exists("id:state >> text:Ready") || !app.Exists("id:job >> text:Scheduled · Completed") || !app.Exists("id:job >> text:2 min 20 sec") {
		t.Fatal("the state and the syncs are not in words")
	}
	app.Press("id:sync")
	app.WaitFor("id:last-sync >> text:Under way", wait)
	app.WaitForGone("id:last-sync >> text:Under way", long)
	app.WaitForGone("id:count-outdated", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:sync") })
	app.Press("id:sync")
	app.WaitFor("text:The last sync began less than 30 seconds ago. Try again in a moment.", wait)
}

// TestSyncUnlisted sees a sync end that is on no page the list was read to.
func TestSyncUnlisted(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), 900, website, "overview")
	app.WaitUntil(wait, func() bool { return len(app.Query("id:job")) == 5 })
	s.Handle("GET "+instancePath+"/{instance}/jobs", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "old", "source": "schedule", "started_at": "2026-01-01T00:00:00Z", "ended_at": "2026-01-01T00:01:00Z", "end_reason": "completed"}})
	})
	s.Handle("GET "+instancePath+"/{instance}/jobs/{job}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("job"), "source": "user", "started_at": "2026-12-20T09:00:00Z", "ended_at": "2026-12-20T09:01:00Z", "end_reason": "completed"})
	})
	app.Press("id:sync")
	app.WaitFor("id:last-sync >> text:Under way", wait)
	app.WaitForGone("id:last-sync >> text:Under way", long)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:sync") })
}

// TestUploads has nothing to sync for an instance that only holds what was uploaded to it.
func TestUploads(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), 900, "id:instance >> text:staff-handbook", "overview")
	app.WaitFor("text:Uploaded files", wait)
	app.WaitFor("text:Cloudflare's default", wait)
	if app.Exists("id:sync") || app.Exists("id:last-sync") || slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.Contains(r, "/jobs") }) {
		t.Fatal("an instance without a source can be synced")
	}
}

func TestNamespaces(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	app.WaitFor("id:instance >> text:Paused", wait)
	app.WaitFor("id:namespace", wait)
	app.Press("id:namespace")
	app.Press("id:namespace-customers")
	app.WaitFor("id:instance >> text:northwind", wait)
	app.WaitForGone(website, wait)
	app.Type("id:search", "docs")
	app.WaitFor("id:no-match", wait)
}

// TestNamespaceGone goes back to the default namespace when the chosen one was deleted elsewhere.
func TestNamespaceGone(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:namespace", wait)
	app.Press("id:namespace")
	app.Press("id:namespace-customers")
	app.WaitFor("id:instance >> text:northwind", wait)
	s.Handle("GET /accounts/{account}/ai-search/namespaces", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"name": "default"}})
	})
	s.Handle("GET "+instancePath, func(r *cftest.Request) cftest.Response {
		if r.PathValue("namespace") != "default" {
			return cftest.Refuse(http.StatusNotFound, 7063, "namespace_not_found")
		}
		return cftest.Page(r, []map[string]any{{"id": "acme-docs", "type": "web-crawler", "source": "https://docs.example.com"}})
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor(website, wait)
	app.WaitForGone("id:namespace", wait)
}

func TestDeleteView(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900, bucket, "overview")
	app.Press("id:instance-page >> id:more")
	app.WaitFor("id:delete-instance", wait)
	app.Press("id:delete-instance")
	if app.Enabled("id:confirm-action") {
		t.Fatal("an instance goes without its name")
	}
	app.Type("id:confirm-name", "support-assistant")
	app.Press("id:confirm-action")
	app.WaitForGone("id:instance-page", wait)
	app.WaitForGone(bucket, wait)
	app.WaitFor(website, wait)
}

// TestChatView answers from passages that open, and sends the turns before with the next question.
func TestChatView(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), 900, website, "playground")
	app.WaitFor("id:blank", wait)
	send(app, "How do returns work?")
	app.WaitFor("id:run-summary", wait)
	app.WaitFor("text:/free for 30 days/ >> nth=0", wait)
	if n := len(app.Query("id:chunk")); n != 2 {
		t.Fatalf("%d sources", n)
	}
	app.WaitFor("label:https://docs.example.com/returns, 62.0%", wait)
	app.Press("label:https://docs.example.com/returns, 62.0%")
	app.WaitFor("id:chunk-info >> text:/Items made to order cannot be returned/", wait)
	app.Press("id:chunk-info-close")
	app.WaitForGone("id:chunk-info", wait)

	var sent string
	s.Handle("POST "+instancePath+"/{instance}/chat/completions", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Raw("text/event-stream", []byte("data: {\"choices\":[{\"delta\":{\"content\":\"Second answer\"}}]}\n\ndata: [DONE]\n\n"))
	})
	send(app, "And refunds?")
	app.WaitFor("text:Second answer", wait)
	if !strings.HasPrefix(sent, `{"messages":[{"role":"user","content":"How do returns work?"},{"role":"assistant","content":"**In short:** Returns`) || !strings.HasSuffix(sent, `{"role":"user","content":"And refunds?"}],"stream":true}`) {
		t.Fatalf("sent %s", sent)
	}

	// The answers are there after a look at the list.
	app.Press("label:Back")
	app.WaitForGone("id:instance-page", wait)
	app.Press(website)
	app.WaitFor("id:tab-playground", wait)
	app.Press("id:tab-playground")
	app.WaitFor("text:Second answer", wait)
	app.Press("id:clear")
	app.Press("id:confirm-action")
	app.WaitFor("id:blank", wait)
}

func TestSearchView(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900, website, "playground")
	app.Press("id:mode-search")
	send(app, "shipping costs")
	app.WaitFor("id:chunk >> text:https://docs.example.com/shipping", wait)
	if app.Exists("id:answer") {
		t.Fatal("a search has an answer")
	}
	send(app, "xyzzy")
	app.WaitFor("id:nothing-found", wait)
}

// TestStop ends an answer that is still coming and keeps what came.
func TestStop(t *testing.T) {
	s, h, w := hold(cftest.Demo())
	app := open(t, s, 900, website, "playground")
	send(app, "Count to a million")
	go func() {
		_, _ = io.WriteString(w, "event: chunks\ndata: [{\"id\":\"1\",\"text\":\"Numbers\",\"score\":0.5,\"item\":{\"key\":\"numbers.md\"}}]\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"One, two\"}}]}\n\n")
	}()
	app.WaitFor("text:/One, two/", wait)
	app.WaitFor("id:chunk >> text:numbers.md", wait)
	app.Press("text:Stop")
	app.WaitFor("id:run-stopped", wait)
	app.WaitFor("text:/One, two/", wait)
	select {
	case <-h.closed:
	case <-time.After(wait):
		t.Fatal("Stop keeps the connection")
	}
}

// TestRefusedRun says why there is no answer, and asks again on Retry.
func TestRefusedRun(t *testing.T) {
	s := cftest.Demo()
	const path = "POST " + instancePath + "/{instance}/chat/completions"
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := open(t, s.Session(), 900, website, "playground")
	send(app, "Hi")
	app.WaitFor("id:run-error", wait)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Raw("text/event-stream", []byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n"))
	})
	app.Press("id:run-actions >> role:button")
	app.WaitFor("text:Hello", wait)
	app.WaitFor("text:/^Cut short/", wait)
	app.WaitForGone("id:run-error", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	s.Handle("GET "+instancePath+"/{instance}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 7002, "ai_search_not_found")
	})
	app.Press(website)
	app.WaitFor("text:This instance has been deleted.", wait)

	none := cftest.Demo()
	none.Handle("GET "+instancePath, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app = start(t, none.Session(), 900, "en-US", false)
	app.WaitFor("id:no-instances", wait)
}

// TestUncounted says so for an instance that Cloudflare cannot count.
func TestUncounted(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+instancePath+"/{instance}/stats", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"degraded": true}) })
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(website, wait)
	app.Press(website)
	app.WaitFor("text:Too many to count", wait)
	if app.Exists("id:count-completed") {
		t.Fatal("an uncounted instance has counts")
	}
}

func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	app.WaitFor(website, wait)
	within("list", "id:search", "id:namespace", "id:create", "id:refresh")
	app.Press("id:create")
	within("create", "id:instance-name", "id:source-website", "id:bucket", "id:instance-form-submit")
	app.Press("id:source-website")
	within("create from a website", "id:website", "id:discovery", "id:instance-form-submit")
	for id, name := range map[string]string{"id:website": "网址", "id:instance-name": "名称"} {
		if got := app.Find(id).Props.Label; !strings.Contains(got, name) {
			t.Errorf("%s is called %q", id, got)
		}
	}
	app.Press("id:instance-form-cancel")
	app.WaitForGone("id:instance-form", wait)
	app.Press(website)
	within("instance", "id:sync", "id:more", "id:refresh", "id:tab-playground", "id:count-error", "id:last-sync")
	if got := app.Find("id:count-error").Props.Label; got != "失败, 2" && got != "失败，2" {
		t.Errorf("the failed items are called %q", got)
	}
	app.Press("id:tab-items")
	within("items", "id:search", "id:status", "id:item >> role:button >> nth=0", "id:load-more")
	app.Press("id:item >> text:http_5xx")
	within("item", "id:item-problem", "id:index-again", "id:item-info-close")
	app.Press("id:item-info-close")
	app.WaitForGone("id:item-info", wait)
	app.Press("id:tab-playground")
	within("playground", "id:composer-input", "id:mode-search")
	app.Type("id:composer-input", "How do returns work?")
	app.Press("text:发送")
	within("answer", "id:run-summary", "id:answer", "id:chunk >> nth=0", "id:clear", "id:sync")
}

func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			dialog := func(picture, close string) {
				shoot(picture)
				app.Press("id:" + close)
				app.WaitForGone("id:"+close, wait)
			}
			app.WaitFor(website, wait)
			app.WaitFor("id:namespace", wait)
			shoot("instances")
			app.Press("id:create")
			app.Type("id:instance-name", "acme-help")
			shoot("create-bucket")
			app.Press("id:source-website")
			app.Type("id:website", "https://example.com")
			dialog("create-website", "instance-form-cancel")
			app.Press(website)
			app.WaitFor("id:count-error", wait)
			app.WaitFor("id:job >> nth=0", wait)
			shoot("instance")
			app.Press("id:tab-items")
			app.WaitFor("id:item >> nth=0", wait)
			shoot("items")
			app.Press("id:item >> text:http_5xx")
			app.WaitFor("id:event >> nth=0", wait)
			dialog("item", "item-info-close")
			app.Press("id:tab-playground")
			app.WaitFor("id:composer-input", wait)
			app.Type("id:composer-input", "How do returns work?")
			app.Press("text:/^(Send|发送)$/")
			app.WaitFor("id:run-summary", wait)
			shoot("chat")
			app.Press("id:chunk >> nth=0")
			dialog("passage", "chunk-info-close")
			app.Press("id:mode-search")
			app.Type("id:composer-input", "free shipping and returns")
			app.Press("text:/^(Send|发送)$/")
			app.WaitFor("id:run-2 >> id:run-summary", wait)
			shoot("search")
		})
	}
}
