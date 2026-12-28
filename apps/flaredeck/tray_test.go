package main

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// asked counts the requests for what the tray tells.
type asked struct {
	people
	mu    sync.Mutex
	lists int
}

func (a *asked) RoundTrip(r *http.Request) (*http.Response, error) {
	// The SDK asks for one page more than there are.
	if strings.HasSuffix(r.URL.Path, "/cfd_tunnel") && r.URL.Query().Get("page") == "" {
		a.mu.Lock()
		a.lists++
		a.mu.Unlock()
	}
	return a.people.RoundTrip(r)
}

func (a *asked) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lists
}

// queues opens at a page that asks for none of what the tray tells.
var queues = stores(`{"service":"queues"}`)

const pinnedPages = `{"credentials":{"` + cftest.AccountID + `":{"pinned":[{"service":"zones","item":"` + cftest.ZoneID + `","page":"dns","name":"example.com"},{"service":"workers","item":"acme-api","name":"acme-api"},{"service":"zones","item":"` + cftest.ZoneID + `","name":"example.com"}]}}}`

// placed is the app on a desktop, signed in, with what an earlier run stored beside the page it opens at and the pins.
func placed(t *testing.T, os core.OS, d *doorman, r http.RoundTripper, stored map[string]string) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	kept := map[string]string{"console.place": queues, "marks": stores(pinnedPages)}
	for k, v := range stored {
		kept[k] = v
	}
	return nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: r}}, oneSaved()) }, nsgotest.Size(1120, 720), nsgotest.Storage(kept),
		nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomDesktop, Locale: "en-US", Lifecycle: core.LifecycleActive}), func(a *nsgotest.App) {
			a.DeviceCredentialAvailable = true
			a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
		})
}

// says waits until the tray's tooltip does.
func says(t *testing.T, app *nsgotest.App, text string) {
	t.Helper()
	app.WaitUntil(5*time.Second, func() bool { all := app.Trays(); return len(all) == 1 && strings.Contains(all[0].Tooltip, text) })
}

// trayLabels are what the tray's menu has, less the lines.
func trayLabels(app *nsgotest.App) []string {
	app.ClickTray("index:0", core.MouseButtonRight)
	labels := labelsOf(app.PopupMenu)
	app.ClosePopup()
	return labels
}

func labelsOf(items []nsgotest.MenuItem) []string {
	var labels []string
	for _, m := range items {
		if !m.Separator {
			labels = append(labels, m.Label)
		}
	}
	return labels
}

func chooseTray(app *nsgotest.App, path ...string) {
	app.ClickTray("index:0", core.MouseButtonRight)
	app.ChoosePopup(path...)
	app.Settle()
}

// windowsOf are the app's windows without the tray's icon.
func windowsOf(app *nsgotest.App) []*nsgotest.Surface {
	return slices.DeleteFunc(app.Surfaces(), func(s *nsgotest.Surface) bool { return s.Config().Kind == nsgotest.SurfaceTrayIcon })
}

const troubles = "2 tunnels lost connections · 2 websites not active · 1 deployment failed"

// TestTray is there once the user wants it, and says how the account is as the home page counts it.
func TestTray(t *testing.T) {
	onlyHeadless(t)
	for _, width := range []core.Points{1120, 360} {
		app := guarded(t, &doorman{}, &counted{people: twoPeople()}, oneSaved(), nil, width, core.OSMacOS)
		inUse(app, "Acme Labs")
		if len(app.Trays()) != 0 {
			t.Fatal("there is an icon nobody asked for")
		}
		app.Press("id:settings")
		app.WaitFor("id:tray", 5*time.Second)
		if v := app.Find("id:tray"); v.Props.Label == "" {
			t.Error("the switch has no name")
		}
		app.Press("id:tray")
		says(t, app, "Flaredeck · "+troubles)
		fits(t, app, width)
		app.Press("id:tray")
		app.Settle()
		if len(app.Trays()) != 0 {
			t.Fatal("the icon stays after it was turned off")
		}
		app.CloseWindow()
		app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
	}
}

// TestTrayAsks asks Cloudflare while the icon is there and the app is open, and no more often than every five minutes whatever the user does.
func TestTrayAsks(t *testing.T) {
	onlyHeadless(t)
	d, r := &doorman{answer: core.BiometricSuccess}, &asked{people: twoPeople()}
	app := placed(t, core.OSWindows, d, r, nil)
	inUse(app, "Acme Labs")
	app.Advance(2 * healthEvery)
	if r.count() != 0 {
		t.Fatalf("Cloudflare was asked %d times without an icon", r.count())
	}
	second := another(app)
	app.Press("id:settings")
	pick(app, "lock-after", "After 5 minutes")
	app.Press("id:tray")
	says(t, app, troubles)
	app.Press("id:tray")
	app.Press("id:tray")
	says(t, app, troubles)
	app.Press("role:button Close")
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	says(t, app, "Flaredeck is locked")
	if labels := trayLabels(app); !slices.Equal(labels, []string{"Flaredeck is locked", "Open Flaredeck", "Quit Flaredeck"}) {
		t.Errorf("the menu of a locked app has %q", labels)
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	says(t, app, troubles)
	if r.count() != 1 {
		t.Fatalf("Cloudflare was asked %d times within five minutes", r.count())
	}
	second.Close()
	app.Advance(healthEvery)
	app.WaitUntil(5*time.Second, func() bool { return r.count() == 2 })
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.Settle()
	app.Advance(3 * healthEvery)
	if r.count() != 2 {
		t.Fatalf("a locked app asked: %d times", r.count())
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitUntil(5*time.Second, func() bool { return r.count() == 3 })
	choose(app, "id:sign-out")
	says(t, app, "Signed out")
	app.Advance(3 * healthEvery)
	if labels := trayLabels(app); r.count() != 3 || !slices.Equal(labels, []string{"Signed out", "Open Flaredeck", "Quit Flaredeck"}) {
		t.Errorf("signed out, it asked %d times and has %q", r.count(), labels)
	}
}

// TestTrayRefused says what could not be read rather than that all is well.
func TestTrayRefused(t *testing.T) {
	onlyHeadless(t)
	p := twoPeople()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	for _, path := range []string{"GET /accounts/{account}/pages/projects", "GET /accounts/{account}/cfd_tunnel"} {
		p["acme-secret"].Handle(path, refuse)
	}
	app := placed(t, core.OSMacOS, &doorman{}, p, map[string]string{"tray": stores("true")})
	says(t, app, "2 websites not active · Not everything could be checked")
	p["acme-secret"].Handle("GET /zones", refuse)
	app.Advance(healthEvery)
	says(t, app, "Cloudflare could not be asked")

	p = twoPeople()
	p["acme-secret"].Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": "Acme Labs"}, {"id": "0000000000000000000000000000beef", "name": "Zebra"}})
	})
	app = placed(t, core.OSMacOS, &doorman{}, p, map[string]string{"tray": stores("true")})
	says(t, app, "Acme Labs · "+troubles)
}

// TestTrayHidden leaves out what the user has not in the sidebar, as the home page does, and does not ask for it.
func TestTrayHidden(t *testing.T) {
	onlyHeadless(t)
	r := &asked{people: twoPeople()}
	app := placed(t, core.OSMacOS, &doorman{}, r, map[string]string{"tray": stores("true"), "sidebar": stores(`{"hidden":["tunnels"]}`)})
	is := func(text string) {
		t.Helper()
		app.WaitUntil(5*time.Second, func() bool { all := app.Trays(); return len(all) == 1 && all[0].Tooltip == "Flaredeck · "+text })
	}
	is("2 websites not active · 1 deployment failed")
	if r.count() != 0 {
		t.Errorf("the tunnels were asked for %d times", r.count())
	}
	app.Press("id:settings")
	app.WaitFor("id:settings-nav-sidebar", 5*time.Second)
	app.Press("id:settings-nav-sidebar")
	app.WaitFor("id:show-pages", 5*time.Second)
	app.Press("id:show-pages")
	is("2 websites not active")
	app.Press("id:show-tunnels")
	is("2 websites not active · Not everything could be checked")
	app.Advance(healthEvery)
	is("2 tunnels lost connections · 2 websites not active")
	app.Press("id:show-tunnels")
	app.Press("id:show-zones")
	is("Nothing to check")
}

// TestTrayLink opens a window for a link that has to wait or leads nowhere, where the icon has kept the app without one.
func TestTrayLink(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := placed(t, core.OSWindows, d, twoPeople(), map[string]string{"tray": stores("true"), "lock": stores("5")})
	says(t, app, troubles)
	leave := func() {
		t.Helper()
		windowsOf(app)[0].Close()
		app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 0 })
	}
	leave()
	app.OpenLinks("flaredeck://nowhere/at-all")
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
	windowsOf(app)[0].WaitFor("id:notice", 5*time.Second)
	leave()
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	says(t, app, "Flaredeck is locked")
	app.OpenLinks(linkTo(cftest.AccountID, console.Place{Service: "workers", Item: "acme-api"}))
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
	w := windowsOf(app)[0]
	w.WaitFor("id:unlock", 5*time.Second)
	d.answer = core.BiometricSuccess
	w.Press("id:unlock")
	w.WaitFor("id:worker", 5*time.Second)
}

// TestTrayPressed opens a window for a notification that is pressed after the last one was closed, at the lock while the app is locked.
func TestTrayPressed(t *testing.T) {
	onlyHeadless(t)
	d := &doorman{answer: core.BiometricSuccess}
	app := placed(t, core.OSWindows, d, twoPeople(), map[string]string{"tray": stores("true"), "lock": stores("5")})
	says(t, app, troubles)
	leave := func() {
		t.Helper()
		windowsOf(app)[0].Close()
		app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 0 })
	}
	leave()
	press(app, "workers")
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
	windowsOf(app)[0].WaitFor("id:script-acme-api", 5*time.Second)
	leave()
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	says(t, app, "Flaredeck is locked")
	press(app, "queues")
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
	w := windowsOf(app)[0]
	w.WaitFor("id:unlock", 5*time.Second)
	d.answer = core.BiometricSuccess
	w.Press("id:unlock")
	w.WaitFor("id:queue", 5*time.Second)
}

// TestTrayPurgeLocked does not ask over the lock, where anybody could answer.
func TestTrayPurgeLocked(t *testing.T) {
	onlyHeadless(t)
	t.Setenv(tokenVariable, "")
	d := &doorman{answer: core.BiometricSuccess}
	var s *state
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		s = open(app, session.Config{HTTPClient: &http.Client{Transport: twoPeople()}}, oneSaved())
	}, nsgotest.Size(1120, 720), nsgotest.Storage(map[string]string{"console.place": queues, "lock": stores("5")}), nsgotest.Environment(environmentOf(core.LifecycleActive)), func(a *nsgotest.App) {
		a.DeviceCredentialAvailable = true
		a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
	})
	inUse(app, "Acme Labs")
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	app.WaitFor("id:unlock", 5*time.Second)
	app.Post(func() {
		s.purge(s.session.GetUntracked(), console.Mark{Place: console.Place{Service: "zones", Item: cftest.ZoneID}, Name: "example.com"})
	})
	app.Settle()
	app.Advance(time.Second)
	if app.Exists("text:/example.com/") {
		t.Error("the question is over the lock")
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitFor("text:Purge everything cached for example.com?", 5*time.Second)
}

// TestTrayMenu opens what is pinned, and empties the cache of a pinned website once the user agrees.
func TestTrayMenu(t *testing.T) {
	onlyHeadless(t)
	p := twoPeople()
	app := placed(t, core.OSWindows, &doorman{}, p, map[string]string{"tray": stores("true")})
	says(t, app, troubles)
	want := []string{troubles, "example.com · DNS", "acme-api", "example.com", "Purge cache", "Open Flaredeck", "New window", "Quit Flaredeck"}
	if labels := trayLabels(app); !slices.Equal(labels, want) {
		t.Fatalf("the menu has %q, not %q", labels, want)
	}
	chooseTray(app, "acme-api")
	app.WaitFor("id:worker", 5*time.Second)
	chooseTray(app, troubles)
	app.WaitFor("role:header Home", 5*time.Second)

	p["acme-secret"].Handle("POST /zones/{zone}/purge_cache", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	chooseTray(app, "Purge cache", "example.com…")
	app.WaitFor("text:Purge everything cached for example.com?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", 5*time.Second)
	purged := make(chan string, 2)
	p["acme-secret"].Handle("POST /zones/{zone}/purge_cache", func(r *cftest.Request) cftest.Response {
		purged <- r.PathValue("zone")
		return cftest.Result(map[string]any{"id": r.PathValue("zone")})
	})
	app.Press("id:confirm-action")
	app.WaitFor("text:The cache of example.com is purged.", 5*time.Second)
	if zone := <-purged; zone != cftest.ZoneID || len(purged) != 0 {
		t.Errorf("the cache of %s was purged, and %d more", zone, len(purged))
	}
	chooseTray(app, "New window")
	if n := len(windowsOf(app)); n != 2 {
		t.Errorf("%d windows after New window", n)
	}
}

// TestTrayKeeps has the app go on without a window, and open one again where the last one was.
func TestTrayKeeps(t *testing.T) {
	onlyHeadless(t)
	for _, os := range []core.OS{core.OSWindows, core.OSMacOS} {
		app := placed(t, os, &doorman{}, twoPeople(), map[string]string{"tray": stores("true")})
		says(t, app, troubles)
		app.Press("id:service-tokens")
		app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
		fill(app)
		if app.CloseWindow() {
			t.Fatalf("%v: the window went with what was not saved", os)
		}
		app.WaitFor("id:confirm", 5*time.Second)
		app.Press("id:confirm-action")
		app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 0 })
		if app.Quits != 0 {
			t.Fatalf("%v: the app quit with its last window", os)
		}
		chooseTray(app, "Open Flaredeck")
		if n := len(windowsOf(app)); n != 1 {
			t.Fatalf("%v: %d windows are open", os, n)
		}
		w := windowsOf(app)[0]
		w.WaitUntil(5*time.Second, func() bool { return w.Exists("id:add") && w.Enabled("id:add") })
		w.Close()
		app.Launch(nsgotest.Launch{})
		if n := len(windowsOf(app)); n != 1 {
			t.Fatalf("%v: reopening the app left %d windows", os, n)
		}
		windowsOf(app)[0].Close()
		chooseTray(app, "Purge cache", "example.com…")
		w = windowsOf(app)[0]
		w.WaitFor("id:confirm", 5*time.Second)
		w.Press("id:confirm-cancel")
		w.Close()
		chooseTray(app, "acme-api")
		w = windowsOf(app)[0]
		w.WaitFor("id:worker", 5*time.Second)
		chooseTray(app, "Quit Flaredeck")
		app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
	}
}

// TestTrayMissing does not leave the app running where nobody would find it.
func TestTrayMissing(t *testing.T) {
	onlyHeadless(t)
	app := placed(t, core.OSLinux, &doorman{}, twoPeople(), map[string]string{"tray": stores("true")})
	says(t, app, troubles)
	app.SetTrayVisible("index:0", false)
	app.Press("id:settings")
	app.WaitFor("text:/no place for the icon/", 5*time.Second)
	if app.Exists("text:/^Without a window/") {
		t.Error("the settings promise a start without a window, which needs the icon")
	}
	app.SetTrayVisible("index:0", true)
	app.WaitFor("text:/without a window/", 5*time.Second)
	app.CloseWindow()
	if app.Quits != 0 || len(windowsOf(app)) != 0 {
		t.Fatal("the app did not go on without its window")
	}
	app.SetTrayVisible("index:0", false)
	app.WaitUntil(5*time.Second, func() bool { return len(windowsOf(app)) == 1 })
	windowsOf(app)[0].Close()
	app.WaitUntil(5*time.Second, func() bool { return app.Quits == 1 })
}

// TestTrayPhone offers no icon where there is no place for one.
func TestTrayPhone(t *testing.T) {
	onlyHeadless(t)
	t.Setenv(tokenVariable, "")
	app := nsgotest.StartApp(t, alone, nsgotest.Size(360, 720), nsgotest.Storage(map[string]string{"tray": stores("true")}), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:start", 5*time.Second)
	if app.Exists("id:tray") || len(app.Trays()) != 0 {
		t.Error("a phone has a tray")
	}
}

// TestDockMenu has the pins beside a new window, and nothing of an account that is not open, nor on Windows, which keeps the menu while the app does not run, of one that is not to stay.
func TestDockMenu(t *testing.T) {
	onlyHeadless(t)
	pins := []string{"example.com · DNS", "acme-api", "example.com"}
	is := func(app *nsgotest.App, want ...string) {
		t.Helper()
		app.WaitUntil(5*time.Second, func() bool { return slices.Equal(labelsOf(app.DockMenu), want) })
	}
	d := &doorman{answer: core.BiometricSuccess}
	app := placed(t, core.OSWindows, d, twoPeople(), nil)
	is(app, append([]string{"New window"}, pins...)...)
	app.ChooseDockMenu("acme-api")
	app.WaitFor("id:worker", 5*time.Second)
	app.ChooseDockMenu("New window")
	if n := len(windowsOf(app)); n != 2 {
		t.Errorf("%d windows after New window", n)
	}
	app.Press("id:settings")
	pick(app, "lock-after", "After 5 minutes")
	is(app, "New window")
	pick(app, "lock-after", "Off")
	is(app, append([]string{"New window"}, pins...)...)
	app.Press("id:sign-out")
	app.WaitFor("id:connect", 5*time.Second)
	is(app)
	app.Press("id:demo")
	pinWorker(app)
	is(app, "New window")

	d.answer = core.BiometricCancelled
	app = placed(t, core.OSMacOS, d, twoPeople(), map[string]string{"lock": stores("5")})
	app.WaitFor("id:unlock", 5*time.Second)
	is(app)
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	is(app, pins...)
	d.answer = core.BiometricCancelled
	app.SimulateSystemWake()
	is(app)
}

// TestLookTray saves how the setting and the question look, as TestLook does. The icon and its menu are the system's.
func TestLookTray(t *testing.T) {
	for _, look := range []struct {
		name  string
		width core.Points
		lang  string
	}{{"tray", 1120, `""`}, {"tray-phone", 390, `""`}, {"tray-chinese", 1120, `"zh-Hans"`}} {
		var s *state
		t.Setenv(tokenVariable, "")
		app := nsgotest.StartApp(t, func(app *core.Scope) { s = open(app, session.Config{}, app.Secrets()) }, nsgotest.Size(look.width, 720), nsgotest.Storage(map[string]string{"language": stores(look.lang)}), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
		app.WaitFor("id:connect", 5*time.Second)
		app.Press("id:demo")
		app.WaitFor("id:services", 5*time.Second)
		app.Press("id:settings")
		app.WaitFor("id:tray", 5*time.Second)
		app.Press("id:tray")
		app.Advance(time.Second)
		app.Screenshot(look.name + "-setting")
		app.Press("id:tray")
		app.Post(func() {
			s.windows[0].settingsOpen.Set(false)
			s.purge(s.session.GetUntracked(), console.Mark{Place: console.Place{Service: "zones", Item: cftest.ZoneID}, Name: "example.com"})
		})
		app.WaitFor("id:confirm", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name + "-purge")
	}
}
