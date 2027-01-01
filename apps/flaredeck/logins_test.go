package main

import (
	"encoding/json"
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

// people answers each token as an account of its own.
type people map[string]*cftest.Server

func (p people) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	s := p[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if s == nil {
		s = p["acme-secret"]
		r.Header.Set("Authorization", "Bearer refused")
	} else {
		r.Header.Set("Authorization", "Bearer "+cftest.Token)
	}
	return s.RoundTrip(r)
}

// person is a server with one account, whose token is called token.
func person(account, id, token string) *cftest.Server {
	s := cftest.Demo()
	s.Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": account, "type": "standard"}})
	})
	s.Handle("GET /user/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": id, "status": "active"})
	})
	s.Handle("GET /user/tokens/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": id, "name": token})
	})
	return s
}

func twoPeople() people {
	return people{"acme-secret": person("Acme Labs", "11aa", "Laptop"), "side-secret": person("Side Projects", "22bb", "Deploys"), "side-rolled": person("Side Projects", "22bb", "Deploys")}
}

// memory is a keychain that refuses what it is told to.
type memory struct {
	mu     sync.Mutex
	kept   map[string]string
	refuse error
	asked  int
}

func (k *memory) Get(account string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked++
	v, ok := k.kept[account]
	return v, ok, k.refuse
}

func (k *memory) Set(account, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.refuse == nil {
		k.kept[account] = value
	}
	return k.refuse
}

func (k *memory) Delete(account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.refuse == nil {
		delete(k.kept, account)
	}
	return k.refuse
}

func (k *memory) refusing(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.refuse = err
}

// reads is how often it was asked for a secret.
func (k *memory) reads() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.asked
}

// tokens are the secrets it has, sorted.
func (k *memory) tokens() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	var all []string
	for _, v := range k.kept {
		var c session.Credentials
		_ = json.Unmarshal([]byte(v), &c)
		all = append(all, c.Token)
	}
	slices.Sort(all)
	return all
}

// unwritable is a keychain that stores nothing new.
type unwritable struct{ *memory }

func (unwritable) Set(string, string) error { return errors.New("the keyring is full") }

// launch starts the app with what an earlier run stored.
func launch(t *testing.T, p people, k keychain, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	return launchWith(t, "", p, k, stored, width)
}

// launchWith is launch with token in the environment.
func launchWith(t *testing.T, token string, p people, k keychain, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, token)
	return nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: p}}, k) }, nsgotest.Size(width, 720), nsgotest.Locale("en-US"), nsgotest.Storage(stored))
}

func storedBy(app *nsgotest.App) map[string]string {
	all := map[string]string{}
	for _, key := range app.Storage().Keys() {
		all[key], _ = app.Storage().GetItem(key)
	}
	return all
}

func signInWith(app *nsgotest.App, token string) {
	app.WaitFor("id:connect", 5*time.Second)
	app.Type("id:token", token)
	app.Press("id:connect")
	app.WaitFor("id:services", 5*time.Second)
}

func choose(app *nsgotest.App, item string) {
	app.Press("id:settings")
	app.WaitFor(item, 5*time.Second)
	app.Press(item)
}

// inMenu reports whether the application menu has an item at path.
func inMenu(app *nsgotest.App, path ...string) bool {
	items := app.Menu
	for n, label := range path {
		i := slices.IndexFunc(items, func(m nsgotest.MenuItem) bool { return m.Label == label })
		if i < 0 {
			return false
		}
		if n == len(path)-1 {
			return !items[i].Disabled
		}
		items = items[i].Items
	}
	return false
}

// inUse waits until the console is that of account.
func inUse(app *nsgotest.App, account string) {
	app.WaitFor("id:services", 5*time.Second)
	app.WaitFor("id:account >> text:"+account, 5*time.Second)
}

// TestLogins signs in twice, switches both ways, by the settings and by the menu, comes back to the last one used, and signs out of each.
func TestLogins(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		k := &memory{kept: map[string]string{}}
		app := launch(t, twoPeople(), k, nil, width)
		signInWith(app, "acme-secret")
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("id:use-credentials", 5*time.Second)
		app.Press("id:add-sign-in")
		app.WaitFor("role:button Acme Labs · Laptop", 5*time.Second)
		app.WaitFor("role:button Remove Acme Labs · Laptop", 5*time.Second)
		if b := app.Find("id:remove-credentials").Bounds(); b.Origin.X+b.Size.Width > width {
			t.Errorf("the button that removes a sign-in ends at %v in a window of %v", b.Origin.X+b.Size.Width, width)
		}
		signInWith(app, "side-secret")
		inUse(app, "Side Projects")
		app.WaitUntil(5*time.Second, func() bool { return slices.Equal(k.tokens(), []string{"acme-secret", "side-secret"}) })

		choose(app, "role:button Acme Labs · Laptop")
		inUse(app, "Acme Labs")
		app.WaitUntil(5*time.Second, func() bool { return inMenu(app, "File", "Side Projects · Deploys") })
		app.ChooseMenu("File", "Side Projects · Deploys")
		inUse(app, "Side Projects")

		stored := storedBy(app)
		for key, v := range stored {
			if strings.Contains(v, "secret") {
				t.Fatalf("a token is in plain storage, under %q", key)
			}
		}
		next := launch(t, twoPeople(), k, stored, width)
		inUse(next, "Side Projects")
		// Its credentials are read only now.
		choose(next, "role:button Acme Labs · Laptop")
		inUse(next, "Acme Labs")
		choose(next, "id:sign-out")
		next.WaitFor("role:button Side Projects · Deploys", 5*time.Second)
		if next.Exists("role:button Acme Labs · Laptop") {
			t.Fatal("the sign-in signed out of is still there")
		}
		next.WaitUntil(5*time.Second, func() bool { return slices.Equal(k.tokens(), []string{"side-secret"}) })
		next.Press("role:button Side Projects · Deploys")
		inUse(next, "Side Projects")
		choose(next, "id:sign-out")
		next.WaitFor("id:connect", 5*time.Second)
		next.WaitUntil(5*time.Second, func() bool { return len(k.tokens()) == 0 && !next.Exists("text:Saved sign-ins") })
	}
}

// TestLoginMigrated opens the only sign-in of an app from before there was a list, and keeps it where it is.
func TestLoginMigrated(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), k, nil, 1120)
	inUse(app, "Acme Labs")
	choose(app, "id:add-sign-in")
	signInWith(app, "side-secret")
	app.WaitUntil(5*time.Second, func() bool { return len(k.tokens()) == 2 })
	if v, _, _ := k.Get(secretAccount); !strings.Contains(v, "acme-secret") {
		t.Fatalf("the first sign-in's credentials became %q", v)
	}
	choose(app, "role:button Acme Labs · Laptop")
	inUse(app, "Acme Labs")
}

// TestLoginRemoved asks before a saved sign-in goes, and puts it back when the keychain does not let it go.
func TestLoginRemoved(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), k, nil, 360)
	inUse(app, "Acme Labs")
	choose(app, "id:add-sign-in")
	remove := func() {
		app.WaitFor("role:button Remove Acme Labs · Laptop", 5*time.Second)
		app.Press("role:button Remove Acme Labs · Laptop")
		app.WaitFor("id:confirm >> text:/Acme Labs · Laptop/", 5*time.Second)
	}
	remove()
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	k.refusing(errors.New("the keyring is locked"))
	remove()
	app.Press("id:confirm-action")
	app.WaitFor("id:notice >> text:/stays in the list.*the keyring is locked/", 5*time.Second)
	k.refusing(nil)
	remove()
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return len(k.tokens()) == 0 && !app.Exists("text:Saved sign-ins") })
}

// TestLoginRolled replaces a saved sign-in by the one with the same token's new secret.
func TestLoginRolled(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"side-secret"}`}}
	app := launch(t, twoPeople(), k, nil, 1120)
	inUse(app, "Side Projects")
	choose(app, "id:add-sign-in")
	app.WaitFor("role:button Side Projects · Deploys", 5*time.Second)
	signInWith(app, "side-rolled")
	app.WaitUntil(5*time.Second, func() bool { return slices.Equal(k.tokens(), []string{"side-rolled"}) })
	app.Press("id:settings")
	app.WaitFor("id:sign-out", 5*time.Second)
	if app.Exists("role:button Side Projects (2) · Deploys") {
		t.Fatal("the same token is there twice")
	}
}

// TestLoginNotRead keeps a saved sign-in that the keychain does not give out, and drops one that it no longer has.
func TestLoginNotRead(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	first := launch(t, twoPeople(), k, nil, 1120)
	inUse(first, "Acme Labs")
	choose(first, "id:add-sign-in")
	first.WaitFor("role:button Acme Labs · Laptop", 5*time.Second)

	k.refusing(errors.New("User interaction is not allowed"))
	app := launch(t, twoPeople(), k, storedBy(first), 1120)
	app.WaitFor("id:notice >> text:/User interaction is not allowed/", 5*time.Second)
	asked := k.reads()
	app.Press("id:use-credentials")
	// The notice from before stays until the answer comes.
	app.WaitUntil(5*time.Second, func() bool { return k.reads() > asked })
	app.WaitFor("id:notice >> text:/User interaction is not allowed/", 5*time.Second)
	k.refusing(nil)
	if err := k.Delete(secretAccount); err != nil {
		t.Fatal(err)
	}
	app.Press("id:use-credentials")
	app.WaitFor("id:notice >> text:/no longer has these credentials/", 5*time.Second)
	if app.Exists("id:use-credentials") {
		t.Fatal("a sign-in without credentials is still offered")
	}
}

// TestLoginLocked keeps the only sign-in from before there was a list when the keychain is locked at the first launch, whoever signs in then.
func TestLoginLocked(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	k.refusing(errors.New("the keyring is locked"))
	app := launch(t, twoPeople(), k, nil, 1120)
	app.WaitFor("id:notice >> text:/the keyring is locked/", 5*time.Second)
	app.WaitFor("role:button Saved sign-in", 5*time.Second)
	k.refusing(nil)
	signInWith(app, "side-secret")
	inUse(app, "Side Projects")
	app.WaitUntil(5*time.Second, func() bool { return slices.Equal(k.tokens(), []string{"acme-secret", "side-secret"}) })
	choose(app, "id:use-"+secretAccount)
	inUse(app, "Acme Labs")
}

// TestLoginSameToken does not give up a saved sign-in for one with the same token that lasts only until the app quits.
func TestLoginSameToken(t *testing.T) {
	kept := func(app *nsgotest.App, k *memory) {
		t.Helper()
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("role:button Acme Labs (2) · Laptop", 5*time.Second)
		app.Advance(time.Second)
		if got := k.tokens(); !slices.Equal(got, []string{"acme-secret"}) || !app.Exists("role:button Acme Labs · Laptop") {
			t.Fatalf("the keychain has %v", got)
		}
	}
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), unwritable{k}, nil, 1120)
	inUse(app, "Acme Labs")
	choose(app, "id:add-sign-in")
	app.WaitFor("role:button Acme Labs · Laptop", 5*time.Second)
	signInWith(app, "acme-secret")
	app.WaitFor("id:notice >> text:/until you quit/", 5*time.Second)
	kept(app, k)

	// The one used last is not there at the next launch, which takes the environment's token.
	kept(launchWith(t, "acme-secret", twoPeople(), k, storedBy(app), 1120), k)
}

// TestLoginLast opens the saved sign-in again after a launch that had to do with the environment's token.
func TestLoginLast(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	first := launch(t, twoPeople(), k, nil, 1120)
	inUse(first, "Acme Labs")
	k.refusing(errors.New("the keyring is locked"))
	second := launchWith(t, "side-secret", twoPeople(), k, storedBy(first), 1120)
	inUse(second, "Side Projects")
	k.refusing(nil)
	inUse(launch(t, twoPeople(), k, storedBy(second), 1120), "Acme Labs")
}

// TestLoginPassing keeps a sign-in that the keychain refused for as long as the app runs, and out of what the next launch finds.
func TestLoginPassing(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), k, nil, 1120)
	inUse(app, "Acme Labs")
	choose(app, "id:add-sign-in")
	k.refusing(errors.New("the keyring is locked"))
	signInWith(app, "side-secret")
	app.WaitFor("id:notice >> text:/until you quit.*the keyring is locked/", 5*time.Second)
	choose(app, "role:button Acme Labs · Laptop")
	inUse(app, "Acme Labs")
	choose(app, "role:button Side Projects · Deploys")
	inUse(app, "Side Projects")
	if v := storedBy(app)["logins"]; strings.Contains(v, "Side Projects") || !strings.Contains(v, "Acme Labs") {
		t.Fatalf("the next launch finds %s", v)
	}
}

// TestSwitchUnsaved asks before another sign-in takes away what a page holds.
func TestSwitchUnsaved(t *testing.T) {
	k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
	app := launch(t, twoPeople(), k, nil, 1120)
	inUse(app, "Acme Labs")
	choose(app, "id:add-sign-in")
	signInWith(app, "side-secret")
	inUse(app, "Side Projects")
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Backups")
	choose(app, "role:button Acme Labs · Laptop")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:form-name") {
		t.Fatal("the form went although the user stayed")
	}
	choose(app, "role:button Acme Labs · Laptop")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	inUse(app, "Acme Labs")
}

// TestLoginEnvironment signs in with the environment's token, which is not stored.
func TestLoginEnvironment(t *testing.T) {
	k := &memory{kept: map[string]string{}}
	p := twoPeople()
	t.Setenv(tokenVariable, "side-secret")
	app := nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: p}}, k) }, nsgotest.Size(1120, 720), nsgotest.Locale("en-US"))
	inUse(app, "Side Projects")
	choose(app, "id:add-sign-in")
	signInWith(app, "acme-secret")
	inUse(app, "Acme Labs")
	choose(app, "role:button Side Projects · Deploys")
	inUse(app, "Side Projects")
	if got := k.tokens(); !slices.Equal(got, []string{"acme-secret"}) {
		t.Fatalf("the keychain has %v", got)
	}
}
