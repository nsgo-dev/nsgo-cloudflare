package members_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait    = 5 * time.Second
	account = cftest.AccountID
	people  = "GET /accounts/{account}/members"
	person  = "/accounts/{account}/members/{member}"
)

type look struct {
	width  core.Points
	dark   bool
	locale string
}

func start(t *testing.T, s *cftest.Server, l look) *nsgotest.App {
	t.Helper()
	return startAs(t, s.Session(), l)
}

func startAs(t *testing.T, s *session.Session, l look) *nsgotest.App {
	t.Helper()
	if l.width == 0 {
		l.width = 900
	}
	if l.locale == "" {
		l.locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return members.View{Session: s, AccountID: account} },
		nsgotest.Size(l.width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

func named(t *testing.T, s *cftest.Server, email string) members.Member {
	t.Helper()
	list, err := members.NewClient(s.Session()).List(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(m members.Member) bool { return m.Email == email })
	if i < 0 {
		return members.Member{}
	}
	return list[i]
}

func role(t *testing.T, s *cftest.Server, name string) members.Role {
	t.Helper()
	list, err := members.NewClient(s.Session()).Roles(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(r members.Role) bool { return r.Name == name })
	if i < 0 {
		t.Fatalf("no role %q", name)
	}
	return list[i]
}

// roles are the names of m's on everything.
func roles(m members.Member) string {
	var names []string
	for _, r := range m.Roles() {
		names = append(names, r.Name)
	}
	return strings.Join(names, ", ")
}

// writes are the requests so far that change something, but for their account.
func writes(s *cftest.Server) []string {
	var list []string
	for _, r := range s.Requests() {
		if !strings.HasPrefix(r, "GET ") {
			list = append(list, strings.Replace(r, "/accounts/"+account, "", 1))
		}
	}
	return list
}

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := members.NewClient(s.Session()), t.Context()
	list, err := c.List(ctx, account)
	if err != nil || len(list) != 5 || list[0].Name() != "Dana Reyes" || !list[0].Super() || !list[0].TwoFactor || list[0].Status != members.Accepted {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if me, err := c.Me(ctx); err != nil || me != list[0].UserID {
		t.Fatalf("Me = %q, %v", me, err)
	}
	offered, err := c.Roles(ctx, account)
	if err != nil || slices.ContainsFunc(offered, func(r members.Role) bool {
		return strings.HasPrefix(r.Name, "Domain") || strings.HasSuffix(r.Name, "App Admin")
	}) || !slices.ContainsFunc(offered, func(r members.Role) bool { return r.Deprecated }) {
		t.Fatalf("Roles = %+v, %v", offered, err)
	}
	made, err := c.Invite(ctx, account, "ana@example.net", []members.Role{role(t, s, "DNS"), role(t, s, "Analytics")})
	if err != nil || made.Status != members.Pending || made.Name() != "ana@example.net" || roles(made) != "DNS, Analytics" || len(made.Policies) != 1 || !made.Policies[0].Whole() {
		t.Fatalf("Invite = %+v, %v", made, err)
	}
	if _, err := c.Invite(ctx, account, "ana@example.net", []members.Role{role(t, s, "DNS")}); err == nil {
		t.Fatal("invited twice")
	}
	for range 2 {
		// The second finds nothing, which is as good.
		if err := c.Remove(ctx, account, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if left := named(t, s, "ana@example.net"); left.ID != "" {
		t.Fatalf("still there: %+v", left)
	}
}

// TestSetRolesKeeps changes the roles on the whole account alone: a member's access to single domains and what is denied them stay.
func TestSetRolesKeeps(t *testing.T) {
	s := cftest.Demo()
	c, ctx, sam := members.NewClient(s.Session()), t.Context(), named(t, s, "sam@example.com")
	billing := role(t, s, "Billing")
	got, err := c.SetRoles(ctx, account, sam.ID, func(now []members.Role) ([]members.Role, error) {
		if len(now) != 1 || now[0].Label != "admin_readonly" {
			t.Errorf("the roles are %+v", now)
		}
		return []members.Role{billing}, nil
	})
	if err != nil || got.ID != sam.ID || got.Status != members.Accepted || len(got.Policies) != 3 || roles(got) != "Domain Administrator, Billing" || !got.Policies[1].Deny || got.Policies[0].Scopes[0].Objects[0] != "com.cloudflare.api.account.zone."+cftest.ZoneID {
		t.Fatalf("SetRoles = %+v, %v", got, err)
	}
	if got, err = c.SetRoles(ctx, account, sam.ID, func([]members.Role) ([]members.Role, error) { return nil, nil }); err != nil || len(got.Policies) != 2 || len(got.AccountRoles()) != 0 {
		t.Fatalf("without roles on the account: %+v, %v", got, err)
	}
	no := errors.New("no")
	if _, err := c.SetRoles(ctx, account, sam.ID, func([]members.Role) ([]members.Role, error) { return nil, no }); err != no {
		t.Fatalf("SetRoles answers %v, not the error of change", err)
	}
}

func TestInviteAgain(t *testing.T) {
	s := cftest.Demo()
	c, ctx, kim := members.NewClient(s.Session()), t.Context(), named(t, s, "kim@example.org")
	again, err := c.InviteAgain(ctx, account, kim)
	if err != nil || again.ID == kim.ID || again.Status != members.Pending || roles(again) != roles(kim) {
		t.Fatalf("InviteAgain = %+v, %v", again, err)
	}
	// Someone who is in by now keeps their access.
	before := len(writes(s))
	if _, err := c.InviteAgain(ctx, account, named(t, s, "lee@example.com")); !errors.Is(err, members.ErrAccepted) || len(writes(s)) != before {
		t.Fatalf("a member who accepted: %v, and %v", err, writes(s)[before:])
	}
}

// TestInviteAgainHalf withdraws the old invitation and is refused the new one, which another try sends. The request that sends one never goes out twice by itself.
func TestInviteAgainHalf(t *testing.T) {
	s, other := cftest.Demo(), cftest.Demo()
	kim := named(t, s, "kim@example.org")
	s.Handle("POST /accounts/{account}/members", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadGateway, 0, "Bad gateway")
	})
	c := members.NewClient(s.Session())
	_, err := c.InviteAgain(t.Context(), account, kim)
	if !errors.Is(err, members.ErrWithdrawn) || session.Message(err) == "" || len(writes(s)) != 2 {
		t.Fatalf("InviteAgain = %v after %v", err, writes(s))
	}
	if left := named(t, s, "kim@example.org"); left.ID != "" {
		t.Fatalf("still invited: %+v", left)
	}
	if err := members.NewClient(other.Session()).Remove(t.Context(), account, kim.ID); err != nil {
		t.Fatal(err)
	}
	if again, err := members.NewClient(other.Session()).InviteAgain(t.Context(), account, kim); err != nil || again.Email != kim.Email {
		t.Fatalf("another try = %+v, %v", again, err)
	}
}

// answered has Cloudflare answer with m for the member of that ID, in the list and alone.
func answered(s *cftest.Server, m map[string]any) {
	s.Handle(people, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{m}) })
	s.Handle("GET "+person, func(*cftest.Request) cftest.Response { return cftest.Result(m) })
}

// TestRolesAlone reads a member whom Cloudflare tells of by their roles without policies: they are shown, and neither a change nor a new invitation loses them unseen.
func TestRolesAlone(t *testing.T) {
	s := cftest.Demo()
	c, ctx, dns, kim := members.NewClient(s.Session()), t.Context(), role(t, s, "DNS"), named(t, s, "kim@example.org")
	answered(s, map[string]any{"id": kim.ID, "email": kim.Email, "status": "pending", "user": map[string]any{"id": kim.UserID, "email": kim.Email}, "roles": []map[string]any{{"id": dns.ID, "name": dns.Name}}})
	now, err := c.Get(ctx, account, kim.ID)
	if err != nil || len(now.AccountRoles()) != 1 || now.AccountRoles()[0].ID != dns.ID {
		t.Fatalf("Get = %+v, %v", now, err)
	}
	if again, err := c.InviteAgain(ctx, account, now); err != nil || roles(again) != "DNS" {
		t.Fatalf("InviteAgain = %+v, %v", again, err)
	}
}

// TestInviteAgainNoRoles leaves an invitation that a new one could not replace.
func TestInviteAgainNoRoles(t *testing.T) {
	s := cftest.Demo()
	kim := named(t, s, "kim@example.org")
	answered(s, map[string]any{"id": kim.ID, "email": kim.Email, "status": "pending", "user": map[string]any{"id": kim.UserID, "email": kim.Email}, "roles": nil, "policies": nil})
	if _, err := members.NewClient(s.Session()).InviteAgain(t.Context(), account, kim); !errors.Is(err, members.ErrNoRoles) || len(writes(s)) != 0 {
		t.Fatalf("InviteAgain = %v after %v", err, writes(s))
	}
	app := start(t, s, look{})
	open(t, app, "kim@example.org")
	app.Press("id:more")
	app.WaitFor("id:remove", wait)
	if app.Exists("id:again") {
		t.Fatal("offers to send again what it cannot")
	}
}

// TestNarrowScope takes all of a part of the account for that part, not for the account: a change of roles would widen it.
func TestNarrowScope(t *testing.T) {
	const narrow = "com.cloudflare.api.account.zone." + cftest.ZoneID
	for key, want := range map[string]bool{"com.cloudflare.api.account." + account: true, narrow: false, "com.cloudflare.edge.r2.bucket." + account + "_default_files": false} {
		if got := (members.Policy{Scopes: []members.Scope{{Key: key, Objects: []string{"*"}}}}).Whole(); got != want {
			t.Errorf("all of %s is the whole account: %v", key, got)
		}
	}
	s := cftest.Demo()
	sam := named(t, s, "sam@example.com")
	answered(s, map[string]any{"id": sam.ID, "email": sam.Email, "status": "accepted", "policies": []map[string]any{{"id": "p", "access": "allow", "permission_groups": []map[string]any{{"id": "g", "name": "Domain DNS"}}, "resource_groups": []map[string]any{{"id": "r", "name": "Storefront", "scope": map[string]any{"key": narrow, "objects": []map[string]any{{"key": "*"}}}}}}}})
	now, err := members.NewClient(s.Session()).Get(t.Context(), account, sam.ID)
	if err != nil || len(now.AccountRoles()) != 0 {
		t.Fatalf("Get = %+v, %v", now, err)
	}
	app := start(t, s, look{})
	open(t, app, "sam@example.com")
	app.WaitFor("text:/^Storefront$/", wait)
}

// TestDeclined says that an invitation was declined, and offers what one that waits does.
func TestDeclined(t *testing.T) {
	s := cftest.Demo()
	kim, dns := named(t, s, "kim@example.org"), role(t, s, "DNS")
	answered(s, map[string]any{"id": kim.ID, "email": kim.Email, "status": "rejected", "user": map[string]any{"id": kim.UserID, "email": kim.Email}, "roles": []map[string]any{{"id": dns.ID, "name": dns.Name}}})
	app := start(t, s, look{})
	app.WaitFor("label:/^kim@example.org, .*DNS, Status Declined$/", wait)
	open(t, app, "kim@example.org")
	choose(app, "again")
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-page", wait)
	if got := writes(s); len(got) != 2 {
		t.Fatalf("sent %v", got)
	}
}

// TestPages reads every page of a list Cloudflare gives 50 at a time.
func TestPages(t *testing.T) {
	s := cftest.Demo()
	c, dns := members.NewClient(s.Session()), []members.Role{role(t, s, "DNS")}
	for i := range 70 {
		if _, err := c.Invite(t.Context(), account, fmt.Sprintf("bulk%02d@example.net", i), dns); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := c.List(t.Context(), account); err != nil || len(list) != 75 {
		t.Fatalf("List has %d, %v", len(list), err)
	}
}

func TestValidEmail(t *testing.T) {
	for address, want := range map[string]bool{"ana@example.net": true, "ana+cf@mail.example.net": true, "": false, "ana": false, "ana@": false, "ana@localhost": false, "Ana <ana@example.net>": false, "ana@example.net, lee@example.com": false, strings.Repeat("a", 79) + "@example.net": false} {
		if got := members.ValidEmail(address); got != want {
			t.Errorf("ValidEmail(%q) = %v", address, got)
		}
	}
}

func open(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:member-page", wait)
	app.Advance(time.Second)
}

// choose opens a member's menu and presses an item of it.
func choose(app *nsgotest.App, item string) {
	app.Press("id:more")
	app.WaitFor("id:"+item, wait)
	app.Press("id:" + item)
	app.WaitFor("id:confirm-action", wait)
	app.Advance(time.Second)
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	app.WaitFor("id:you", wait)
	for _, name := range []string{"label:/^Dana Reyes, You, .*Super Administrator.*2FA On, Status Active$/", "label:/^Lee Park, .*Administrator, Billing, 2FA Off, Status Active$/", "label:/^kim@example.org, .*Status Invited$/"} {
		app.WaitFor(name, wait)
	}
	app.Type("id:search", "read only")
	app.WaitForGone("text:Lee Park", wait)
	app.WaitFor("text:Sam Ortiz", wait)
	app.Clear("id:search")
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestMember(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	open(t, app, "Sam Ortiz")
	app.WaitFor("text:/^example.com$/", wait)
	for _, text := range []string{"text:/^Whole account$/", "text:Domain Administrator", "text:Denied: Whole account", "id:two-factor >> text:On"} {
		app.WaitFor(text, wait)
	}
}

func TestInvite(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:Lee Park", wait)
	app.Press("id:invite")
	app.WaitFor("id:form-email", wait)
	if app.Exists("text:DNS Editor (Legacy)") || app.Exists("text:Domain DNS") {
		t.Fatal("offers what cannot be given")
	}
	app.Type("id:form-email", " Lee@example.com ")
	if app.Enabled("id:form-save") {
		t.Fatal("sends an invitation without roles")
	}
	app.Type("id:search", "purge")
	app.WaitForGone("label:/^DNS,/", wait)
	app.Press("label:/^Cache Purge,/")
	app.Press("id:form-save")
	app.WaitFor("text:/already a member/", wait)
	app.Clear("id:form-email")
	app.Type("id:form-email", "ana＠example.net")
	app.Press("id:form-save")
	app.WaitForGone("id:member-form", wait)
	app.WaitFor("text:ana@example.net", wait)
	if ana := named(t, s, "ana@example.net"); ana.Status != members.Pending || roles(ana) != "Cache Purge" {
		t.Fatalf("invited %+v", ana)
	}
}

// TestLeaveForm asks before going back loses what was entered, and not when nothing was.
func TestLeaveForm(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	app.WaitFor("text:Lee Park", wait)
	app.Press("id:invite")
	app.WaitFor("id:form-email", wait)
	app.Press("id:member-form >> role:button >> nth=0")
	app.WaitForGone("id:member-form", wait)
	app.Press("id:invite")
	app.WaitFor("id:form-email", wait)
	app.Type("id:form-email", "a")
	app.Press("id:member-form >> role:button >> nth=0")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-form", wait)
}

func TestChangeRoles(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Lee Park")
	app.Press("id:edit")
	app.WaitFor("label:/^Billing,/", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("saves without a change")
	}
	app.Press("label:/^Billing,/")
	app.Press("label:/^Administrator,/")
	if app.Enabled("id:form-save") {
		t.Fatal("saves a member without roles")
	}
	app.Press("label:/^Firewall,/")
	app.Press("id:form-save")
	app.WaitForGone("id:member-form", wait)
	app.WaitFor("id:member-page >> text:Firewall", wait)
	if lee := named(t, s, "lee@example.com"); roles(lee) != "Firewall" {
		t.Fatalf("Lee has %q", roles(lee))
	}
}

// TestChangeRolesKept shows what a change of roles leaves as it is.
func TestChangeRolesKept(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Sam Ortiz")
	app.Press("id:edit")
	app.WaitFor("id:kept", wait)
	app.WaitFor("id:member-form >> text:Domain Administrator", wait)
	// The domain's policy alone is enough to stay a member.
	app.Press("label:/^Administrator Read Only,/")
	app.Press("id:form-save")
	app.WaitForGone("id:member-form", wait)
	if sam := named(t, s, "sam@example.com"); len(sam.Policies) != 2 || roles(sam) != "Domain Administrator" {
		t.Fatalf("Sam has %+v", sam.Policies)
	}
}

// TestChangeRolesStale does not overwrite roles changed elsewhere since the page showed them.
func TestChangeRolesStale(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Lee Park")
	app.Press("id:edit")
	app.WaitFor("label:/^DNS,/", wait)
	c, lee, analytics := members.NewClient(s.Session()), named(t, s, "lee@example.com"), role(t, s, "Analytics")
	if _, err := c.SetRoles(t.Context(), account, lee.ID, func([]members.Role) ([]members.Role, error) { return []members.Role{analytics}, nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("label:/^DNS,/")
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	if lee := named(t, s, "lee@example.com"); roles(lee) != "Analytics" {
		t.Fatalf("Lee has %q", roles(lee))
	}
}

// TestOwnRoles asks before the person signed in gives up what lets them take it back.
func TestOwnRoles(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:you", wait)
	open(t, app, "Dana Reyes")
	app.Press("id:edit")
	app.WaitFor("label:/^Billing,/", wait)
	// Another role beside it takes nothing away.
	app.Press("label:/^Billing,/")
	app.Press("id:form-save")
	app.WaitForGone("id:member-form", wait)
	app.Advance(time.Second)
	before := len(writes(s))
	app.Press("id:edit")
	app.WaitFor("label:/^Super Administrator/", wait)
	app.Press("label:/^Super Administrator/")
	app.Press("id:form-save")
	app.WaitFor("text:/^This is you.*without a Super Administrator/", wait)
	if n := len(writes(s)); n != before {
		t.Fatalf("saved before the answer: %v", writes(s)[before:])
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-form", wait)
	if dana := named(t, s, "dana@example.com"); roles(dana) != "Billing" {
		t.Fatalf("Dana has %q", roles(dana))
	}
}

// unknown has the session's token not say whose it is, as an account's own.
func unknown(s *cftest.Server) {
	s.Handle("GET /user", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
}

// TestUnknownSelf warns of what may be the user themselves when nothing says who they are.
func TestUnknownSelf(t *testing.T) {
	s := cftest.Demo()
	unknown(s)
	app := start(t, s, look{})
	open(t, app, "Lee Park")
	choose(app, "remove")
	app.WaitFor("text:/If this is you/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Advance(time.Second)
	app.Press("id:edit")
	app.WaitFor("label:/^Billing,/", wait)
	app.Press("label:/^Billing,/")
	app.Press("id:form-save")
	app.WaitFor("text:/^If this is you/", wait)
}

// TestLateMember opens the menu before the member's own answer comes, which leaves it in place with the item that is pressed next.
func TestLateMember(t *testing.T) {
	s, asked, answer := faulty.New(cftest.Demo()), make(chan struct{}), make(chan struct{})
	lee := named(t, s.Server, "lee@example.com")
	s.FailNext(faulty.At(http.MethodGet, "/members/"+lee.ID), func(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		close(asked)
		<-answer
		return ask()
	})
	app := startAs(t, s.Session(), look{})
	open(t, app, "Lee Park")
	<-asked
	app.Press("id:more")
	app.WaitFor("id:remove", wait)
	item := app.Find("id:remove").ID
	close(answer)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:member-page >> id:refresh") })
	if now := app.Find("id:remove").ID; now != item {
		t.Fatalf("the item was made anew: view %d, then %d", item, now)
	}
	app.Press("id:remove")
	app.WaitFor("id:confirm-action", wait)
}

func TestRemove(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:you", wait)
	open(t, app, "Lee Park")
	choose(app, "remove")
	if app.Exists("text:/you/") {
		t.Fatal("takes Lee for the user")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-page", wait)
	app.WaitForGone("text:Lee Park", wait)
	if lee := named(t, s, "lee@example.com"); lee.ID != "" {
		t.Fatal("Lee is still a member")
	}
}

// TestRemoveSelf has the user type their address before they and the app are out.
func TestRemoveSelf(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:you", wait)
	open(t, app, "Dana Reyes")
	choose(app, "remove")
	app.WaitFor("text:/^This is you.*without a Super Administrator/", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("removes the user without their address")
	}
	app.Type("id:confirm-name", "dana@example.com")
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-page", wait)
	if dana := named(t, s, "dana@example.com"); dana.ID != "" {
		t.Fatal("Dana is still a member")
	}
}

func TestInviteAgainView(t *testing.T) {
	s := cftest.Demo()
	kim := named(t, s, "kim@example.org")
	app := start(t, s, look{})
	open(t, app, "kim@example.org")
	s.Handle("GET "+person, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	choose(app, "again")
	app.Press("id:confirm-action")
	// The page behind it may say the same, when it had not loaded the member yet.
	app.WaitFor("id:confirm >> text:/Unauthorized/", wait)
	if n := writes(s); len(n) != 0 {
		t.Fatalf("withdrew without knowing whether it was accepted: %v", n)
	}
	s.Handle("GET "+person, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 1003, "Member not found")
	})
	// Gone meanwhile, the invitation is only sent, which the fake refuses for the one that is still there.
	app.Press("id:confirm-action")
	app.WaitFor("text:/withdrawn, but Cloudflare did not confirm the new one.*already a member/", wait)
	if err := members.NewClient(s.Session()).Remove(context.Background(), account, kim.ID); err != nil {
		t.Fatal(err)
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-page", wait)
	if again := named(t, s, "kim@example.org"); again.ID == "" || again.ID == kim.ID {
		t.Fatalf("invited %+v", again)
	}
}

// TestAnswerAfterLeaving sends an invitation again and goes on to another page before the answer comes, which then leaves that page and what was entered there alone.
func TestAnswerAfterLeaving(t *testing.T) {
	s, asked, answer := faulty.New(cftest.Demo()), make(chan struct{}), make(chan struct{})
	s.FailNext(faulty.At(http.MethodPost, "/members"), func(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		close(asked)
		<-answer
		return ask()
	})
	app := startAs(t, s.Session(), look{})
	open(t, app, "kim@example.org")
	choose(app, "again")
	app.Press("id:confirm-action")
	<-asked
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Advance(time.Second)
	app.Press("id:member-page >> role:button >> nth=0")
	app.WaitForGone("id:member-page", wait)
	app.Press("id:invite")
	app.WaitFor("id:form-email", wait)
	app.Type("id:form-email", "ana@example.net")
	close(answer)
	app.WaitFor("text:Invitation sent", wait)
	app.Advance(time.Second)
	if !app.Exists("id:form-email") {
		t.Fatal("the answer took the form away")
	}
}

// TestLostRoles shows the roles a change gave although its answer was lost, once its form is left.
func TestLostRoles(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := startAs(t, s.Session(option.WithMaxRetries(0)), look{})
	open(t, app, "Lee Park")
	app.Press("id:edit")
	app.WaitFor("label:/^Analytics,/", wait)
	app.Press("label:/^Analytics,/")
	app.Press("label:/^Billing,/")
	s.FailNext(faulty.At(http.MethodPut, ""), faulty.Lost)
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	app.Press("id:member-form >> role:button >> nth=0")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:member-form", wait)
	app.WaitFor("id:member-page >> text:/^Analytics$/", wait)
	app.WaitForGone("id:member-page >> text:Billing", wait)
}

func TestWithdraw(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "kim@example.org")
	choose(app, "remove")
	app.WaitFor("text:/Withdraw the invitation of kim@example.org/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:kim@example.org", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle(people, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s, look{})
	app.WaitFor("text:/Unauthorized to access requested resource/", wait)
	app.WaitFor("id:retry", wait)
}

// TestRefused says why Cloudflare refuses a change, where the user made it.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Only a Super Administrator may do this")
	}
	s.Handle("PUT "+person, refuse)
	s.Handle("DELETE "+person, refuse)
	app := start(t, s, look{})
	app.WaitFor("id:you", wait)
	open(t, app, "Lee Park")
	choose(app, "remove")
	app.Press("id:confirm-action")
	app.WaitFor("text:/Only a Super Administrator/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Advance(time.Second)
	app.Press("id:edit")
	app.WaitFor("label:/^DNS,/", wait)
	app.Press("label:/^DNS,/")
	app.Press("id:form-save")
	app.WaitFor("text:/Only a Super Administrator/", wait)
}

// TestPhone does the main things in a narrow window, where nothing may be wider than it.
func TestPhone(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{width: 360})
	fits := func() {
		t.Helper()
		app.Advance(time.Second)
		for _, v := range app.Query("role:button") {
			if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360.5 {
				t.Errorf("%q is from %v to %v", v.Props.Label, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	app.WaitFor("label:/^kim@example.org, Workers Platform Admin, Invited$/", wait)
	if app.Exists("text:sam@example.com") {
		t.Error("the address takes the room of the roles")
	}
	fits()
	open(t, app, "Sam Ortiz")
	fits()
	app.Press("id:edit")
	app.WaitFor("id:kept", wait)
	fits()
	app.Press("id:member-form >> role:button >> nth=0")
	app.WaitForGone("id:member-form", wait)
	app.Press("id:member-page >> role:button >> nth=0")
	app.WaitForGone("id:member-page", wait)
	app.Press("id:invite")
	app.WaitFor("id:form-email", wait)
	fits()
	app.Type("id:form-email", "ana@example.net")
	app.Press("label:/^Analytics,/")
	app.Press("id:form-save")
	app.WaitFor("text:ana@example.net", wait)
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
			back := func(page string) {
				t.Helper()
				app.Press("id:" + page + " >> role:button >> nth=0")
				app.WaitForGone("id:"+page, wait)
				// A page still sliding away takes the press on a platform.
				app.Advance(time.Second)
			}
			app.WaitFor("id:you", wait)
			shot("list")
			open(t, app, "Sam Ortiz")
			app.WaitFor("text:/^example.com$/", wait)
			shot("member")
			app.Press("id:edit")
			app.WaitFor("id:kept", wait)
			shot("roles")
			back("member-form")
			back("member-page")
			app.Press("id:invite")
			app.WaitFor("id:form-email", wait)
			app.Type("id:form-email", "ana@example.net")
			app.Press("id:role >> nth=2")
			shot("invite")
			app.Press("id:member-form >> role:button >> nth=0")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:member-form", wait)
			app.Advance(time.Second)
			for _, one := range []struct{ who, item, as string }{{"kim@example.org", "again", "again"}, {"Dana Reyes", "remove", "leave"}} {
				open(t, app, one.who)
				// Another app coming to the front closes a menu.
				app.WaitUntil(4*wait, func() bool {
					if !app.Exists("id:" + one.item) {
						app.Press("id:more")
					} else {
						app.Press("id:" + one.item)
					}
					app.Advance(time.Second)
					return app.Exists("id:confirm-action")
				})
				shot(one.as)
				app.Press("id:confirm-cancel")
				app.WaitForGone("id:confirm-action", wait)
				back("member-page")
			}
		})
	}
}
