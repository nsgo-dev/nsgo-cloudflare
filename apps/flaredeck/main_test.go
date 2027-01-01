package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

// onlyHeadless leaves t out of the runs in a window, where the system answers instead of the test: which system it is, who unlocks, whether the app is in front, and what its icon and widgets show.
func onlyHeadless(t *testing.T) {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("covered without a window")
	}
}

// notOnMac skips a test in a macOS window that needs why, which a window of Linux or Windows has, as a run without a window does.
func notOnMac(t *testing.T, why string) {
	t.Helper()
	if nsgotest.Target() == "macos" {
		t.Skip(why)
	}
}

// inactive is why a test does not run in a macOS window: what waits for the app to be active never comes.
const inactive = "a test's window on macOS leaves the user's app active"

// alone is App without the questions to Cloudflare's status page, which would go out to the network.
func alone(app *core.Scope) { open(app, session.Config{}, app.Secrets()) }

func TestDemo(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, alone, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Press("id:settings")
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
}

// TestLeaveUnsaved asks before signing out takes away what a page of the console holds.
func TestLeaveUnsaved(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, alone, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:service-tokens", 5*time.Second)
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	leave := func() {
		app.Press("id:settings")
		app.WaitFor("id:sign-out", 5*time.Second)
		app.Press("id:sign-out")
		app.WaitFor("id:confirm", 5*time.Second)
	}
	leave()
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:form-name") {
		t.Fatal("the form went although the user stayed")
	}
	leave()
	app.Press("id:confirm-action")
	app.WaitFor("id:connect", 5*time.Second)
}

// TestQuitUnsaved asks before quitting takes away what is not saved, unless the system ends the session.
func TestQuitUnsaved(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, alone, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:service-tokens", 5*time.Second)
	app.RequestQuit(false)
	if app.Quits != 1 || app.Exists("id:confirm") {
		t.Fatalf("with nothing to lose it quit %d times", app.Quits)
	}
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	app.RequestQuit(false)
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if app.Quits != 1 || !app.Exists("id:form-name") {
		t.Fatalf("it quit %d times although the user stayed", app.Quits)
	}
	app.RequestQuit(true)
	if app.Quits != 2 || app.Exists("id:confirm") {
		t.Fatalf("the end of the session waited: %d quits", app.Quits)
	}
	app.RequestQuit(false)
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return app.Quits == 3 })
}

// locked is a keychain that keeps what it has, and takes its time to answer.
type locked struct {
	mu     sync.Mutex
	kept   string
	calls  []string
	answer chan error
}

func (k *locked) call(name string) error {
	k.mu.Lock()
	k.calls = append(k.calls, name)
	k.mu.Unlock()
	return <-k.answer
}

func (k *locked) Get(string) (string, bool, error) { return k.kept, k.kept != "", nil }
func (k *locked) Set(string, string) error         { return k.call("set") }
func (k *locked) Delete(string) error              { return k.call("delete") }
func (k *locked) has(calls ...string) func() bool {
	return func() bool {
		k.mu.Lock()
		defer k.mu.Unlock()
		return slices.Equal(k.calls, calls)
	}
}

// TestStillKept signs out while the keychain is still storing: the deletion comes after it, and its failure shows.
func TestStillKept(t *testing.T) {
	t.Setenv(tokenVariable, "")
	fake, k := cftest.Demo(), &locked{answer: make(chan error)}
	app := nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: fake.Session().HTTPClient()}, k) }, nsgotest.Size(1120, 720), nsgotest.Locale("en-US"))
	app.WaitFor("id:connect", 5*time.Second)
	app.Type("id:token", cftest.Token)
	app.Press("id:connect")
	app.WaitFor("id:services", 5*time.Second)
	app.WaitUntil(5*time.Second, k.has("set"))
	app.Press("id:settings")
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	time.Sleep(20 * time.Millisecond)
	if !k.has("set")() {
		t.Fatal("the deletion does not wait for the storing before it")
	}
	k.answer <- nil
	app.WaitUntil(5*time.Second, k.has("set", "delete"))
	k.answer <- errors.New("the keyring is locked")
	app.WaitFor("id:notice >> text:/stays in the list.*the keyring is locked/", 5*time.Second)
	app.WaitFor("id:connect", 5*time.Second)
}

func TestKept(t *testing.T) {
	t.Setenv(tokenVariable, "")
	fake := cftest.Demo()
	var secrets core.Secrets
	run := func(app *core.Scope) {
		secrets = app.Secrets()
		open(app, session.Config{HTTPClient: fake.Session().HTTPClient()}, app.Secrets())
	}
	app := nsgotest.StartApp(t, run, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Type("id:token", cftest.Token)
	app.Press("id:connect")
	app.WaitFor("id:services", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool {
		kept, ok, _ := secrets.Get(secretAccount)
		return ok && strings.Contains(kept, cftest.Token)
	})
	if n := app.Storage().Keys(); slices.ContainsFunc(n, func(k string) bool { v, _ := app.Storage().GetItem(k); return strings.Contains(v, cftest.Token) }) {
		t.Fatal("the token is in plain storage")
	}
	app.Press("id:settings")
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { _, ok, _ := secrets.Get(secretAccount); return !ok })
}

func TestRestored(t *testing.T) {
	t.Setenv(tokenVariable, "")
	fake := cftest.Demo()
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		open(app, session.Config{HTTPClient: fake.Session().HTTPClient()}, app.Secrets())
	}, nsgotest.Size(1120, 720),
		nsgotest.Secrets(map[string]string{secretAccount: `{"token":"` + cftest.Token + `"}`}))
	app.WaitFor("id:services", 5*time.Second)
}

// TestLook saves how the app looks; only a run on a platform draws, as `nsgo test -target macos -run Look ./apps/flaredeck`.
func TestLook(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, alone, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Screenshot("sign-in")
	app.Press("id:use-key")
	app.Advance(time.Second)
	app.Screenshot("sign-in-key")
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("console")

	fake := cftest.New()
	fake.Handle("GET /accounts", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, session.CodeAuthentication, "Authentication error")
	})
	refused := nsgotest.StartApp(t, func(app *core.Scope) {
		open(app, session.Config{HTTPClient: fake.Session().HTTPClient()}, app.Secrets())
	}, nsgotest.Size(390, 720),
		nsgotest.Secrets(map[string]string{secretAccount: `{"token":"` + cftest.Token + `"}`}))
	refused.WaitFor("id:failure", 5*time.Second)
	refused.Advance(time.Second)
	refused.Screenshot("refused-phone")

	for _, look := range []struct {
		name  string
		width core.Points
	}{{"sign-ins", 1120}, {"sign-ins-phone", 390}} {
		k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
		app := launch(t, twoPeople(), k, nil, look.width)
		inUse(app, "Acme Labs")
		choose(app, "id:add-sign-in")
		signInWith(app, "side-secret")
		inUse(app, "Side Projects")
		app.Press("id:settings")
		app.WaitFor("role:button Side Projects · Deploys", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name + "-settings")
		app.Press("id:add-sign-in")
		app.WaitFor("role:button Side Projects · Deploys", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name)
		app.Press("role:button Remove Side Projects · Deploys")
		app.WaitFor("id:confirm", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name + "-remove")
	}
}

// refusing is a keychain that does not let the app at what it keeps.
type refusing struct{ err error }

func (k refusing) Get(string) (string, bool, error) { return "", false, k.err }
func (k refusing) Set(string, string) error         { return k.err }
func (k refusing) Delete(string) error              { return k.err }

// TestNotRead says why the user has to sign in again when the keychain keeps the credentials to itself, and nothing where there is no keychain.
func TestNotRead(t *testing.T) {
	t.Setenv(tokenVariable, "")
	show := func(err error) *nsgotest.App {
		app := nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{}, refusing{err}) }, nsgotest.Size(1120, 720), nsgotest.Locale("en-US"))
		app.WaitFor("id:connect", 5*time.Second)
		return app
	}
	if show(core.ErrSecretsUnavailable).Exists("id:notice") {
		t.Error("a system without a keychain is told of one")
	}
	show(errors.New("User interaction is not allowed")).WaitFor("id:notice >> text:/User interaction is not allowed/", 5*time.Second)
}
