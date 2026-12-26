package console

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestSignIn(t *testing.T) {
	s := cftest.Demo()
	var kept session.Credentials
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return SignIn{Config: session.Config{HTTPClient: s.Session().HTTPClient()}, Done: func(_ *session.Session, c session.Credentials) { kept = c }}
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
		return SignIn{Config: session.Config{HTTPClient: s.Session().HTTPClient()}, Done: func(*session.Session, session.Credentials) { t.Error("signed in") }}
	}, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	app.Type("id:token", cftest.Token)
	app.Press("id:connect")
	app.WaitFor("text:/does not accept these credentials.*6003/", 5*time.Second)
	s.Handle("GET /accounts", none)
	app.Press("id:connect")
	app.WaitFor("text:/reach no account/", 5*time.Second)

	offline := nsgotest.Start(t, func(*core.Scope) core.Node {
		return SignIn{Config: session.Config{HTTPClient: &http.Client{Transport: unreachable{}}}}
	}, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	offline.Type("id:token", cftest.Token)
	offline.Press("id:connect")
	offline.WaitFor("text:/Could not reach Cloudflare/", 30*time.Second)
}

type unreachable struct{}

func (unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no such host")
}

// TestReturnKeepsFocus signs in by Return, which leaves the focus in the field while the token is refused.
func TestReturnKeepsFocus(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return SignIn{Config: session.Config{HTTPClient: cftest.Demo().Session().HTTPClient()}}
	}, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	app.Type("id:token", "wrong")
	app.Submit("id:token")
	app.WaitFor("id:problem", 5*time.Second)
	if !app.Find("id:token").Focused {
		t.Error("the focus left the field")
	}
}

// TestTokenIsReadyToPaste has the focus in the only field, but does not bring up a phone's keyboard.
func TestTokenIsReadyToPaste(t *testing.T) {
	for _, c := range []struct {
		name string
		env  core.Environment
		only bool
		want bool
	}{
		{"desktop", core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, HardwareKeyboard: true}, true, true},
		{"phone", core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}, true, false},
		{"desktop with the global key", core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, HardwareKeyboard: true}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if nsgotest.Target() != "" && !c.env.HardwareKeyboard {
				t.Skip("a real window has the keyboard of its machine")
			}
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return SignIn{TokenOnly: c.only} }, nsgotest.Environment(c.env), nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
			if got := app.Find("id:token").Focused; got != c.want {
				t.Errorf("the field has the focus: %v, want %v", got, c.want)
			}
		})
	}
}

// TestSignInFitsAnApp has only what the app asks for, in the part of the window the app gives it.
func TestSignInFitsAnApp(t *testing.T) {
	config := session.Config{HTTPClient: cftest.Demo().Session().HTTPClient()}
	demos := 0
	start := func(s SignIn) *nsgotest.App {
		return nsgotest.Start(t, func(*core.Scope) core.Node {
			return core.HStack(core.Style{FlexGrow: 1}, core.View{Style: core.Style{Width: core.Pt(300)}}, core.View{Style: core.Style{Width: core.Pt(320)}, Children: []core.Node{s}})
		}, nsgotest.Size(620, 480), nsgotest.Locale("en-US"))
	}
	app := start(SignIn{Name: "Acme & Co", Config: config, TokenOnly: true, TestID: "sign-in"})
	if app.Exists("id:method") || app.Exists("id:demo") {
		t.Error("it offers what the app left out")
	}
	if !app.Exists("text:API token") {
		t.Error("nothing says what the field takes")
	}
	page := app.Find("id:sign-in").Bounds()
	for _, id := range []string{"id:token", "id:connect"} {
		if b := app.Find(id).Bounds(); b.Origin.X < page.Origin.X || b.Origin.X+b.Size.Width > page.Origin.X+page.Size.Width {
			t.Errorf("%s at %v is outside the page at %v", id, b, page)
		}
	}
	u, err := url.Parse(tokenURL("Acme & Co"))
	if err != nil || u.Query().Get("name") != "Acme & Co" || !strings.Contains(u.Query().Get("permissionGroupKeys"), `"dns"`) {
		t.Errorf("the token's page is %v, %v", u, err)
	}
	app = start(SignIn{Config: config, Demo: func() { demos++ }})
	app.Press("id:demo")
	app.Press("id:use-key")
	if demos != 1 || !app.Exists("id:email") {
		t.Errorf("%d demos, and the global key's fields are there: %v", demos, app.Exists("id:email"))
	}
}
