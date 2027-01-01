package devices_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func show(t *testing.T, s *session.Session, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return devices.View{Session: s, AccountID: cftest.AccountID} }, nsgotest.Size(width, 760), nsgotest.Environment(env))
	app.WaitFor("text:ACME-LT-014", wait)
	return app
}

func desktop(t *testing.T, s *cftest.Server) *nsgotest.App {
	t.Helper()
	return show(t, s.Session(), 1000, core.Environment{})
}

func openDevice(app *nsgotest.App, name string) {
	app.Press("text:" + name)
	app.WaitFor("id:device-page", wait)
	app.WaitFor("id:registrations", wait)
}

func openProfile(app *nsgotest.App, name string) {
	app.Press("id:tab-profiles")
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:profile-page", wait)
	app.WaitUntil(wait, func() bool { return !app.Exists("text:…") })
}

// row is the selector of a profile's row.
func row(t *testing.T, s *cftest.Server, name string) string {
	return "id:profile-" + profile(t, s, name).ID
}

func confirm(app *nsgotest.App) {
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm-action", wait)
}

func menu(app *nsgotest.App, item string) {
	app.Press("id:more")
	app.WaitFor("id:"+item, wait)
	app.Press("id:" + item)
}

func TestRevokeDevice(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	openDevice(app, "ACME-LT-014")
	app.WaitFor("id:owner >> text:leo@example.com", wait)
	app.WaitFor("text:PF4ACME14", wait)
	app.Press("id:revoke")
	app.WaitFor("text:Revoke access of ACME-LT-014?", wait)
	confirm(app)
	app.WaitForGone("id:revoke", wait)
	app.WaitFor("id:restore", wait)
	if n := device(t, s, "ACME-LT-014").Active; n != 0 {
		t.Fatalf("%d registrations may still connect", n)
	}
	app.Press("id:restore")
	app.WaitForGone("id:restore", wait)
	app.WaitFor("id:revoke", wait)
	if n := device(t, s, "ACME-LT-014").Active; n != 1 {
		t.Fatalf("%d registrations may connect", n)
	}
	menu(app, "delete")
	confirm(app)
	app.WaitForGone("id:device-page", wait)
	app.WaitForGone("text:ACME-LT-014", wait)
}

// TestRevokeRefused shows what Cloudflare said where the question is.
func TestRevokeRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/devices/physical-devices/{id}/revoke", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 2000, "device is managed elsewhere")
	})
	app := desktop(t, s)
	openDevice(app, "Pixel 9")
	app.Press("id:revoke")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:/device is managed elsewhere/", wait)
	app.Press("id:confirm-cancel")
	app.WaitFor("id:revoke", wait)
}

func TestFindDevice(t *testing.T) {
	app := desktop(t, cftest.Demo())
	app.Type("id:search", "sam@")
	app.WaitForGone("text:ACME-LT-014", wait)
	app.WaitFor("text:CONTRACT-03", wait)
	app.Press("id:access")
	app.WaitFor("id:access-active", wait)
	app.Press("id:access-active")
	app.WaitFor("id:no-match", wait)
	app.Clear("id:search")
	app.WaitFor("text:ACME-LT-014", wait)
	if app.Exists("text:CONTRACT-03") {
		t.Fatal("a revoked device is among the active ones")
	}
}

// TestLoadMore brings the devices after the first page as the list ends, those that were there already once.
func TestLoadMore(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:device", 5000)
		return app.Exists("text:training-50")
	})
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:device", 5000)
		return app.Exists("text:Unnamed device")
	})
}

func TestAddProfile(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("id:tab-profiles")
	app.WaitFor("text:Contractors", wait)
	app.Press("id:add")
	app.WaitFor("id:profile-form", wait)
	app.Type("id:profile-name", "Interns")
	if app.Enabled("id:profile-form-submit") {
		t.Fatal("a profile for no device can be saved")
	}
	app.Type("id:profile-match-field", `os.name == "mac"`)
	app.Clear("id:support-url")
	app.Type("id:support-url", "support")
	app.WaitFor("id:bad-url", wait)
	app.Clear("id:support-url")
	app.WaitForGone("id:bad-url", wait)
	app.Press("id:mode")
	app.WaitFor("id:mode-1dot1", wait)
	app.Press("id:mode-1dot1")
	app.Press("id:locked")
	app.Press("id:profile-form-submit")
	app.WaitForGone("id:profile-form", wait)
	app.WaitFor("id:profile-page >> text:Interns", wait)
	if p := profile(t, s, "Interns"); p.Mode != devices.DNSOnly || !p.Locked || !p.Leave || p.SupportURL != "" || p.Match != `os.name == "mac"` {
		t.Fatalf("saved %+v", p)
	}
	menu(app, "delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "Interns")
	confirm(app)
	app.WaitForGone("id:profile-page", wait)
	app.WaitForGone("text:Interns", wait)
}

func TestEditProfile(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	openProfile(app, "Kiosks")
	app.WaitFor("text:/service_mode_v2.port: 40000/", wait)
	app.Press("id:edit")
	app.WaitFor("id:profile-form", wait)
	app.Type("id:profile-description", "In the lobby")
	app.Press("id:profile-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-cancel")
	app.Press("id:leave")
	app.Press("id:profile-form-submit")
	app.WaitForGone("id:profile-form", wait)
	app.WaitFor("id:profile-page >> text:In the lobby", wait)
	if p := profile(t, s, "Kiosks"); p.Description != "In the lobby" || !p.Leave || p.Mode != devices.Proxy {
		t.Fatalf("saved %+v", p)
	}
}

// TestProfileChangedElsewhere refuses to replace a name somebody else has given since.
func TestProfileChangedElsewhere(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	openProfile(app, "Kiosks")
	app.Press("id:edit")
	app.WaitFor("id:profile-form", wait)
	old := profile(t, s, "Kiosks")
	next := old
	next.Name = "Lobby"
	if _, err := client(s).UpdateProfile(t.Context(), cftest.AccountID, old, next); err != nil {
		t.Fatal(err)
	}
	app.Type("id:profile-name", " Berlin")
	app.Press("id:profile-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	profile(t, s, "Lobby")
}

func TestOrder(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("id:tab-profiles")
	app.WaitFor("text:Contractors", wait)
	line := row(t, s, "Kiosks")
	app.Press(line + " >> id:profile-enabled")
	app.WaitUntil(wait, func() bool { return profile(t, s, "Kiosks").Enabled })
	for _, step := range []struct{ item, want string }{{"profile-up", "Engineers,Kiosks,Contractors,"}, {"profile-top", "Kiosks,Engineers,Contractors,"}, {"profile-down", "Engineers,Kiosks,Contractors,"}, {"profile-bottom", "Engineers,Contractors,Kiosks,"}} {
		app.WaitUntil(wait, func() bool { return app.Enabled(line + " >> id:profile-enabled") })
		app.Press(line + " >> id:profile-menu")
		app.WaitFor("id:"+step.item, wait)
		app.Press("id:" + step.item)
		app.WaitUntil(wait, func() bool { return names(profiles(t, s)) == step.want })
	}
	if app.Exists("id:profile-default >> id:profile-menu") || app.Exists("id:profile-default >> id:profile-enabled") {
		t.Fatal("the default profile can be moved or switched")
	}
}

func TestSplitTunnels(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	openProfile(app, "Engineers")
	app.WaitFor("text:Only 3 destinations", wait)
	app.Press("id:split")
	app.WaitFor("text:Only this traffic goes through Cloudflare.", wait)
	app.Press("id:add-routes")
	app.WaitFor("id:routes-form", wait)
	app.Type("id:routes-text", "10.30.0.0/16, Lab\nnot a host")
	app.WaitFor("id:bad-route", wait)
	app.Clear("id:routes-text")
	app.Type("id:routes-text", "10.30.0.0/16, Lab")
	app.Press("id:routes-form-submit")
	app.WaitForGone("id:routes-form", wait)
	app.WaitFor("text:10.30.0.0/16", wait)
	app.Press("label:Remove 2001:db8:40::/48")
	confirm(app)
	app.WaitForGone("text:2001:db8:40::/48", wait)
	menu(app, "turn")
	app.WaitFor("text:/take the place of the 3 destinations/", wait)
	app.Type("id:routes-text", "192.168.0.0/16\nmeet.example.org")
	if _, err := client(s).AddRoutes(t.Context(), cftest.AccountID, profile(t, s, "Engineers").ID, true, devices.Route{Address: "10.50.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	app.Press("id:routes-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	app.Press("id:routes-form-cancel")
	confirm(app)
	app.WaitForGone("id:routes-form", wait)
	// Closed after that, the form loads what there is now.
	app.WaitFor("text:10.50.0.0/16", wait)
	menu(app, "turn")
	app.WaitFor("text:/take the place of the 4 destinations/", wait)
	app.Type("id:routes-text", "192.168.0.0/16\nmeet.example.org")
	app.Press("id:routes-form-submit")
	app.WaitFor("text:All traffic but this goes through Cloudflare.", wait)
	menu(app, "turn")
	app.WaitFor("text:/take the place of the 2 destinations/", wait)
	app.Press("id:routes-form-cancel")
	app.WaitForGone("id:routes-form", wait)
	now, err := client(s).Split(t.Context(), cftest.AccountID, profile(t, s, "Engineers").ID)
	if err != nil || now.Only || len(now.Routes) != 2 || now.Routes[1].Host != "meet.example.org" {
		t.Fatalf("saved %+v, %v", now, err)
	}
	app.Press("label:Back")
	app.WaitForGone("id:split-page", wait)
	app.WaitFor("text:All but 2 destinations", wait)
}

func TestLocalDomains(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	openProfile(app, "Default")
	app.WaitFor("text:14 domains", wait)
	app.Press("id:locals")
	app.WaitFor("text:home.arpa", wait)
	app.Press("id:add-local")
	app.WaitFor("id:local-form", wait)
	app.Type("id:local-suffix", "*.Lab.example.com")
	app.Type("id:local-servers", "10.0.0.53, dns")
	app.WaitFor("id:bad-server", wait)
	app.Clear("id:local-servers")
	app.Type("id:local-servers", "10.0.0.53, 10.0.1.53")
	app.Press("id:local-form-submit")
	app.WaitForGone("id:local-form", wait)
	app.WaitFor("text:lab.example.com", wait)
	app.Press("text:lab.example.com")
	app.WaitFor("id:local-form", wait)
	app.Type("id:local-description", "Test machines")
	app.Press("id:local-form-submit")
	app.WaitForGone("id:local-form", wait)
	list, err := client(s).Locals(t.Context(), cftest.AccountID, "")
	if last := list[len(list)-1]; err != nil || last.Suffix != "lab.example.com" || !slices.Equal(last.Servers, []string{"10.0.0.53", "10.0.1.53"}) || last.Description != "Test machines" {
		t.Fatalf("saved %+v, %v", list, err)
	}
	app.Press("label:Remove lab.example.com")
	confirm(app)
	app.WaitForGone("text:lab.example.com", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /accounts/{account}/devices/physical-devices", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result([]any{})
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return devices.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(940, 760))
	app.WaitFor("text:/lacks the permission/", wait)
	app.Press("id:tab-profiles")
	app.WaitFor("text:Contractors", wait)
	app.Press("id:tab-devices")
	refuse = false
	app.Press("id:retry")
	app.WaitFor("id:no-devices", wait)
}

// TestRevokedDuringRefresh revokes a device while an answer from before is on its way, which must not bring its access back.
func TestRevokedDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	app := show(t, s.Session(), 1000, core.Environment{})
	openDevice(app, "Pixel 9")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, device(t, s.Server, "Pixel 9").ID)
	app.Press("id:refresh")
	old.Given()
	app.Press("id:revoke")
	confirm(app)
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.WaitForGone("id:revoke", wait)
}

// TestMoreOfAnotherQuestion asks for the active devices while the next page of all is on its way, which must not follow them: a revoked device would stand among them. The active ones have as many rows, for which the list asks once: theirs come all the same.
func TestMoreOfAnotherQuestion(t *testing.T) {
	s := late.New(cftest.Demo())
	app := show(t, s.Session(), 1000, core.Environment{})
	old := s.Hold(http.MethodGet, "/physical-devices")
	app.Scroll("id:device", 5000)
	old.Given()
	app.Press("id:access")
	app.WaitFor("id:access-active", wait)
	app.Press("id:access-active")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old.Arrive()
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:device", 5000)
		return app.Exists("text:Unnamed device")
	})
	if app.Exists("text:training-50") {
		t.Fatal("a revoked device is among the active ones")
	}
}

// TestPhone goes through the pages in a window as wide as a small phone, where nothing may stand past its edge.
func TestPhone(t *testing.T) {
	const width = 360
	app := show(t, cftest.Demo().Session(), width, core.Environment{})
	within := func(page string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			for _, v := range app.Query("id:" + id) {
				if f := v.Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
					t.Errorf("%s: %s stands at %v", page, id, f)
				}
			}
		}
	}
	within("devices", "search", "access", "access-state")
	openDevice(app, "ACME-LT-014")
	within("device", "revoke", "more", "registration", "owner")
	app.Press("id:revoke")
	confirm(app)
	app.WaitFor("id:restore", wait)
	within("revoked device", "restore", "registration")
	app.Press("label:Back")
	app.WaitForGone("id:device-page", wait)
	openProfile(app, "Engineers")
	within("profile", "edit", "more", "split", "locals")
	app.Press("id:split")
	app.WaitFor("text:10.20.0.0/16", wait)
	within("split tunnels", "route-remove", "add-routes", "more", "direction")
	app.Press("label:Back")
	app.WaitForGone("id:split-page", wait)
	app.Press("id:locals")
	app.WaitFor("id:local-remove >> nth=0", wait)
	within("local domains", "local-remove", "add-local")
}

// TestLabels finds what stands beside its words by the name a screen reader says.
func TestLabels(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	if label := app.Find("id:device-" + device(t, s, "Aiko's iPhone").ID).Props.Label; !strings.HasPrefix(label, "Aiko's iPhone, Owner aiko@example.com, System iOS 26.1") || !strings.HasSuffix(label, "Access Active") {
		t.Errorf("a device's row is called %q", label)
	}
	app.Press("id:tab-profiles")
	for _, want := range []string{"Enable Contractors", "More for Contractors"} {
		app.WaitFor("label:"+want, wait)
	}
	if label := app.Find("id:profile-default").Props.Label; !strings.HasPrefix(label, "4 Default, Matches Every other device") {
		t.Errorf("the default profile's row is called %q", label)
	}
	openDeviceName := "Maya's MacBook Pro"
	app.Press("id:tab-devices")
	app.WaitFor("text:"+openDeviceName, wait)
	openDevice(app, openDeviceName)
	for _, want := range []string{"Restore access for maya@example.com", "More for " + openDeviceName} {
		app.WaitFor("label:"+want, wait)
	}
}

// TestListsUnread has the split tunnels and the local domains fail to load: the profile's page says so beside the rest, and loads them again.
func TestListsUnread(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := show(t, s.Session(), 940, core.Environment{})
	app.Press("id:tab-profiles")
	app.WaitFor("text:Contractors", wait)
	rule := s.Fail(faulty.Every, faulty.Refused(http.StatusInternalServerError, 10001, "Internal failure"))
	app.Press("text:Contractors")
	app.WaitFor("text:/Internal failure/ >> nth=0", wait)
	rule.Stop()
	app.WaitUntil(wait, func() bool {
		for _, again := range []string{"id:retry", "id:try-again"} {
			if app.Exists(again) {
				// Pressing again while it loads would begin anew each time.
				if app.Enabled("id:refresh") {
					app.Press(again + " >> nth=0")
				}
				return false
			}
		}
		return !app.Exists("text:…") && app.Enabled("id:split") && app.Enabled("id:locals")
	})
}
