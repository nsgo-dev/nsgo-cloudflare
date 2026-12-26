package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// proxyAccount names the proxy's user name and password in the keychain.
const proxyAccount = "proxy"

// The ways to Cloudflare: by the proxy that the environment's variables name, straight, or by the proxy of an address.
const (
	wayEnvironment = ""
	wayDirect      = "none"
	wayAddress     = "address"
)

// proxySetting is what the app's storage has of the proxy.
type proxySetting struct {
	Way string `json:"way,omitempty"`
	// Address has no user name and no password, which the keychain has when Secret says so.
	Address string `json:"address,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
}

// proxyLogin is what the proxy at Address asks for. Another address does not get it, as when the keychain refused to change it with the address.
type proxyLogin struct{ Address, User, Password string }

// road takes the app's requests to Cloudflare. Each way has connections of its own, so that none goes by the one before.
type road struct {
	by atomic.Pointer[http.Transport]
}

func (r *road) RoundTrip(q *http.Request) (*http.Response, error) { return r.by.Load().RoundTrip(q) }

// take has the next requests go by proxy.
func (r *road) take(proxy func(*http.Request) (*url.URL, error)) {
	if before := r.by.Swap(session.Transport(proxy)); before != nil {
		before.CloseIdleConnections()
	}
}

// proxy is the setting, what is typed for it, and the road it leads to.
type proxy struct {
	road   *road
	stored preference[proxySetting]
	login  proxyLogin
	// way, address, user and password are the form's, and stay while the settings close.
	way, address, user, password *core.Signal[string]
	task                         *kit.Task
}

func newProxy(app *core.Scope) *proxy {
	text := func() *core.Signal[string] { return core.NewSignal(app, "") }
	p := &proxy{road: &road{}, stored: newPreference[proxySetting](app, "proxy"), way: text(), address: text(), user: text(), password: text(), task: kit.NewTask(app)}
	set := p.stored.GetUntracked()
	p.way.Set(set.Way)
	p.address.Set(set.Address)
	p.apply()
	return p
}

// apply sends the next requests the way that is stored.
func (p *proxy) apply() {
	set := p.stored.GetUntracked()
	switch set.Way {
	case wayDirect:
		p.road.take(nil)
	case wayAddress:
		u, err := parseProxy(set.Address)
		if err != nil {
			// What cannot be read must not send the requests past the proxy.
			p.road.take(func(*http.Request) (*url.URL, error) { return nil, err })
			return
		}
		p.road.take(http.ProxyURL(p.login.on(u)))
	default:
		p.road.take(http.ProxyFromEnvironment)
	}
}

func (l proxyLogin) on(u *url.URL) *url.URL {
	with := *u
	if l.User != "" {
		with.User = url.UserPassword(l.User, l.Password)
	}
	return &with
}

// errProxyAddress says that an address is none of a proxy. It does not repeat it, since a password may be in it.
var errProxyAddress = errors.New("not the address of a proxy")

// parseProxy reads an address, an HTTP proxy's when it names no scheme.
func parseProxy(address string) (*url.URL, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errProxyAddress
	}
	switch u.Scheme {
	case "http", "https", "socks5":
	default:
		return nil, errProxyAddress
	}
	u.Path = ""
	return u, nil
}

// patience is how long the check of a proxy waits for an answer.
const patience = 20 * time.Second

// check asks Cloudflare for its public addresses by u, without the credentials of anybody signed in.
func check(ctx context.Context, base string, u *url.URL) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	t := session.Transport(http.ProxyURL(u))
	defer t.CloseIdleConnections()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(cmp.Or(base, session.DefaultBaseURL), "/")+"/ips", nil)
	if err != nil {
		return err
	}
	r, err := t.RoundTrip(q)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	var answer struct {
		Success bool `json:"success"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&answer) != nil || !answer.Success {
		return errors.New(r.Status)
	}
	return nil
}

// readProxy gives the road what the keychain has for it, before then sends anything.
func (s *state) readProxy(then func()) {
	p := s.proxy
	if !p.stored.GetUntracked().Secret {
		then()
		return
	}
	var l proxyLogin
	s.inTurn(func() error {
		text, _, err := s.secrets.Get(proxyAccount)
		if err == nil {
			// What does not decode is no login, which the proxy will ask for.
			_ = json.Unmarshal([]byte(text), &l)
		}
		return err
	}, func(error) {
		if l.Address != p.stored.GetUntracked().Address {
			l = proxyLogin{}
		}
		p.login = l
		p.user.Set(l.User)
		p.password.Set(l.Password)
		p.apply()
		then()
	})
}

// chooseWay changes the way at once, except to an address that is still to be given. An address being checked is given up for it.
func (p *proxy) chooseWay(way string) {
	p.task.Stop()
	p.way.Set(way)
	set := p.stored.GetUntracked()
	if way == wayAddress && set.Address == "" {
		return
	}
	set.Way = way
	p.stored.Set(set)
	p.apply()
}

// saveProxy keeps the proxy that is typed once Cloudflare answers through it, and then runs done.
func (s *state) saveProxy(done func()) {
	p := s.proxy
	u, err := parseProxy(p.address.GetUntracked())
	l := proxyLogin{User: strings.TrimSpace(p.user.GetUntracked()), Password: p.password.GetUntracked()}
	if err == nil && u.User != nil {
		l.User = u.User.Username()
		l.Password, _ = u.User.Password()
		u.User = nil
	}
	if l.User == "" {
		l = proxyLogin{}
	} else if err == nil {
		l.Address = u.String()
	}
	p.task.RunQuiet(func(ctx context.Context) error {
		if err != nil {
			return err
		}
		return check(ctx, s.config.BaseURL, l.on(u))
	}, func() {
		if p.way.GetUntracked() != wayAddress {
			// The answer came as the user chose another way.
			return
		}
		before := p.stored.GetUntracked()
		p.login = l
		p.stored.Set(proxySetting{Way: wayAddress, Address: u.String(), Secret: before.Secret})
		p.apply()
		p.address.Set(u.String())
		p.user.Set(l.User)
		p.password.Set(l.Password)
		s.keepProxyLogin(l, before.Secret)
		done()
	})
}

// keepProxyLogin has the keychain keep l, or nothing when it is empty and the keychain had one.
func (s *state) keepProxyLogin(l proxyLogin, had bool) {
	if l.User == "" && !had {
		return
	}
	s.inTurn(func() error {
		if l.User == "" {
			return s.secrets.Delete(proxyAccount)
		}
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		return s.secrets.Set(proxyAccount, string(data))
	}, func(err error) {
		if err != nil {
			s.notice.Set(locales.ProxyNotKept(s.app, session.Message(err)))
			return
		}
		set := s.proxy.stored.GetUntracked()
		set.Secret = l.User != ""
		s.proxy.stored.Set(set)
	})
}

// network are the settings of the way to Cloudflare.
func (s *state) network(cx *core.Scope, inset core.Edges) core.Node {
	p := s.proxy
	field := func(label string, value *core.Signal[string], placeholder string, masked bool, id string) core.Node {
		return core.VStack(core.Style{Gap: 6}, core.Text{Content: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
			ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: placeholder, Masked: masked, Disabled: p.task.Busy, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id})
	}
	return core.VStack(core.Style{Gap: 16, Padding: inset},
		core.HStack(core.Style{Gap: 12, AlignItems: core.AlignCenter},
			core.Text{Content: locales.Proxy(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorText, FlexGrow: 1, FlexShrink: core.Shrink(1)})},
			ui.Select[string]{Label: locales.Proxy(cx), Value: p.way.Get, OnChange: p.chooseWay, TestID: "proxy", Style: core.Style{Width: core.Pt(200)}, Options: []ui.Option[string]{
				{Value: wayDirect, Label: locales.None(cx)}, {Value: wayEnvironment, Label: locales.ProxyEnvironment(cx)}, {Value: wayAddress, Label: locales.ProxyOwn(cx)}}}),
		core.Show{When: func() bool { return p.way.Get() == wayAddress }, Then: func(cx *core.Scope) core.Node {
			save := func() {
				s.saveProxy(func() { cx.Run(func() { kit.Notify(cx, locales.ProxyWorks(cx)) }) })
			}
			return core.VStack(core.Style{Gap: 12},
				field(locales.ProxyAddress(cx), p.address, "http://proxy.example.com:8080", false, "proxy-address"),
				field(locales.ProxyUser(cx), p.user, "", false, "proxy-user"),
				field(locales.ProxyPassword(cx), p.password, "", true, "proxy-password"),
				core.Show{When: func() bool { return p.task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return p.explain(cx) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "proxy-problem"}
				}},
				core.HStack(core.Style{}, ui.Button{Text: locales.ProxySave(cx), Icon: lucide.Check, Busy: p.task.Busy, Disabled: func() bool { return strings.TrimSpace(p.address.Get()) == "" }, OnPress: save, TestID: "proxy-save"}))
		}})
}

func (p *proxy) explain(cx *core.Scope) string {
	err := p.task.Err()
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errProxyAddress):
		return locales.ProxyInvalid(cx)
	}
	return locales.ProxyFailed(cx, session.Message(err))
}
