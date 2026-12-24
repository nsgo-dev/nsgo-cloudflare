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

func TestDemo(t *testing.T) {
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, App, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Press("id:settings")
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
}

func TestSignIn(t *testing.T) {
	s := cftest.Demo()
	var kept session.Credentials
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return signIn{config: session.Config{HTTPClient: s.Session().HTTPClient()}, done: func(_ *session.Session, c session.Credentials) { kept = c }}
	}, nsgotest.Size(700, 700))
	app.Type("id:token", "wrong")
	app.Press("id:connect")
	app.WaitFor("id:problem", 5*time.Second)
	if kept.Valid() {
		t.Fatal("a refused token was kept")
	}
	app.Clear("id:token")
	app.Type("id:token", " "+cftest.Token+" ")
	app.Press("id:connect")
	app.WaitForGone("id:problem", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return kept.Token == cftest.Token })
}

// TestSignInFails says why in the app's words, and keeps no credentials that lead nowhere.
func TestSignInFails(t *testing.T) {
	s := cftest.New()
	none := func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) }
	s.Handle("GET /accounts", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 6003, "Invalid request headers")
	})
	s.Handle("GET /zones", none)
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return signIn{config: session.Config{HTTPClient: s.Session().HTTPClient()}, done: func(*session.Session, session.Credentials) { t.Error("signed in") }}
	}, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	app.Type("id:token", cftest.Token)
	app.Press("id:connect")
	app.WaitFor("text:/does not accept these credentials.*6003/", 5*time.Second)
	s.Handle("GET /accounts", none)
	app.Press("id:connect")
	app.WaitFor("text:/reach no account/", 5*time.Second)

	offline := nsgotest.Start(t, func(*core.Scope) core.Node {
		return signIn{config: session.Config{HTTPClient: &http.Client{Transport: unreachable{}}}}
	}, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	offline.Type("id:token", cftest.Token)
	offline.Press("id:connect")
	offline.WaitFor("text:/Could not reach Cloudflare/", 30*time.Second)
}

type unreachable struct{}

func (unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no such host")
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
	app.WaitFor("id:notice >> text:/signs in with them again.*the keyring is locked/", 5*time.Second)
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
	app := nsgotest.StartApp(t, App, nsgotest.Size(1120, 720))
	app.WaitFor("id:connect", 5*time.Second)
	app.Screenshot("sign-in")
	app.Press("id:use-key")
	app.Advance(time.Second)
	app.Screenshot("sign-in-key")
	app.Press("id:demo")
	app.WaitFor("id:services", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("console")
	app.Press("id:settings")
	app.Advance(time.Second)
	app.Screenshot("settings")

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
}
