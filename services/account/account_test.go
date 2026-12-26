package account_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/account"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

type look struct {
	width  core.Points
	dark   bool
	locale string
}

func start(t *testing.T, s *cftest.Server, l look) *nsgotest.App {
	t.Helper()
	if l.width == 0 {
		l.width = 900
	}
	if l.locale == "" {
		l.locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return account.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(l.width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

func now(t *testing.T, s *cftest.Server) account.Account {
	t.Helper()
	a, err := account.NewClient(s.Session()).Account(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// sent are the requests so far of a method and path, without their queries.
func sent(s *cftest.Server, request string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, request) {
			n++
		}
	}
	return n
}

func refused(*cftest.Request) cftest.Response {
	return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
}

func TestAccount(t *testing.T) {
	s := cftest.Demo()
	c, ctx := account.NewClient(s.Session()), t.Context()
	a, err := c.UpdateAccount(ctx, cftest.AccountID, func(a *account.Account) error { a.Name = "Acme"; return nil })
	if err != nil || a.Name != "Acme" || a.AbuseContact != "abuse@example.com" || a.TwoFactor || a.Created.IsZero() {
		t.Fatalf("rename = %+v, %v", a, err)
	}
	if a, err = c.UpdateAccount(ctx, cftest.AccountID, func(a *account.Account) error { a.AbuseContact, a.TwoFactor = "", true; return nil }); err != nil || a.Name != "Acme" || a.AbuseContact != "" || !a.TwoFactor {
		t.Fatalf("settings = %+v, %v", a, err)
	}
	no := errors.New("no")
	if _, err := c.UpdateAccount(ctx, cftest.AccountID, func(*account.Account) error { return no }); err != no {
		t.Fatalf("UpdateAccount answers %v, not the error of change", err)
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{"Acme": true, "": false, "  ": false, strings.Repeat("a", 65): true, strings.Repeat("a", 66): false, strings.Repeat("云", 22): false} {
		if got := account.ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v", name, got)
		}
	}
}

// TestProfile sends what changed and nothing else, and takes away what was emptied.
func TestProfile(t *testing.T) {
	s := cftest.Demo()
	c, ctx := account.NewClient(s.Session()), t.Context()
	old, err := c.Profile(ctx)
	if err != nil || old.Name() != "Dana Reyes" || old.Phone != "" || !old.TwoFactor {
		t.Fatalf("Profile = %+v, %v", old, err)
	}
	var body map[string]any
	s.Handle("PATCH /user", func(r *cftest.Request) cftest.Response {
		_ = json.Unmarshal(r.Body, &body)
		return cftest.Result(map[string]any{"id": old.ID})
	})
	next := old
	next.Phone, next.PostalCode = "+1 555 0100", ""
	if _, err := c.UpdateProfile(ctx, old, next); err != nil {
		t.Fatal(err)
	}
	if postal, has := body["zipcode"]; len(body) != 2 || body["telephone"] != "+1 555 0100" || !has || postal != nil {
		t.Fatalf("sent %v", body)
	}
}

func TestMemberships(t *testing.T) {
	for _, accept := range []bool{true, false} {
		s := cftest.Demo()
		c, ctx := account.NewClient(s.Session()), t.Context()
		in, invited, err := c.Memberships(ctx)
		if err != nil || len(in) != 2 || in[0].Account != "Acme Labs" || in[0].API != nil || len(invited) != 1 {
			t.Fatalf("Memberships = %+v, %+v, %v", in, invited, err)
		}
		if i := invited[0]; i.Account != "Northwind Studio" || i.From != "noor@example.net" || i.Expires.IsZero() || !i.TwoFactor || strings.Join(i.Roles, ",") != "Analytics,Cache Purge" {
			t.Fatalf("invited to %+v", i)
		}
		if err := c.Answer(ctx, invited[0], accept); err != nil {
			t.Fatal(err)
		}
		in, invited, err = c.Memberships(ctx)
		if want := map[bool]int{true: 3, false: 2}[accept]; err != nil || len(in) != want || len(invited) != 0 {
			t.Fatalf("after the answer %v: %+v, %+v, %v", accept, in, invited, err)
		}
	}
}

// TestInviteAlone answers an invite that no membership tells of.
func TestInviteAlone(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /memberships", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "m1", "status": "accepted", "api_access_enabled": false, "roles": []string{"Administrator"}, "account": map[string]any{"id": "a1", "name": "Bravo"}}, {"id": "m2", "status": "rejected", "account": map[string]any{"id": "a2", "name": "Alpha"}}})
	})
	c, ctx := account.NewClient(s.Session()), t.Context()
	in, invited, err := c.Memberships(ctx)
	if err != nil || len(in) != 1 || in[0].API == nil || *in[0].API || len(invited) != 1 || invited[0].Account != "Northwind Studio" {
		t.Fatalf("Memberships = %+v, %+v, %v", in, invited, err)
	}
	if err := c.Answer(ctx, invited[0], true); err != nil || sent(s, "PATCH /user/invites/") != 1 {
		t.Fatalf("Answer: %v", err)
	}
	if _, invited, err = c.Memberships(ctx); err != nil || len(invited) != 0 {
		t.Fatalf("still invited to %+v, %v", invited, err)
	}
}

func TestLeave(t *testing.T) {
	s := cftest.Demo()
	c, ctx := account.NewClient(s.Session()), t.Context()
	in, _, err := c.Memberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		// The second finds nothing, which is as good.
		if err := c.Leave(ctx, in[1].ID); err != nil {
			t.Fatal(err)
		}
	}
	if in, _, err = c.Memberships(ctx); err != nil || len(in) != 1 {
		t.Fatalf("still in %+v, %v", in, err)
	}
}

func TestEditAccount(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:name >> text:Acme Labs", wait)
	app.Press("id:edit")
	app.WaitFor("id:account-name", wait)
	if app.Enabled("id:account-form-submit") {
		t.Fatal("saves without a change")
	}
	app.Clear("id:account-name")
	app.Type("id:account-name", strings.Repeat("云", 22))
	if app.Enabled("id:account-form-submit") {
		t.Fatal("takes a name of 66 bytes")
	}
	app.WaitFor("text:/At most 65 bytes/", wait)
	app.Clear("id:account-name")
	app.Type("id:account-name", "Acme Works")
	app.Clear("id:account-abuse")
	app.Press("id:account-form-submit")
	app.WaitForGone("id:account-form", wait)
	app.WaitFor("id:name >> text:Acme Works", wait)
	app.WaitFor("id:abuse >> text:Super Administrators", wait)
	if a := now(t, s); a.Name != "Acme Works" || a.AbuseContact != "" {
		t.Fatalf("saved %+v", a)
	}
}

// TestEditAccountStale does not overwrite a name changed elsewhere since the page showed it.
func TestEditAccountStale(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:name >> text:Acme Labs", wait)
	app.Press("id:edit")
	app.WaitFor("id:account-name", wait)
	if _, err := account.NewClient(s.Session()).UpdateAccount(t.Context(), cftest.AccountID, func(a *account.Account) error { a.Name = "Acme Group"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Clear("id:account-name")
	app.Type("id:account-name", "Acme Works")
	app.Press("id:account-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if a := now(t, s); a.Name != "Acme Group" {
		t.Fatalf("saved %+v", a)
	}
}

// TestRequireTwoFactor says whom the rule shuts out before it turns on, the user first of all.
func TestRequireTwoFactor(t *testing.T) {
	user := func(second bool) cftest.Handler {
		return func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"id": cftest.UserID, "email": "dana@example.com", "two_factor_authentication_enabled": second})
		}
	}
	for name, c := range map[string]struct {
		user cftest.Handler
		text string
	}{"on": {user(true), "text:/to use the account.$/"}, "off": {user(false), "text:/You are one of them.$/"}, "unknown": {refused, "text:/That includes you.$/"}} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			s.Handle("GET /user", c.user)
			app := start(t, s, look{})
			app.WaitFor("id:require-two-factor", wait)
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			app.Press("id:require-two-factor")
			app.WaitFor(c.text, wait)
			if now(t, s).TwoFactor {
				t.Fatal("on before the answer")
			}
			app.Press("id:confirm-action")
			app.WaitForGone("id:confirm-action", wait)
			if !now(t, s).TwoFactor {
				t.Fatal("still off")
			}
			app.Advance(time.Second)
			app.Press("id:require-two-factor")
			app.WaitUntil(wait, func() bool { return !now(t, s).TwoFactor })
		})
	}
}

func TestEditProfile(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:tab-profile", wait)
	app.Press("id:tab-profile")
	app.WaitFor("id:your-name >> text:Dana Reyes", wait)
	app.WaitFor("id:phone >> text:Not set", wait)
	app.Press("id:edit")
	app.WaitFor("id:first-name", wait)
	if app.Enabled("id:profile-form-submit") {
		t.Fatal("saves without a change")
	}
	app.Clear("id:last-name")
	app.Type("id:last-name", "Ortega")
	app.Type("id:form-phone", "+1 555 0100")
	app.Press("id:profile-form-submit")
	app.WaitForGone("id:profile-form", wait)
	app.WaitFor("id:your-name >> text:Dana Ortega", wait)
	app.WaitFor("id:phone >> text:+1 555 0100", wait)
}

func TestInvitation(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:Memberships 1", wait)
	app.Press("id:tab-memberships")
	app.WaitFor("text:/From noor@example.net/", wait)
	app.Press("label:Accept the invitation to Northwind Studio")
	app.WaitForGone("id:invitation", wait)
	app.WaitFor("label:Leave Northwind Studio", wait)
	app.WaitFor("text:Memberships", wait)
}

func TestDecline(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:Memberships 1", wait)
	app.Press("id:tab-memberships")
	app.WaitFor("id:decline", wait)
	app.Press("id:decline")
	app.WaitFor("id:confirm-action", wait)
	if sent(s, "PUT /memberships/") != 0 {
		t.Fatal("declined before the answer")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:invitation", wait)
	if app.Exists("label:Leave Northwind Studio") {
		t.Fatal("joined what was declined")
	}
}

// TestLeaveView has the user type the account's name, and says when it is the one they are in.
func TestLeaveView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:tab-memberships", wait)
	app.Press("id:tab-memberships")
	app.WaitFor("label:Leave Acme Labs", wait)
	app.Press("label:Leave Acme Labs")
	app.WaitFor("text:/This is the account you are in now/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Advance(time.Second)
	app.Press("label:Leave Side Projects")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") || app.Exists("text:/you are in now/") {
		t.Fatal("asks as for the account in front")
	}
	app.Type("id:confirm-name", "Side Projects")
	app.Press("id:confirm-action")
	app.WaitForGone("label:Leave Side Projects", wait)
}

// TestRefused says why a change was refused, where the user made it.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /accounts/{account}", refused)
	s.Handle("PUT /memberships/{membership}", refused)
	app := start(t, s, look{})
	app.WaitFor("id:require-two-factor", wait)
	app.Press("id:require-two-factor")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Advance(time.Second)
	app.Press("id:tab-memberships")
	app.WaitFor("id:accept", wait)
	app.Press("id:accept")
	app.WaitFor("text:/Unauthorized to access requested resource/", wait)
	app.WaitFor("id:invitation", wait)
}

// TestLocked says what is missing when the session is not the user's, as with an account's token, while the account's own settings show.
func TestLocked(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /user", refused)
	s.Handle("GET /memberships", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 10000, "Authentication error")
	})
	app := start(t, s, look{width: 360})
	app.WaitFor("id:name >> text:Acme Labs", wait)
	app.Press("id:tab-profile")
	app.WaitFor("text:/User Details: Edit/", wait)
	if app.Enabled("id:edit") {
		t.Fatal("offers to edit what it cannot read")
	}
	app.Press("id:tab-memberships")
	app.WaitFor("text:/Memberships: Edit/", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}", refused)
	app := start(t, s, look{})
	app.WaitFor("text:/Unauthorized to access requested resource/", wait)
	app.WaitFor("id:retry", wait)
}

// TestPhone finds nothing to press outside a narrow window.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 360})
	app.WaitFor("text:Memberships 1", wait)
	for _, tab := range []string{"account", "profile", "memberships"} {
		app.Press("id:tab-" + tab)
		app.Advance(time.Second)
		for _, role := range []string{"button", "tab", "switch"} {
			for _, v := range app.Query("role:" + role) {
				if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360.5 {
					t.Errorf("%s: %q is from %v to %v", tab, v.Props.Label, f.Origin.X, f.Origin.X+f.Size.Width)
				}
			}
		}
	}
}

func TestLook(t *testing.T) {
	for name, l := range map[string]look{"desktop": {}, "phone": {width: 390}, "dark": {dark: true}, "chinese": {locale: "zh-Hans"}, "chinese-phone": {width: 390, locale: "zh-Hans"}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), l)
			shot := func(as string) {
				t.Helper()
				app.Advance(time.Second)
				app.Screenshot(name + "-" + as)
			}
			app.WaitFor("id:name >> text:Acme Labs", wait)
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			shot("account")
			app.Press("id:edit")
			app.WaitFor("id:account-name", wait)
			shot("edit-account")
			app.Press("id:account-form-cancel")
			app.WaitForGone("id:account-form", wait)
			app.Advance(time.Second)
			app.Press("id:require-two-factor")
			app.WaitFor("id:confirm-action", wait)
			shot("require")
			app.Press("id:confirm-cancel")
			app.WaitForGone("id:confirm-action", wait)
			app.Advance(time.Second)
			app.Press("id:tab-profile")
			app.WaitFor("id:country", wait)
			shot("profile")
			app.Press("id:edit")
			app.WaitFor("id:first-name", wait)
			shot("edit-profile")
			app.Press("id:profile-form-cancel")
			app.WaitForGone("id:profile-form", wait)
			app.Advance(time.Second)
			app.Press("id:tab-memberships")
			app.WaitFor("id:invitation", wait)
			shot("memberships")
			app.Press("id:leave >> nth=0")
			app.WaitFor("id:confirm-action", wait)
			shot("leave")
		})
	}
	t.Run("locked", func(t *testing.T) {
		s := cftest.Demo()
		s.Handle("GET /user", refused)
		app := start(t, s, look{width: 390})
		app.WaitFor("id:tab-profile", wait)
		app.Press("id:tab-profile")
		app.WaitFor("id:locked", wait)
		app.Screenshot("locked")
	})
}
