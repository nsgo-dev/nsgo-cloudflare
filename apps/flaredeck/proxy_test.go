package main

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// gate is a proxy on this machine that lets in who says ada and hush, and answers as Cloudflare itself.
type gate struct {
	mu     sync.Mutex
	p      people
	passed []string
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, password, _ := (&http.Request{Header: http.Header{"Authorization": r.Header["Proxy-Authorization"]}}).BasicAuth()
	if user != "ada" || password != "hush" {
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	g.mu.Lock()
	g.passed = append(g.passed, r.URL.Host+r.URL.Path)
	g.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/ips") {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
		return
	}
	a, err := g.p.RoundTrip(r)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer a.Body.Close()
	w.Header().Set("Content-Type", a.Header.Get("Content-Type"))
	w.WriteHeader(a.StatusCode)
	_, _ = io.Copy(w, a.Body)
}

func (g *gate) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.passed)
}

// throughProxy launches the app with no other way to Cloudflare than the one its settings choose.
func throughProxy(t *testing.T, k keychain, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	return nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{BaseURL: "http://cloudflare.invalid/client/v4"}, k) }, nsgotest.Size(width, 720), nsgotest.Locale("en-US"), nsgotest.Storage(stored))
}

func openNetwork(app *nsgotest.App) {
	app.Press("id:settings")
	app.WaitFor("id:settings-nav-network", 5*time.Second)
	app.Press("id:settings-nav-network")
	app.WaitFor("id:proxy", 5*time.Second)
}

// TestProxy sets a proxy before signing in, which every request then takes, at the next launch too, with its password in the keychain alone.
func TestProxy(t *testing.T) {
	g := &gate{p: twoPeople()}
	server := httptest.NewServer(g)
	defer server.Close()
	for _, width := range []core.Points{1120, 360} {
		k := &memory{kept: map[string]string{}}
		app := throughProxy(t, k, nil, width)
		app.WaitFor("id:connect", 5*time.Second)
		openNetwork(app)
		pick(app, "proxy", "Address")
		app.WaitFor("id:proxy-address", 5*time.Second)
		fits(t, app, width)
		try := func(address, user, password, problem string) {
			t.Helper()
			for id, text := range map[string]string{"proxy-address": address, "proxy-user": user, "proxy-password": password} {
				app.Clear("id:" + id)
				app.Type("id:"+id, text)
			}
			app.Press("id:proxy-save")
			if problem != "" {
				app.WaitFor("text:"+problem, 5*time.Second)
				if v := storedBy(app)["proxy"]; v != "" {
					t.Errorf("%s was stored as %s", address, v)
				}
			}
		}
		try("ftp://proxy.example.com", "", "", "/starting with http/")
		try(server.URL, "ada", "guess", "/did not answer through this proxy.*407/")
		try(server.URL, "ada", "hush", "")
		app.WaitUntil(5*time.Second, func() bool { return strings.Contains(storedBy(app)["proxy"], server.URL) })
		app.WaitFor("text:The proxy works", 5*time.Second)
		app.WaitUntil(5*time.Second, func() bool { v, _, _ := k.Get(proxyAccount); return strings.Contains(v, "hush") })
		app.WaitUntil(5*time.Second, func() bool { return strings.Contains(storedBy(app)["proxy"], `"secret":true`) })

		app.Press(map[bool]string{true: "id:settings-close", false: "role:button Back"}[width > 700])
		app.WaitUntil(5*time.Second, func() bool { return !app.Exists("id:settings-pages") })
		signInWith(app, "acme-secret")
		inUse(app, "Acme Labs")
		app.WaitUntil(5*time.Second, func() bool { return strings.Contains(storedBy(app)["logins"], "Laptop") })
		stored := storedBy(app)
		for key, v := range stored {
			if strings.Contains(v, "hush") || strings.Contains(v, "ada") {
				t.Fatalf("the proxy's password is in plain storage, under %q", key)
			}
		}
		before := g.count()
		next := throughProxy(t, k, stored, width)
		inUse(next, "Acme Labs")
		if g.count() == before {
			t.Fatal("the next launch does not go by the proxy")
		}
	}
}

// TestProxyPasted takes the user name and the password out of an address, and off the keychain when they are gone.
func TestProxyPasted(t *testing.T) {
	g := &gate{p: twoPeople()}
	server := httptest.NewServer(g)
	defer server.Close()
	free := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"success":true}`) }))
	defer free.Close()
	k := &memory{kept: map[string]string{}}
	app := throughProxy(t, k, nil, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	openNetwork(app)
	pick(app, "proxy", "Address")
	app.WaitFor("id:proxy-address", 5*time.Second)
	k.refusing(errors.New("the keyring is locked"))
	app.Type("id:proxy-address", strings.Replace(server.URL, "://", "://ada:hush@", 1))
	app.Press("id:proxy-save")
	app.WaitFor("text:/did not change the proxy.*the keyring is locked/", 5*time.Second)
	if v := storedBy(app)["proxy"]; strings.Contains(v, "hush") || !strings.Contains(v, server.URL) || strings.Contains(v, "secret") {
		t.Fatalf("stored %s", v)
	}
	k.refusing(nil)
	app.Press("id:proxy-save")
	app.WaitUntil(5*time.Second, func() bool { v, _, _ := k.Get(proxyAccount); return strings.Contains(v, "hush") })

	app.Clear("id:proxy-address")
	app.Type("id:proxy-address", free.URL)
	app.Clear("id:proxy-user")
	app.Press("id:proxy-save")
	app.WaitUntil(5*time.Second, func() bool { _, ok, _ := k.Get(proxyAccount); return !ok })
}

// TestProxyOther does not give the next proxy the password of the one before, though the keychain refused to change it.
func TestProxyOther(t *testing.T) {
	first := httptest.NewServer(&gate{p: twoPeople()})
	defer first.Close()
	var mu sync.Mutex
	var given []string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		given = append(given, r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, `{"success":true,"result":[]}`)
	}))
	defer second.Close()
	k := oneSaved()
	app := throughProxy(t, k, nil, 1120)
	app.WaitFor("id:settings", 5*time.Second)
	openNetwork(app)
	pick(app, "proxy", "Address")
	app.WaitFor("id:proxy-address", 5*time.Second)
	save := func(address, password string) {
		app.Clear("id:proxy-password")
		app.Type("id:proxy-password", password)
		app.Clear("id:proxy-address")
		app.Type("id:proxy-address", address)
		app.Press("id:proxy-save")
	}
	app.Type("id:proxy-user", "ada")
	save(first.URL, "hush")
	app.WaitUntil(5*time.Second, func() bool { return strings.Contains(storedBy(app)["proxy"], `"secret":true`) })
	k.refusing(errors.New("the keyring is locked"))
	save(second.URL, "other")
	app.WaitFor("text:/did not change the proxy.*the keyring is locked/", 5*time.Second)
	k.refusing(nil)
	mu.Lock()
	before := len(given)
	mu.Unlock()
	next := throughProxy(t, k, storedBy(app), 1120)
	// The app that runs still goes on with the password that was typed there, which nothing kept for the next launch.
	typed := "Basic " + base64.StdEncoding.EncodeToString([]byte("ada:other"))
	next.WaitUntil(5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(given[before:], func(g string) bool { return g != typed })
	})
	mu.Lock()
	defer mu.Unlock()
	for _, g := range given[before:] {
		if g != "" && g != typed {
			t.Fatalf("the next launch gives the proxy %q", g)
		}
	}
}

// TestProxyGivenUp leaves the way that is chosen while an address is checked.
func TestProxyGivenUp(t *testing.T) {
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked <- struct{}{}
		<-answer
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	defer server.Close()
	defer close(answer)
	app := throughProxy(t, &memory{kept: map[string]string{}}, nil, 1120)
	app.WaitFor("id:connect", 5*time.Second)
	openNetwork(app)
	pick(app, "proxy", "Address")
	app.WaitFor("id:proxy-address", 5*time.Second)
	app.Type("id:proxy-address", server.URL)
	app.Press("id:proxy-save")
	<-asked
	app.Settle()
	if app.Enabled("id:proxy-address") {
		t.Error("the address can be changed while it is checked")
	}
	pick(app, "proxy", "None")
	answer <- struct{}{}
	for range 20 {
		app.Advance(100 * time.Millisecond)
		time.Sleep(5 * time.Millisecond)
	}
	if v := storedBy(app)["proxy"]; !strings.Contains(v, `"way":"none"`) || strings.Contains(v, server.URL) {
		t.Fatalf("stored %s", v)
	}
	pick(app, "proxy", "Address")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:proxy-address") && app.Enabled("id:proxy-address") })
}

// TestProxyLocked signs in through the proxy after leaving by the lock, which had read nothing of the keychain.
func TestProxyLocked(t *testing.T) {
	g := &gate{p: twoPeople()}
	server := httptest.NewServer(g)
	defer server.Close()
	k := oneSaved()
	k.kept[proxyAccount] = `{"Address":"` + server.URL + `","User":"ada","Password":"hush"}`
	app := throughProxy(t, k, map[string]string{"lock": stores("5"), "proxy": stores(`{"way":"address","address":"` + server.URL + `","secret":true}`)}, 1120)
	app.WaitFor("id:lock-sign-out", 5*time.Second)
	app.Press("id:lock-sign-out")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:connect", 5*time.Second)
	if g.count() != 0 {
		t.Fatal("requests went out behind the lock")
	}
	signInWith(app, "acme-secret")
	inUse(app, "Acme Labs")
}

// TestProxyWays follows the setting from one way to the other.
func TestProxyWays(t *testing.T) {
	nsgotest.StartApp(t, func(app *core.Scope) {
		by := func(p *proxy) string {
			choose := p.road.by.Load().Proxy
			if choose == nil {
				return "straight"
			}
			r := httptest.NewRequest(http.MethodGet, "http://cloudflare.invalid", nil)
			u, err := choose(r)
			// The machine that runs the test may have a proxy of its own.
			environment, _ := http.ProxyFromEnvironment(r)
			switch {
			case err != nil:
				return "nowhere"
			case u == nil && environment == nil || u != nil && environment != nil && *u == *environment:
				return "environment"
			case u == nil:
				return "straight"
			}
			return u.String()
		}
		p := newProxy(app)
		if got := by(p); got != "environment" {
			t.Errorf("a new app goes %s", got)
		}
		p.chooseWay(wayAddress)
		if got := by(p); got != "environment" || p.stored.GetUntracked().Way != wayEnvironment {
			t.Errorf("without an address it goes %s", got)
		}
		p.chooseWay(wayDirect)
		if got := by(p); got != "straight" {
			t.Errorf("without a proxy it goes %s", got)
		}
		p.stored.Set(proxySetting{Way: wayDirect, Address: "socks5://proxy.example.com:1080"})
		p.login = proxyLogin{User: "ada", Password: "hu:sh"}
		p.chooseWay(wayAddress)
		if got := by(p); got != "socks5://ada:hu%3Ash@proxy.example.com:1080" {
			t.Errorf("by an address it goes %s", got)
		}
		p.stored.Set(proxySetting{Way: wayAddress, Address: "ftp://proxy.example.com"})
		p.apply()
		if got := by(p); got != "nowhere" {
			t.Errorf("by an address it cannot read it goes %s", got)
		}
	})
}

func TestParseProxy(t *testing.T) {
	for address, want := range map[string]string{
		"proxy.example.com:8080": "http://proxy.example.com:8080", " https://proxy.example.com/ ": "https://proxy.example.com", "socks5://[2001:db8::1]:1080": "socks5://[2001:db8::1]:1080",
		"http://ada:hush@192.0.2.1:3128": "http://ada:hush@192.0.2.1:3128",
		"":                               "", "http://": "", "http://:8080": "", "ftp://proxy.example.com": "", "http://proxy.example.com/path": "", "http://proxy.example.com?a=b": "", "http://ada:hush@proxy.example.com:port": "",
	} {
		u, err := parseProxy(address)
		if u == nil {
			u = &url.URL{}
		}
		if u.String() != want || (err != nil) != (want == "") {
			t.Errorf("%q gives %q, %v", address, u, err)
		}
		if err != nil && strings.Contains(err.Error(), "hush") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
}

// TestLookProxy saves how the proxy's setting looks, as TestLook does.
func TestLookProxy(t *testing.T) {
	for _, look := range []struct {
		name  string
		width core.Points
	}{{"proxy", 1120}, {"proxy-phone", 390}} {
		app := throughProxy(t, &memory{kept: map[string]string{}}, nil, look.width)
		app.WaitFor("id:connect", 5*time.Second)
		openNetwork(app)
		pick(app, "proxy", "Address")
		app.WaitFor("id:proxy-address", 5*time.Second)
		app.Type("id:proxy-address", "proxy.example.com:8080/path")
		app.Type("id:proxy-user", "ada")
		app.Type("id:proxy-password", "hush")
		app.Press("id:proxy-save")
		app.WaitFor("id:proxy-problem", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name)
	}
}
