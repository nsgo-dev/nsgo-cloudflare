package tokens_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// slow has s do what a request of method says at once and gives its answer at release, unless the request is given up before that, as a network does.
type slow struct {
	s       *cftest.Server
	method  string
	arrived chan struct{}
	release chan struct{}
}

func (n slow) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := n.s.RoundTrip(r)
	if r.Method != n.method {
		return resp, err
	}
	n.arrived <- struct{}{}
	select {
	case <-n.release:
		return resp, err
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func startSlow(t *testing.T, s *cftest.Server, method string) (*nsgotest.App, slow) {
	t.Helper()
	n := slow{s, method, make(chan struct{}, 9), make(chan struct{})}
	ses := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: n}})
	return nsgotest.Start(t, func(*core.Scope) core.Node { return tokens.View{Session: ses, AccountID: cftest.AccountID} },
		nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})), n
}

func (n slow) wait(t *testing.T) {
	t.Helper()
	select {
	case <-n.arrived:
	case <-time.After(wait):
		t.Fatal("no request")
	}
}

// fill opens the form for a new token of the user's and makes it ready to send.
func fill(app *nsgotest.App, name string) {
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", name)
	app.Press("id:choose")
	app.WaitFor("label:D1 Read", wait)
	app.Press("label:D1 Read")
	app.Press("id:permissions-done")
	app.WaitForGone("id:permissions", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
}

// TestRollGivenUp shows the new value though the dialog was closed: the old one works no more, and Cloudflare gives the new one only this once.
func TestRollGivenUp(t *testing.T) {
	app, n := startSlow(t, cftest.Demo(), http.MethodPut)
	open(t, app, "DNS automation")
	app.Press("id:more")
	app.WaitFor("id:roll", wait)
	app.Press("id:roll")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	n.wait(t)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	close(n.release)
	app.WaitFor("id:value-dialog", wait)
}

// TestLeaveCreating shows the value of a token made though its form was left, and leaves the list in place.
func TestLeaveCreating(t *testing.T) {
	app, n := startSlow(t, cftest.Demo(), http.MethodPost)
	fill(app, "Left behind")
	app.Press("id:form-save")
	n.wait(t)
	app.Press("id:token-form >> label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:token-form", wait)
	close(n.release)
	app.WaitFor("id:value-dialog", wait)
	if !strings.HasPrefix(app.Find("id:value").Text, "cfut_") {
		t.Fatal("the dialog has no value")
	}
	app.Press("id:value-done")
	app.WaitFor("text:Left behind", wait)
}

// TestCreatedWhileChoosing leaves no form behind that would make the token again.
func TestCreatedWhileChoosing(t *testing.T) {
	app, n := startSlow(t, cftest.Demo(), http.MethodPost)
	fill(app, "Once")
	app.Press("id:form-save")
	n.wait(t)
	app.Press("id:choose.account")
	app.WaitFor("id:permissions", wait)
	close(n.release)
	app.WaitFor("id:value-dialog", wait)
	app.Press("id:value-done")
	app.WaitForGone("id:permissions", wait)
	app.WaitForGone("id:token-form", wait)
	app.WaitFor("text:Once", wait)
}

// TestSavedWhileLeaving closes the form once, though the question about leaving it is answered after it was saved.
func TestSavedWhileLeaving(t *testing.T) {
	app, n := startSlow(t, cftest.Demo(), http.MethodPut)
	open(t, app, "DNS automation")
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", " 2")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	n.wait(t)
	app.Press("id:token-form >> label:Back")
	app.WaitFor("id:confirm-action", wait)
	close(n.release)
	app.WaitForGone("id:token-form", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	time.Sleep(100 * time.Millisecond)
	if !app.Exists("id:token-page") {
		t.Fatal("the token's page went with its form")
	}
}

// TestLimitsNotKept says so when Cloudflare saves a token without the addresses the form showed, which leaves it open to all.
func TestLimitsNotKept(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Old laptop")
	app.Press("id:edit")
	app.WaitFor("id:form-allow", wait)
	id := named(t, tokens.NewClient(s.Session()), tokens.User, "Old laptop").ID
	s.Handle("PUT /user/tokens/{token}", func(r *cftest.Request) cftest.Response {
		body := map[string]any{}
		r.Decode(&body)
		delete(body, "condition")
		body["id"] = id
		return cftest.Result(body)
	})
	app.Type("id:form-allow", "192.0.2.9,")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("text:/did not keep/", wait)
	if app.Exists("text:Token saved") {
		t.Fatal("it is said to be saved as well")
	}
}

// TestNoExpiry has a word of its own in Chinese for a token without an end, beside that for one never used.
func TestNoExpiry(t *testing.T) {
	app := start(t, cftest.Demo(), look{locale: "zh-Hans"})
	app.WaitFor("text:永不过期 >> nth=0", wait)
	if app.Exists("text:从未") {
		t.Fatal("a token without an end is said to have never expired")
	}
	open(t, app, "Old laptop")
	app.WaitFor("id:token-page >> text:永不过期", wait)
}

// TestTypedLimit saves an address that was typed and never entered: left out, the token would be open to all while its form showed a limit.
func TestTypedLimit(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Old laptop")
	app.Press("id:edit")
	app.WaitFor("id:form-allow", wait)
	app.Type("id:form-name", " 2")
	app.Type("id:form-allow", "192.0.2.9")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("text:Token saved", wait)
	if made := named(t, tokens.NewClient(s.Session()), tokens.User, "Old laptop 2"); !slices.Equal(made.Allow, []string{"192.0.2.9/32"}) {
		t.Fatalf("saved %q", made.Allow)
	}
}
