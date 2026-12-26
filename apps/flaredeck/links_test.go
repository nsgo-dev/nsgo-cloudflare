package main

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestLinkRoundTrip(t *testing.T) {
	for _, l := range []link{
		{account: cftest.AccountID, place: console.Place{Service: "workers"}},
		{account: cftest.AccountID, place: console.Place{Service: "r2", Item: "eu/acme-customer-records"}},
		{account: cftest.AccountID, place: console.Place{Service: "workersai", Item: "@cf/meta/llama-3.3-70b-instruct-fp8-fast"}},
		{account: cftest.AccountID, place: console.Place{Service: "zones", Item: cftest.ZoneID, Page: "dns"}},
		{account: cftest.AccountID, place: console.Place{Service: "webanalytics", Item: "ein Name mit % und ?"}},
	} {
		address := linkTo(l.account, l.place)
		if got, ok := parseLink(address); !ok || got != l {
			t.Errorf("%s leads to %+v, want %+v", address, got, l)
		}
	}
	for _, address := range []string{"", "flaredeck://", "flaredeck://x", "https://example.com/workers", "flaredeck://a/b/c/d/e", "flaredeck://a/%zz", "javascript:alert(1)",
		"flaredeck://a/pages/%2E%2E%2F%2E%2E%2Fother", "flaredeck://a/pages/..", "flaredeck://a/r2/eu%2F.", "https://dash.cloudflare.com/" + cftest.AccountID + "/r2/default/buckets/%2E%2E"} {
		if l, ok := parseLink(address); ok {
			t.Errorf("%q leads to %+v", address, l)
		}
	}
}

// TestOpenLink follows links to a page of the app's demo: its own, one of the dashboard's, one to nothing it has, and one to an account out of reach.
func TestOpenLink(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := desktopApp(t, core.OSLinux, width)
		app.WaitFor("id:connect", 5*time.Second)
		// It waits for somebody to sign in.
		app.OpenLinks(linkTo("", console.Place{Service: "d1", Item: cftest.D1DatabaseID}))
		app.Press("id:demo")
		app.WaitFor("id:database", 5*time.Second)
		app.OpenLinks("https://dash.cloudflare.com/" + cftest.AccountID + "/example.com/dns/records")
		app.WaitFor("text:/192.0.2.24/", 5*time.Second)
		app.OpenLinks(linkTo(cftest.AccountID, console.Place{Service: "nothing"}))
		app.WaitFor("text:This link leads to no page of Flaredeck.", 5*time.Second)
		app.OpenLinks(linkTo("0123456789abcdef0123456789abcdef", console.Place{Service: "workers"}))
		app.WaitFor("text:/does not reach/", 5*time.Second)
		if !app.Exists("text:/192.0.2.24/") {
			t.Error("a link that leads nowhere took the page away")
		}
		app.OpenLinks(linkTo("f037e56e89293a057740de681ac9abbe", console.Place{Service: "workers"}))
		app.WaitFor("id:workers", 5*time.Second)
	}
}

// TestOpenLinkUnsaved asks before a link takes a form away.
func TestOpenLinkUnsaved(t *testing.T) {
	app := desktopApp(t, core.OSLinux, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:service-tokens", 5*time.Second)
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	to := linkTo(cftest.AccountID, console.Place{Service: "workers", Item: "acme-api"})
	app.OpenLinks(to)
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:form-name") {
		t.Fatal("the form went although the user stayed")
	}
	app.OpenLinks(to)
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:worker", 5*time.Second)
}

// TestOpenLinkHere shows the page of a link that a phone has the sidebar over.
func TestOpenLinkHere(t *testing.T) {
	app := demo(t, nil, 360)
	to := linkTo(cftest.AccountID, console.Place{Service: "queues"})
	for range 2 {
		app.OpenLinks(to)
		app.WaitFor("id:leave", 5*time.Second)
		app.WaitFor("id:queues", 5*time.Second)
		app.Press("id:leave")
		app.WaitForGone("id:leave", 5*time.Second)
	}
}

// late answers one request for the accounts, the next after holding is set, once let is closed.
type late struct {
	http.RoundTripper
	holding    atomic.Bool
	asked, let chan struct{}
}

func (l *late) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/accounts") && l.holding.CompareAndSwap(true, false) {
		close(l.asked)
		<-l.let
	}
	return l.RoundTripper.RoundTrip(r)
}

// TestOpenLinkLast follows the last of two links, though the account of the first takes longer to look for.
func TestOpenLinkLast(t *testing.T) {
	t.Setenv(tokenVariable, "")
	slow := &late{RoundTripper: cftest.Demo(), asked: make(chan struct{}), let: make(chan struct{})}
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		open(app, session.Config{HTTPClient: &http.Client{Transport: slow}}, app.Secrets())
	}, nsgotest.Size(1120, 720), nsgotest.Secrets(map[string]string{secretAccount: `{"token":"` + cftest.Token + `"}`}))
	app.WaitFor("id:service-queues", 5*time.Second)
	slow.holding.Store(true)
	app.OpenLinks(linkTo("f037e56e89293a057740de681ac9abbe", console.Place{Service: "workers"}))
	select {
	case <-slow.asked:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing looks for the account")
	}
	app.OpenLinks(linkTo(cftest.AccountID, console.Place{Service: "d1"}))
	app.WaitFor("id:database-"+cftest.D1DatabaseID, 5*time.Second)
	close(slow.let)
	for range 50 {
		time.Sleep(10 * time.Millisecond)
		app.Settle()
		if !app.Exists("id:database-" + cftest.D1DatabaseID) {
			t.Fatal("the link before it took over")
		}
	}
}

// TestCopyLink copies the link of the page that shows, by the page's menu and the application's, and opens it from there again.
func TestCopyLink(t *testing.T) {
	app := desktopApp(t, core.OSMacOS, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	if !item(t, app, "Go", "Copy link to this page").Disabled {
		t.Error("the sign-in page has a link")
	}
	app.Press("id:demo")
	app.WaitFor("id:service-workers", 5*time.Second)
	app.Press("id:service-workers")
	app.WaitFor("id:script-acme-api", 5*time.Second)
	app.Press("id:script-acme-api")
	app.WaitFor("id:worker", 5*time.Second)
	want := linkTo(cftest.AccountID, console.Place{Service: "workers", Item: "acme-api"})
	app.Press("id:worker >> id:more")
	app.WaitFor("id:copy-link", 5*time.Second)
	app.Press("id:copy-link")
	app.WaitUntil(5*time.Second, func() bool { return app.Clipboard == want })
	app.ChooseMenu("Go", "Websites")
	app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
	app.ChooseMenu("Go", "Open copied link")
	app.WaitFor("id:worker", 5*time.Second)
	app.ChooseMenu("Go", "Copy link to this page")
	app.WaitUntil(5*time.Second, func() bool { return app.Clipboard == want })
}

// TestLastPlace starts where the last launch left, at the item too, and not at that of a sign-in given up.
func TestLastPlace(t *testing.T) {
	keys := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), keys, nil, 1120)
	app.WaitFor("id:service-workers", 5*time.Second)
	app.Press("id:service-workers")
	app.WaitFor("id:script-acme-api", 5*time.Second)
	app.Press("id:script-acme-api")
	app.WaitFor("id:worker", 5*time.Second)
	app.Settle()
	next := launch(t, twoPeople(), keys, storedBy(app), 1120)
	next.WaitFor("id:worker", 5*time.Second)
	next.Press("id:settings")
	next.WaitFor("id:sign-out", 5*time.Second)
	next.Press("id:sign-out")
	next.WaitFor("id:connect", 5*time.Second)
	if stored := storedBy(next)["console.place"]; stored != stores(`{"service":"workers"}`) {
		t.Errorf("after signing out the place is %s", stored)
	}
}

// TestLookLink saves how a page's menu with its link looks, and a link that leads out of reach, as TestLook does.
func TestLookLink(t *testing.T) {
	for name, width := range map[string]core.Points{"link": 1120, "link-phone": 360} {
		app := desktopApp(t, core.OSLinux, width)
		app.WaitFor("id:connect", 5*time.Second)
		app.OpenLinks(linkTo(cftest.AccountID, console.Place{Service: "workers", Item: "acme-api"}))
		app.Press("id:demo")
		app.WaitFor("id:worker", 5*time.Second)
		app.Press("id:worker >> id:more")
		app.WaitFor("id:copy-link", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(name)
		app.Back()
		app.OpenLinks(linkTo("0123456789abcdef0123456789abcdef", console.Place{Service: "workers"}))
		app.WaitFor("id:notice", 5*time.Second)
		app.Advance(time.Second)
		fits(t, app, width)
		app.Screenshot(name + "-elsewhere")
	}
}
