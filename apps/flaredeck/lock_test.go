package main

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// doorman is what the system answers when it is asked who the user is.
type doorman struct {
	answer core.BiometricResult
	none   bool
}

// counted counts the requests that p gets.
type counted struct {
	people
	n int
}

func (c *counted) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n++
	return c.people.RoundTrip(r)
}

// guarded launches the app where d answers for the system, with what an earlier run stored.
func guarded(t *testing.T, d *doorman, c *counted, k keychain, stored map[string]string, width core.Points, os ...core.OS) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	env := environmentOf(core.LifecycleActive)
	if len(os) > 0 {
		env.OS = os[0]
	}
	var app *nsgotest.App
	app = nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: c}}, k) }, nsgotest.Size(width, 720), nsgotest.Environment(env), nsgotest.Storage(stored), func(a *nsgotest.App) {
		a.DeviceCredentialAvailable = !d.none
		a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
	})
	return app
}

func environmentOf(l core.Lifecycle) core.Environment {
	return core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Lifecycle: l}
}

func oneSaved() *memory {
	return &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
}

// TestLockSetting turns the lock on and off for who the system knows, and is not there where the system can ask nobody.
func TestLockSetting(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricCancelled}
	app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), nil, 1120)
	inUse(app, "Acme Labs")
	app.Press("id:settings")
	pick(app, "lock-after", "After 5 minutes")
	app.WaitFor("id:lock-after >> text:Off", 5*time.Second)
	d.answer = core.BiometricSuccess
	pick(app, "lock-after", "After 5 minutes")
	app.WaitFor("id:lock-after >> text:After 5 minutes", 5*time.Second)
	if n := len(app.AuthenticationRequests); n != 2 || !app.AuthenticationRequests[0].AllowDeviceCredential {
		t.Fatalf("the system was asked %d times: %+v", n, app.AuthenticationRequests)
	}
	d.answer = core.BiometricFailure
	pick(app, "lock-after", "Off")
	app.WaitFor("id:lock-after >> text:After 5 minutes", 5*time.Second)
	d.answer = core.BiometricUnavailable
	pick(app, "lock-after", "Off")
	app.WaitFor("id:lock-after >> text:Off", 5*time.Second)

	app = guarded(t, &doorman{none: true}, &counted{people: twoPeople()}, oneSaved(), nil, 1120)
	inUse(app, "Acme Labs")
	app.Press("id:settings")
	app.WaitFor("id:start", 5*time.Second)
	app.Advance(time.Second)
	if app.Exists("id:lock-after") {
		t.Fatal("a lock is offered that nobody could open")
	}
}

// TestLockLaunch signs in only once the user has unlocked, and says why it does not open.
func TestLockLaunch(t *testing.T) {
	onlyHeadless(t)
	for _, width := range []core.Points{1120, 360} {
		d, c := &doorman{answer: core.BiometricCancelled}, &counted{people: twoPeople()}
		app := guarded(t, d, c, oneSaved(), map[string]string{"lock": stores("5")}, width)
		app.WaitFor("id:unlock", 5*time.Second)
		app.Advance(time.Second)
		if len(app.AuthenticationRequests) != 1 || app.Exists("id:lock-refusal") {
			t.Errorf("the system was asked %d times", len(app.AuthenticationRequests))
		}
		fits(t, app, width)
		app.Key("mod+,")
		app.Key("escape")
		app.Settle()
		if c.n != 0 || !app.Exists("id:unlock") || app.Exists("id:settings-dialog") || app.Exists("id:settings-page") || app.Exists("id:connect") {
			t.Fatalf("%d requests went out behind the lock", c.n)
		}
		d.answer = core.BiometricFailure
		app.Press("id:unlock")
		app.WaitFor("text:/not recognised/", 5*time.Second)
		d.answer = core.BiometricUnavailable
		app.Press("id:unlock")
		app.WaitFor("text:/no passcode/", 5*time.Second)
		d.answer = core.BiometricSuccess
		app.Press("id:unlock")
		app.WaitForGone("id:lock", 5*time.Second)
		inUse(app, "Acme Labs")
	}
}

// TestLockAway locks over whatever shows once the user has been away for long enough, and leaves it as it was.
func TestLockAway(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), map[string]string{"lock": stores("5")}, 1120)
	inUse(app, "Acme Labs")
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")

	open := func(why string) {
		t.Helper()
		app.Settle()
		if app.Exists("id:lock") {
			t.Fatalf("it locked %s", why)
		}
	}
	shut := func(why string) {
		t.Helper()
		app.Settle()
		if !app.Exists("id:lock") {
			t.Fatalf("it is open %s", why)
		}
		if app.Exists("id:form-name") || app.Exists("id:services") {
			t.Errorf("the window still has what the lock covers %s", why)
		}
		for _, m := range app.Menu {
			if slices.Contains([]string{"Go", "View", "Edit"}, m.Label) || slices.ContainsFunc(m.Items, func(m nsgotest.MenuItem) bool { return m.Label == "Settings…" }) {
				t.Errorf("the menu has %q while the app is locked", m.Label)
			}
		}
		asked := len(app.AuthenticationRequests)
		app.SetEnvironment(environmentOf(core.LifecycleActive))
		app.Settle()
		if len(app.AuthenticationRequests) > asked {
			t.Errorf("the system was asked twice %s", why)
		}
		d.answer = core.BiometricSuccess
		app.Press("id:unlock")
		app.WaitForGone("id:lock", 5*time.Second)
		app.WaitFor("id:form-name", 5*time.Second)
	}

	app.SetEnvironment(environmentOf(core.LifecycleInactive))
	app.Advance(4 * time.Minute)
	app.SetEnvironment(environmentOf(core.LifecycleActive))
	app.Advance(4 * time.Minute)
	open("after two short absences")

	d.answer = core.BiometricCancelled
	app.SetEnvironment(environmentOf(core.LifecycleInactive))
	app.Advance(6 * time.Minute)
	if n := len(app.AuthenticationRequests); n != 1 {
		t.Errorf("the system was asked %d times while the user is away", n)
	}
	app.SetEnvironment(environmentOf(core.LifecycleActive))
	shut("after six minutes behind another app")

	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	shut("after the computer slept")

	d.answer = core.BiometricCancelled
	app.SetIdleTime(0)
	app.Advance(4 * time.Minute)
	open("while the user reads")
	app.Advance(2 * time.Minute)
	shut("although nobody touched the computer")
}

// slow is a keychain that answers for one sign-in when it is told to.
type slow struct {
	*memory
	key    string
	answer chan struct{}
}

func (k slow) Get(account string) (string, bool, error) {
	if account == k.key {
		<-k.answer
	}
	return k.memory.Get(account)
}

// TestLockLate keeps a question under the lock that comes up only after it closed.
func TestLockLate(t *testing.T) {
	onlyHeadless(t)
	k := slow{memory: oneSaved(), key: "credentials-side", answer: make(chan struct{})}
	k.kept[k.key] = `{"token":"side-secret"}`
	d := &doorman{answer: core.BiometricSuccess}
	app := guarded(t, d, &counted{people: twoPeople()}, k, map[string]string{"lock": stores("5"), "logins": stores(`{"all":[{"key":"credentials","name":"Acme Labs"},{"key":"credentials-side","name":"Side Projects"}],"last":"credentials"}`)}, 1120)
	inUse(app, "Acme Labs")
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.ChooseMenu("File", "Side Projects")
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.WaitFor("id:lock", 5*time.Second)
	close(k.answer)
	for range 20 {
		app.Advance(100 * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}
	if app.Exists("id:confirm") {
		t.Fatal("a question stands over the lock")
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitForGone("id:lock", 5*time.Second)
	app.WaitFor("id:confirm", 5*time.Second)
}

// TestLockLeave signs out of everything from the lock, and stays shut while the keychain does not let the credentials go.
func TestLockLeave(t *testing.T) {
	notOnMac(t, inactive)
	d, k := &doorman{answer: core.BiometricFailure}, oneSaved()
	first := launch(t, twoPeople(), k, nil, 1120)
	inUse(first, "Acme Labs")
	choose(first, "id:add-sign-in")
	signInWith(first, "side-secret")
	first.WaitUntil(5*time.Second, func() bool { return len(k.tokens()) == 2 })
	stored := storedBy(first)
	stored["lock"] = stores("1")

	c := &counted{people: twoPeople()}
	app := guarded(t, d, c, k, stored, 1120)
	app.WaitFor("id:lock-refusal", 5*time.Second)
	leave := func() {
		app.Press("id:lock-sign-out")
		app.WaitFor("id:confirm", 5*time.Second)
		app.Press("id:confirm-action")
	}
	k.refusing(errors.New("the keyring is locked"))
	leave()
	app.WaitFor("text:/the keyring is locked/", 5*time.Second)
	if !app.Exists("id:lock") || len(k.tokens()) != 2 {
		t.Fatal("it opened with the credentials still there")
	}
	k.refusing(nil)
	leave()
	app.WaitForGone("id:lock", 5*time.Second)
	app.WaitFor("id:connect", 5*time.Second)
	if len(k.tokens()) != 0 || app.Exists("text:Saved sign-ins") || c.n != 0 {
		t.Fatalf("the keychain has %v after signing out, and %d requests went out", k.tokens(), c.n)
	}
	next := guarded(t, d, c, k, storedBy(app), 1120)
	next.WaitFor("id:connect", 5*time.Second)
	if next.Exists("id:lock") {
		t.Fatal("the next launch is locked with nobody signed in")
	}
}

// TestLockQuit asks over the lock about what is not saved under it.
func TestLockQuit(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricCancelled}
	app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), nil, 1120)
	inUse(app, "Acme Labs")
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	app.Press("id:settings")
	d.answer = core.BiometricSuccess
	pick(app, "lock-after", "After 1 minute")
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.WaitFor("id:unlock", 5*time.Second)
	app.RequestQuit(false)
	app.WaitFor("id:confirm", 5*time.Second)
	if app.Quits != 0 {
		t.Fatal("it quit without asking")
	}
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
}

// TestLookLock saves how the lock and its setting look, as TestLook does.
func TestLookLock(t *testing.T) {
	notOnMac(t, inactive)
	for _, look := range []struct {
		name  string
		width core.Points
	}{{"lock", 1120}, {"lock-phone", 390}} {
		d := &doorman{answer: core.BiometricFailure}
		app := guarded(t, d, &counted{people: twoPeople()}, oneSaved(), map[string]string{"lock": stores("5")}, look.width)
		app.WaitFor("id:lock-refusal", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name)
		app.Press("id:lock-sign-out")
		app.WaitFor("id:confirm", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name + "-sign-out")
		if nsgotest.Target() != "" {
			continue // the system asks there, and only a person can answer
		}
		app.Press("id:confirm-cancel")
		app.WaitForGone("id:confirm", 5*time.Second)
		d.answer = core.BiometricSuccess
		app.Press("id:unlock")
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("id:lock-after", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name + "-setting")
	}
}
