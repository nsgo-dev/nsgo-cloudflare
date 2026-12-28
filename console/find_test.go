package console_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// search opens the finder and types query.
func search(app *nsgotest.App, query string) {
	app.WaitFor("id:find-anything", wait)
	app.Press("id:find-anything")
	app.WaitFor("id:finder", wait)
	app.WaitForGone("id:finder-loading", wait)
	if query != "" {
		app.Type("id:finder", query)
	}
}

// named selects what the finder has under exactly this name.
func named(name string) string { return "role:option /^" + regexp.QuoteMeta(name) + "$/" }

// TestFind opens a service, a website's page and an item of each list the finder asks for, wide by the keys and on a phone by touch.
func TestFind(t *testing.T) {
	headless(t)
	for _, width := range []core.Points{1000, 360} {
		for _, c := range []struct{ query, option, page string }{
			{"turn", "Turnstile", "id:widgets"},
			{"example.com dns", "example.com · DNS", "text:/192.0.2.24/"},
			{"acme-api", "acme-api", "id:worker"},
			{"acme-docs", "acme-docs", "id:project >> id:menu"},
			{"acme-assets", "acme-assets", "id:objects"},
			{cftest.D1DatabaseID, "", "id:database >> id:menu"},
			{"sessions", "sessions", "id:keys"},
			{"newsletter", "newsletter", "id:queue-page"},
			{"office-g", "office-gateway", "id:tunnel-page"},
			{"https://dash.cloudflare.com/" + cftest.AccountID + "/r2/default/buckets/acme-assets", "Open acme-assets", "id:objects"},
		} {
			t.Run(c.query, func(t *testing.T) {
				t.Parallel()
				app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
				search(app, c.query)
				if width == 360 && c.option != "" {
					app.WaitFor(named(c.option), wait)
					app.Press(named(c.option))
				} else {
					app.WaitUntil(wait, func() bool { return len(app.Query("id:finder >> role:option")) > 0 })
					app.Key("enter")
				}
				app.WaitFor(c.page, wait)
				app.WaitForGone("id:finder", wait)
			})
		}
	}
}

// TestFindRequests asks for nothing before the finder opens, then once for each list, and for none that a service's own view has read.
func TestFindRequests(t *testing.T) {
	s := cftest.Demo()
	app := start(t, 1000, console.View{Session: s.Session(), Services: console.Services()})
	app.WaitFor("id:service-d1", wait)
	app.Press("id:service-d1")
	app.WaitFor("id:database-"+cftest.D1DatabaseID, wait)
	asked := func(path string) (n int) {
		for _, r := range s.Requests() {
			// Reading a list ends with a page that has nothing.
			if p, query, _ := strings.Cut(r, "?"); !strings.Contains("&"+query, "&page=2") && p == "GET /accounts/"+cftest.AccountID+path {
				n++
			}
		}
		return n
	}
	if n := asked("/queues"); n != 0 {
		t.Errorf("the queues were read %d times before anybody looked for one", n)
	}
	databases := asked("/d1/database")
	for range 2 {
		app.Key("mod+k")
		app.WaitFor("id:finder", wait)
		app.WaitForGone("id:finder-loading", wait)
		app.Back()
		app.WaitForGone("id:finder", wait)
	}
	if n := asked("/queues"); n != 1 {
		t.Errorf("the queues were read %d times", n)
	}
	if n := asked("/d1/database"); n != databases {
		t.Errorf("the databases were read %d times after their page had them", n-databases)
	}
}

// TestFindFailed names what could not be read, finds the rest all the same, and tries again when asked.
func TestFindFailed(t *testing.T) {
	s, fail := cftest.Demo(), true
	s.Handle("GET /accounts/{account}/queues", func(r *cftest.Request) cftest.Response {
		if fail {
			return cftest.Refuse(http.StatusBadRequest, 8000000, "An unknown error occurred")
		}
		return cftest.Page(r, []map[string]any{{"queue_id": "5e1f3c6f0e5c4c5a9d1b7a2f8c3e4d5a", "queue_name": "late-queue"}})
	})
	app := start(t, 360, console.View{Session: s.Session(), Services: console.Services()})
	search(app, "acme-api")
	app.WaitFor(named("acme-api"), wait)
	if text := app.WaitFor("id:finder-failed", wait).Text; text != "Could not load Queues" {
		t.Errorf("it says %q", text)
	}
	// The line above it moves the button as it goes.
	app.WaitForGone("id:finder-loading", wait)
	app.Post(func() { fail = false })
	app.Press("id:finder-retry")
	app.WaitForGone("id:finder-failed", wait)
	// In a window going back is Escape, which takes what is typed before it closes the finder.
	app.Clear("id:finder")
	app.Back()
	app.WaitForGone("id:finder", wait)
	search(app, "late")
	app.WaitFor("role:option late-queue", wait)
}

// TestFindRefused names what the token may not read, without offering to try again.
func TestFindRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/queues", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, 360, console.View{Session: s.Session(), Services: console.Services()})
	search(app, "acme-api")
	if text := app.WaitFor("id:finder-refused", wait).Text; text != "No access to Queues" {
		t.Errorf("it says %q", text)
	}
	if app.Exists("id:finder-failed") || app.Exists("id:finder-retry") {
		t.Error("a refusal can be tried again")
	}
}

// TestFindElsewhere switches to the account of a pasted address, and says so when that is out of reach.
func TestFindElsewhere(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
	search(app, "https://dash.cloudflare.com/0123456789abcdef0123456789abcdef/workers-and-pages")
	app.WaitFor("role:option /do not reach/", wait)
	app.Key("enter")
	if !app.Exists("id:finder") {
		t.Error("an account out of reach was opened")
	}
	app.Clear("id:finder")
	app.Back()
	app.WaitForGone("id:finder", wait)
	search(app, "https://dash.cloudflare.com/f037e56e89293a057740de681ac9abbe/workers-and-pages")
	app.WaitFor("role:option Open Workers", wait)
	app.Key("enter")
	app.WaitUntil(wait, func() bool { return app.Exists("id:account >> text:Side Projects") })
}

// TestFindUnsaved asks before the finder takes a form away.
func TestFindUnsaved(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
	walk(app, "id:service-tokens", "id:add", "id:form-name <- Deploys")
	search(app, "acme-api")
	app.WaitFor(named("acme-api"), wait)
	app.Press(named("acme-api"))
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:worker", wait)
}
