package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// page is Cloudflare's status page, in memory.
type page struct {
	mu     sync.Mutex
	asked  int
	secret bool
	status int
	body   string
}

func (p *page) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	p.secret = p.secret || r.Header.Get("Authorization") != "" || r.Header.Get("X-Auth-Key") != ""
	if r.URL.String() != "https://www.cloudflarestatus.com/api/v2/summary.json" || p.status == 0 {
		return nil, errors.New("no route to host")
	}
	return &http.Response{StatusCode: p.status, Status: http.StatusText(p.status), Body: io.NopCloser(strings.NewReader(p.body)), Request: r}, nil
}

func (p *page) says(status int, body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.body = status, body
}

func (p *page) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

const (
	oneIncident  = `{"page":{"name":"Cloudflare"},"status":{"indicator":"minor"},"incidents":[{"id":"q1","name":"API errors in Frankfurt","status":"identified","impact":"minor"},{"id":"q0","name":"Notice","status":"monitoring","impact":"none"}],"scheduled_maintenances":[{"id":"m1","name":"Tokyo","status":"scheduled"}]}`
	twoIncidents = `{"incidents":[{"id":"q2","name":"Workers deployments delayed","status":"investigating","impact":"major"},{"id":"q1","name":"API errors in Frankfurt","status":"identified","impact":"minor"}]}`
)

func watching(t *testing.T, p *page, k keychain, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	return nsgotest.StartApp(t, func(app *core.Scope) {
		s := open(app, session.Config{HTTPClient: &http.Client{Transport: twoPeople()}}, k)
		s.followStatus(&http.Client{Transport: p})
	}, nsgotest.Size(width, 720), nsgotest.Environment(environmentOf(core.LifecycleActive)), nsgotest.Storage(stored))
}

// TestIncident names what Cloudflare works on, until the user closes it or it is over.
func TestIncident(t *testing.T) {
	onlyHeadless(t)
	for _, width := range []core.Points{1120, 360} {
		p := &page{}
		p.says(http.StatusOK, oneIncident)
		app := watching(t, p, oneSaved(), nil, width)
		inUse(app, "Acme Labs")
		app.WaitFor("text:Cloudflare is having a problem: API errors in Frankfurt", 5*time.Second)
		if got := app.Find("id:status-page").Props.Href; got != "https://www.cloudflarestatus.com" {
			t.Errorf("the line leads to %q", got)
		}
		middle := func(id string) core.Points { b := app.Find(id).Bounds(); return b.Origin.Y + b.Size.Height/2 }
		if link, close := middle("id:status-page"), middle("id:incident-close"); link < close-1 || link > close+1 {
			t.Errorf("the line's link is at %v, and its button at %v", link, close)
		}
		fits(t, app, width)
		app.Press("id:incident-close")
		app.WaitForGone("id:incident", 5*time.Second)

		p.says(http.StatusOK, twoIncidents)
		app.Advance(4 * time.Minute)
		if n := p.count(); n != 1 {
			t.Errorf("the page was asked %d times in four minutes", n)
		}
		app.Advance(2 * time.Minute)
		app.WaitFor("text:Cloudflare is having a problem: Workers deployments delayed", 5*time.Second)
		p.says(http.StatusOK, `{"incidents":[]}`)
		app.Advance(5 * time.Minute)
		app.WaitForGone("id:incident", 5*time.Second)
		if p.secret {
			t.Error("the page was given credentials")
		}
	}
}

func TestIncidents(t *testing.T) {
	notOnMac(t, inactive)
	p := &page{}
	p.says(http.StatusOK, twoIncidents)
	app := watching(t, p, &memory{kept: map[string]string{}}, nil, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	app.WaitFor("text:Cloudflare is having problems: Workers deployments delayed, and 1 more", 5*time.Second)
}

// TestStatusSilent says nothing when the page cannot be reached or read, and keeps what it said before.
func TestStatusSilent(t *testing.T) {
	onlyHeadless(t)
	p := &page{}
	app := watching(t, p, oneSaved(), nil, 1120)
	inUse(app, "Acme Labs")
	for i, answer := range []struct {
		status int
		body   string
	}{{0, ""}, {http.StatusServiceUnavailable, oneIncident}, {http.StatusOK, "<html>"}, {http.StatusOK, "null"}, {http.StatusOK, `{"incidents":null}`}} {
		p.says(answer.status, answer.body)
		app.Advance(5 * time.Minute)
		app.WaitUntil(5*time.Second, func() bool { return p.count() == i+2 })
		app.Settle()
		if app.Exists("id:incident") || app.Exists("id:notice") {
			t.Errorf("%d %s shows", answer.status, answer.body)
		}
	}
	p.says(http.StatusOK, oneIncident)
	app.Advance(5 * time.Minute)
	app.WaitFor("id:incident", 5*time.Second)
	p.says(http.StatusBadGateway, "")
	app.Advance(5 * time.Minute)
	app.WaitUntil(5*time.Second, func() bool { return p.count() == 8 })
	app.Settle()
	if !app.Exists("id:incident") {
		t.Error("an unanswered question ended the incident")
	}
}

// TestStatusInFront asks only while the app is in front, and not behind its lock.
func TestStatusInFront(t *testing.T) {
	onlyHeadless(t)
	p := &page{}
	p.says(http.StatusOK, `{"incidents":[]}`)
	app := watching(t, p, oneSaved(), nil, 1120)
	inUse(app, "Acme Labs")
	app.WaitUntil(5*time.Second, func() bool { return p.count() == 1 })
	app.SetEnvironment(environmentOf(core.LifecycleInactive))
	app.Advance(time.Hour)
	if n := p.count(); n != 1 {
		t.Errorf("the page was asked %d times behind other apps", n)
	}
	app.SetEnvironment(environmentOf(core.LifecycleActive))
	app.Advance(time.Second)
	app.WaitUntil(5*time.Second, func() bool { return p.count() == 2 })
	app.SetEnvironment(environmentOf(core.LifecycleInactive))
	app.SetEnvironment(environmentOf(core.LifecycleActive))
	app.Advance(time.Second)
	if n := p.count(); n != 2 {
		t.Errorf("coming back asked at once again, %d times", n)
	}

	locked := &page{}
	shut := watching(t, locked, oneSaved(), map[string]string{"lock": stores("5")}, 1120)
	shut.WaitFor("id:unlock", 5*time.Second)
	shut.Advance(10 * time.Minute)
	if n := locked.count(); n != 0 {
		t.Errorf("the page was asked %d times behind the lock", n)
	}
}

// TestStatusWaits asks once the keychain has answered, without which a proxy would refuse, and the next time is five minutes off.
func TestStatusWaits(t *testing.T) {
	onlyHeadless(t)
	p := &page{}
	p.says(http.StatusOK, oneIncident)
	k := slow{memory: oneSaved(), key: secretAccount, answer: make(chan struct{})}
	app := watching(t, p, k, nil, 1120)
	app.Advance(time.Minute)
	if n := p.count(); n != 0 {
		t.Errorf("the page was asked %d times before the keychain answered", n)
	}
	close(k.answer)
	app.WaitFor("id:incident", 5*time.Second)
}

// TestBarsSafeArea keeps the room of a phone's camera free once, over the first bar, and not again under it.
func TestBarsSafeArea(t *testing.T) {
	onlyHeadless(t)
	p := &page{}
	p.says(http.StatusOK, oneIncident)
	t.Setenv(tokenVariable, "")
	var s *state
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		s = open(app, session.Config{HTTPClient: &http.Client{Transport: twoPeople()}}, oneSaved())
		s.followStatus(&http.Client{Transport: p})
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US", SafeArea: core.Edges{Top: 59, Bottom: 34}}))
	inUse(app, "Acme Labs")
	app.WaitFor("id:incident", 5*time.Second)
	bottom := func(id string) core.Points { b := app.Find(id).Bounds(); return b.Origin.Y + b.Size.Height }
	room := func(from string) core.Points {
		return app.Find("role:combobox Account").Bounds().Origin.Y - bottom(from)
	}
	if got := room("id:incident"); got > 40 {
		t.Errorf("the account is %v under the line", got)
	}
	if b := app.Find("id:status-page").Bounds(); b.Origin.Y < 59 {
		t.Errorf("the line's link is at %v, under the camera", b)
	}
	app.Post(func() { s.notice.Set("The keychain is full.") })
	app.WaitFor("id:notice", 5*time.Second)
	if got := app.Find("id:status-page").Bounds().Origin.Y - bottom("id:notice"); got < 0 || got > 40 {
		t.Errorf("the second line's link is %v under the first", got)
	}
	app.Post(func() { s.notice.Set("") })
	app.WaitForGone("id:notice", 5*time.Second)
	app.Press("id:incident-close")
	app.WaitForGone("id:incident", 5*time.Second)
	if y := app.Find("role:combobox Account").Bounds().Origin.Y; y < 59 {
		t.Errorf("the account is at %v, under the camera", y)
	}
}

// TestLookIncident saves how the line looks, as TestLook does.
func TestLookIncident(t *testing.T) {
	notOnMac(t, inactive)
	for _, look := range []struct {
		name  string
		width core.Points
	}{{"incident", 1120}, {"incident-phone", 390}} {
		p := &page{}
		p.says(http.StatusOK, twoIncidents)
		app := watching(t, p, oneSaved(), nil, look.width)
		inUse(app, "Acme Labs")
		// A real window becomes the active one in its own time, and the clock that the question waits for moves only here.
		app.WaitUntil(5*time.Second, func() bool { app.Advance(50 * time.Millisecond); return app.Exists("id:incident") })
		app.Advance(time.Second)
		app.Screenshot(look.name)
	}
}
