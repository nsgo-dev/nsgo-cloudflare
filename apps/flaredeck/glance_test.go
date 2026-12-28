package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/widget"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// glanced is the app with its widget, in the width of a phone.
func glanced(t *testing.T, d *doorman, r http.RoundTripper, k keychain, stored map[string]string) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	kept := map[string]string{"console.place": queues}
	for name, v := range stored {
		kept[name] = v
	}
	return nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: r}}, k) }, nsgotest.Size(360, 720), nsgotest.Storage(kept), nsgotest.Widgets(true),
		nsgotest.Environment(environmentOf(core.LifecycleActive)), func(a *nsgotest.App) {
			a.DeviceCredentialAvailable = true
			a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
		})
}

// wordsOf is what a widget's view says, and whether it tells its age.
func wordsOf(v widget.View) (words []string, aged bool) {
	var children []widget.View
	switch v := v.(type) {
	case widget.Text:
		return []string{v.Content}, false
	case widget.Date:
		return nil, v.Format == widget.Relative && !v.Time.IsZero()
	case widget.Column:
		children = v.Children
	case widget.Row:
		children = v.Children
	}
	for _, c := range children {
		more, old := wordsOf(c)
		words, aged = append(words, more...), aged || old
	}
	return words, aged
}

// reads waits until the widget says all of want, and returns the whole of it.
func reads(t *testing.T, app *nsgotest.App, want ...string) string {
	t.Helper()
	var text string
	app.WaitUntil(5*time.Second, func() bool {
		all := app.Widgets()[glanceKind]
		if len(all) != 1 {
			return false
		}
		words, aged := wordsOf(all[0].View)
		text = strings.Join(words, "\n")
		return aged && !slices.ContainsFunc(want, func(s string) bool { return !strings.Contains(text, s) })
	})
	return text
}

// blank waits until the widget has nothing of an account.
func blank(app *nsgotest.App) {
	app.WaitUntil(5*time.Second, func() bool {
		all, said := app.Widgets()[glanceKind]
		return said && len(all) == 0
	})
}

// TestWidget has the numbers of the home page with their age, without names where the app locks, and nothing once the user has signed out.
func TestWidget(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := glanced(t, d, twoPeople(), oneSaved(), nil)
	names := []string{"Acme Labs", "home-lab, staging"}
	text := reads(t, app, append(names, "Last 24 hours", "Websites", "Workers", "requests · ", "server error", "2 tunnels lost connections")...)
	if strings.Contains(text, "Not everything") {
		t.Errorf("the widget misses something: %q", text)
	}
	if e := app.Widgets()[glanceKind][0]; e.URL != "flaredeck://"+cftest.AccountID+"/home" {
		t.Errorf("a tap opens %s", e.URL)
	}
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	pick(app, "lock-after", "After 5 minutes")
	app.WaitUntil(5*time.Second, func() bool {
		words, _ := wordsOf(app.Widgets()[glanceKind][0].View)
		text = strings.Join(words, "\n")
		return !strings.Contains(text, names[0])
	})
	if strings.Contains(text, names[1]) || !strings.Contains(text, "2 tunnels lost connections") {
		t.Errorf("with the lock on, the widget has %q", text)
	}
	pick(app, "lock-after", "Off")
	reads(t, app, names...)
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	blank(app)
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Settle()
	blank(app)
}

// TestWidgetAsks asks while the app is in front and open, and no more often than every quarter of an hour.
func TestWidgetAsks(t *testing.T) {
	onlyHeadless(t)
	d, r := &doorman{answer: core.BiometricCancelled}, &asked{people: twoPeople()}
	app := glanced(t, d, r, oneSaved(), map[string]string{"lock": stores("5")})
	app.WaitFor("id:unlock", 5*time.Second)
	if n := len(app.Widgets()); r.count() != 0 || n != 0 {
		t.Fatalf("before the unlocking the app asked %d times and changed %d widgets", r.count(), n)
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	if text := reads(t, app, "Last 24 hours"); strings.Contains(text, "Acme Labs") || r.count() != 1 {
		t.Fatalf("after %d requests the widget has %q", r.count(), text)
	}
	app.SetEnvironment(environmentOf(core.LifecycleBackground))
	app.SetEnvironment(environmentOf(core.LifecycleActive))
	app.Settle()
	if r.count() != 1 {
		t.Fatalf("coming back asked %d times", r.count())
	}
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.WaitFor("id:unlock", 5*time.Second)
	app.Advance(2 * glanceEvery)
	if r.count() != 1 {
		t.Fatalf("a locked app asked %d times", r.count())
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitUntil(5*time.Second, func() bool { return r.count() == 2 })
}

// TestWidgetHidden leaves out what the user has not in the sidebar, as the home page does.
func TestWidgetHidden(t *testing.T) {
	onlyHeadless(t)
	r := &asked{people: twoPeople()}
	app := glanced(t, &doorman{}, r, oneSaved(), map[string]string{"sidebar": stores(`{"hidden":["tunnels","zones"]}`)})
	text := reads(t, app, "Acme Labs", "Workers")
	if strings.Contains(text, "unnel") || strings.Contains(text, "Websites") || strings.Contains(text, "Not everything") || r.count() != 0 {
		t.Errorf("after asking for the tunnels %d times the widget has %q", r.count(), text)
	}
}

// TestWidgetRefused says what is missing, keeps the old numbers when there are no new ones, and has none of another account.
func TestWidgetRefused(t *testing.T) {
	onlyHeadless(t)
	p, refuse := twoPeople(), func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	p["acme-secret"].Handle("GET /accounts/{account}/cfd_tunnel", refuse)
	keys := oneSaved()
	app := glanced(t, &doorman{}, p, keys, nil)
	text := reads(t, app, "Acme Labs", "Websites", "Workers", "Not everything could be checked")
	if strings.Contains(text, "unnel") {
		t.Errorf("the widget has %q of tunnels that could not be read", text)
	}
	p["acme-secret"].HandleGraphQL("HomeTraffic", refuse)
	p["acme-secret"].HandleGraphQL("workersInvocationsAdaptive", refuse)
	app.Advance(glanceEvery)
	app.Settle()
	if now := reads(t, app, "Acme Labs"); now != text {
		t.Errorf("the widget has %q after nothing could be read", now)
	}
	choose(app, "id:add-sign-in")
	app.WaitFor("id:connect", 5*time.Second)
	app.Type("id:token", "side-secret")
	app.Press("id:connect")
	reads(t, app, "Side Projects", "2 tunnels lost connections")
}
