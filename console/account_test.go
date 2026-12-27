package console_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// expiring has the demo's token end after left.
func expiring(s *cftest.Server, left time.Duration) {
	s.Handle("GET /user/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": cftest.OwnTokenID, "status": "active", "expires_on": time.Now().Add(left).UTC()})
	})
}

// TestAccountDetails copies the ID of the account that shows, and says what the session signs in with.
func TestAccountDetails(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		app := start(t, width, console.View{Session: s.Session(), Services: own()})
		app.WaitFor("role:button Account details", 5*time.Second)
		app.Press("role:button Account details")
		app.WaitFor("id:account-info >> text:"+cftest.AccountID, 5*time.Second)
		for _, text := range []string{"User API token", "Flaredeck", "dana@example.com", "Active", "No expiry"} {
			app.WaitFor("id:credential >> text:"+text, 5*time.Second)
		}
		if id := app.Find("id:account-id").Bounds(); id.Size.Width > width {
			t.Errorf("the ID's row is %v wide in a window of %v", id.Size.Width, width)
		}
		app.Press("id:account-info-close")
		app.WaitForGone("id:account-info", 5*time.Second)

		// What changed since is asked for again.
		expiring(s, 5*24*time.Hour+time.Hour)
		app.Press("id:account-details")
		app.WaitFor("id:credential-expires >> text:in 5 days", 5*time.Second)
		app.Press("id:account-info-close")
		app.WaitForGone("id:account-info", 5*time.Second)
		expiring(s, -time.Hour)
		app.Press("id:account-details")
		app.WaitFor("id:credential >> text:Expired", 5*time.Second)
		app.Press("id:account-info-close")
		app.WaitForGone("id:account-info", 5*time.Second)

		app.Press("id:account")
		app.Press("text:Side Projects")
		app.Press("id:account-details")
		app.WaitFor("id:account-info >> text:f037e56e89293a057740de681ac9abbe", 5*time.Second)
		// Last, for on a phone the message that it is copied lies over the button for the details.
		app.Press("label:Copy Account ID")
		if app.Clipboard != "f037e56e89293a057740de681ac9abbe" {
			t.Fatalf("copied %q", app.Clipboard)
		}
	}
}

// TestAccountDetailsKinds tells a global key and an account's token from a user's.
func TestAccountDetailsKinds(t *testing.T) {
	s := cftest.Demo()
	key := session.New(session.Credentials{Email: "dana@example.com", Key: cftest.Token}, session.Config{HTTPClient: s.Session().HTTPClient()})
	app := start(t, 1000, console.View{Session: key, Services: own()})
	app.WaitFor("id:account-details", 5*time.Second)
	app.Press("id:account-details")
	app.WaitFor("id:credential >> text:Global API key", 5*time.Second)
	if app.Exists("id:credential-status") {
		t.Fatal("a global key has the status of a token")
	}

	refused := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 1000, "Invalid API Token")
	}
	s.Handle("GET /user/tokens/verify", refused)
	app = start(t, 1000, console.View{Session: s.Session(), Services: own()})
	app.WaitFor("id:account-details", 5*time.Second)
	app.Press("id:account-details")
	app.WaitFor("id:account-info >> id:failure", 5*time.Second)
	if !app.Exists("label:Copy Account ID") {
		t.Fatal("the account's ID went with the failure")
	}
	s.Handle("GET /accounts/{account}/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "theirs", "status": "disabled"})
	})
	app.Press("id:account-info >> id:retry")
	app.WaitFor("id:credential >> text:Account API token", 5*time.Second)
	app.WaitFor("id:credential >> text:Disabled", 5*time.Second)
}
