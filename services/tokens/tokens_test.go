package tokens_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

// account owns the demo account's tokens.
var account = tokens.Owner{AccountID: cftest.AccountID}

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
	return nsgotest.Start(t, func(*core.Scope) core.Node { return tokens.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(l.width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

func groups(t *testing.T, c *tokens.Client, owner tokens.Owner, names ...string) []tokens.Group {
	t.Helper()
	known, err := c.Groups(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	var list []tokens.Group
	for _, name := range names {
		i := slices.IndexFunc(known, func(g tokens.Group) bool { return g.Name == name })
		if i < 0 {
			t.Fatalf("no group %q", name)
		}
		list = append(list, known[i])
	}
	return list
}

func named(t *testing.T, c *tokens.Client, owner tokens.Owner, name string) tokens.Token {
	t.Helper()
	list, err := c.List(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(k tokens.Token) bool { return k.Name == name })
	if i < 0 {
		return tokens.Token{}
	}
	return list[i]
}

func TestClient(t *testing.T) {
	c := tokens.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	for owner, prefix := range map[tokens.Owner]string{tokens.User: "cfut_", account: "cfat_"} {
		grant := tokens.Grant{Scope: tokens.ScopeZone, Groups: groups(t, c, owner, "DNS Write"), Reach: tokens.Within, IDs: []string{cftest.AccountID}}
		expires := time.Now().AddDate(0, 0, 7).Truncate(time.Second)
		made, value, err := c.Create(ctx, owner, tokens.Token{Name: "New", Policies: []tokens.Policy{grant.Policy()}, Allow: []string{"192.0.2.1/32"}, Expires: expires})
		if err != nil || !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, made.Suffix) || made.Status != tokens.Active || !slices.Equal(made.Allow, []string{"192.0.2.1/32"}) || !made.Expires.Equal(expires) {
			t.Fatalf("Create = %+v, %v", made, err)
		}
		if got := made.Policies[0].Resources; len(got) != 1 || got[0].In != tokens.ScopeAccount+"."+cftest.AccountID || got[0].Name != tokens.ScopeZone+".*" {
			t.Fatalf("the policy is on %+v", got)
		}
		off, err := c.Update(ctx, owner, made.ID, func(k *tokens.Token) error { k.Status = tokens.Disabled; return nil })
		if err != nil || off.Status != tokens.Disabled || off.Name != "New" || !off.Expires.Equal(expires) || len(off.Allow) != 1 || len(off.Policies) != 1 {
			t.Fatalf("Update = %+v, %v", off, err)
		}
		no := errors.New("no")
		if _, err := c.Update(ctx, owner, made.ID, func(*tokens.Token) error { return no }); err != no {
			t.Fatalf("Update answers %v, not the error of change", err)
		}
		rolled, err := c.Roll(ctx, owner, made.ID)
		if err != nil || rolled == value || !strings.HasPrefix(rolled, prefix) {
			t.Fatalf("Roll = %v", err)
		}
		for range 2 {
			// The second finds nothing, which is as good.
			if err := c.Delete(ctx, owner, made.ID); err != nil {
				t.Fatal(err)
			}
		}
		if left := named(t, c, owner, "New"); left.ID != "" {
			t.Fatalf("still there: %+v", left)
		}
	}
	if id, err := c.Own(ctx, cftest.AccountID); err != nil || id != cftest.OwnTokenID {
		t.Fatalf("Own = %q, %v", id, err)
	}
	if list, err := c.Groups(ctx, tokens.User); err != nil || slices.ContainsFunc(list, func(g tokens.Group) bool { return g.Name == "Billing Write" }) {
		t.Fatalf("Groups offers what the user cannot give, %v", err)
	}
}

// TestPages reads every page of a list Cloudflare gives 50 at a time, the expired tokens among them.
func TestPages(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	policy := tokens.Grant{Scope: tokens.ScopeAccount, Groups: groups(t, c, tokens.User, "D1 Read"), Reach: tokens.Every}.Policy()
	for i := range 70 {
		if _, _, err := c.Create(t.Context(), tokens.User, tokens.Token{Name: fmt.Sprintf("bulk %02d", i), Policies: []tokens.Policy{policy}}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := c.List(t.Context(), tokens.User)
	if err != nil || len(list) != 75 || list[0].Name != "Backup to R2" {
		t.Fatalf("List has %d, %v", len(list), err)
	}
	if i := slices.IndexFunc(list, func(k tokens.Token) bool { return k.Name == "Contractor" }); i < 0 || list[i].Status != tokens.Expired {
		t.Fatal("the expired token is missing")
	}
}

// TestLostAnswer sends neither a creation nor a roll twice when Cloudflare's answer does not say whether the first worked.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	for _, at := range []string{"/user/tokens", "/accounts/{account}/tokens"} {
		s.Handle("POST "+at, lost)
		s.Handle("PUT "+at+"/{token}/value", lost)
	}
	for _, owner := range []tokens.Owner{tokens.User, account} {
		asked = 0
		if _, _, err := c.Create(t.Context(), owner, tokens.Token{Name: "x"}); err == nil || asked != 1 {
			t.Errorf("Create sent %d requests, %v", asked, err)
		}
		asked = 0
		if _, err := c.Roll(t.Context(), owner, "x"); err == nil || asked != 1 {
			t.Errorf("Roll sent %d requests, %v", asked, err)
		}
	}
}

// TestUpdateKeeps sends back what Token has no field for: a policy on several kinds of resource, other conditions, and the restriction under the name the token has it by.
func TestUpdateKeeps(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /user/tokens/{token}", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"id":"t1","name":"Mixed","status":"active","not_before":"2026-01-02T03:04:05Z","condition":{"request.ip":{"in":["192.0.2.0/24"]},"other":{"a":1}},
			"policies":[{"id":"p1","effect":"deny","note":"x","permission_groups":[{"id":"g1","name":"DNS Read","meta":{"label":"dns_read"}}],"resources":{"com.cloudflare.api.account.zone.z1":"*","com.cloudflare.api.account.a1":{"com.cloudflare.api.account.zone.*":"*"},"com.example":{"deep":{"er":"*"}}}}]}}`))
	})
	var body string
	s.Handle("PUT /user/tokens/{token}", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"id": "t1", "name": "Mixed 2", "status": "active"})
	})
	if _, err := tokens.NewClient(s.Session()).Update(t.Context(), tokens.User, "t1", func(k *tokens.Token) error { k.Name = "Mixed 2"; return nil }); err != nil {
		t.Fatal(err)
	}
	want := `{"condition":{"other":{"a":1},"request.ip":{"in":["192.0.2.0/24"]}},"expires_on":null,"name":"Mixed 2","not_before":"2026-01-02T03:04:05Z","policies":[{"effect":"deny","note":"x","permission_groups":[{"id":"g1"}],"resources":{"com.cloudflare.api.account.a1":{"com.cloudflare.api.account.zone.*":"*"},"com.cloudflare.api.account.zone.z1":"*","com.example":{"deep":{"er":"*"}}}}],"status":"active"}`
	if body != want {
		t.Fatalf("the request was\n%s\nnot\n%s", body, want)
	}
}

// TestExpired offers to delete an expired token and nothing else, as Cloudflare saves no change to one.
func TestExpired(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	id := named(t, c, tokens.User, "Contractor").ID
	if _, err := c.Update(t.Context(), tokens.User, id, func(k *tokens.Token) error { k.Expires = time.Now().Add(time.Hour); return nil }); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("giving it a later end gives %v", err)
	}
	app := start(t, s, look{})
	open(t, app, "Contractor")
	app.WaitFor("id:token-page >> text:Expired", wait)
	app.Advance(time.Second)
	if app.Exists("id:edit") {
		t.Fatal("an expired token can be edited")
	}
	app.Press("id:more")
	app.WaitFor("id:delete", wait)
	if app.Exists("id:roll") || app.Exists("id:disable") || app.Exists("id:enable") {
		t.Fatal("an expired token can be rolled or turned on or off")
	}
	app.Press("id:delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:Contractor", wait)
}

// TestClearLimits says that a token has no end and takes requests from anywhere, as Cloudflare keeps what an update leaves out.
func TestClearLimits(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	made, _, err := c.Create(t.Context(), account, tokens.Token{Name: "Limited", Allow: []string{"192.0.2.0/24"}, Expires: time.Now().Add(time.Hour), NotBefore: time.Now().Add(-time.Hour),
		Policies: []tokens.Policy{{Groups: groups(t, c, account, "DNS Read"), Resources: []tokens.Resource{{Name: "com.cloudflare.api.account.zone." + cftest.ZoneID, Access: "*"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Update(t.Context(), account, made.ID, func(k *tokens.Token) error {
		k.Allow, k.Expires, k.NotBefore = nil, time.Time{}, time.Time{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(t.Context(), account, made.ID); err != nil || len(got.Allow) > 0 || !got.Expires.IsZero() || !got.NotBefore.IsZero() {
		t.Fatalf("it still has allow %v, expiry %v, start %v, %v", got.Allow, got.Expires, got.NotBefore, err)
	}
}

// TestAnyOrder saves other permissions though the policies come in another order than before, which is no change made elsewhere.
func TestAnyOrder(t *testing.T) {
	s := cftest.Demo()
	id := named(t, tokens.NewClient(s.Session()), tokens.User, "Backup to R2").ID
	var token map[string]any
	if err := s.Session().JSON(t.Context(), "GET", "user/tokens/"+id, nil, nil, &token); err != nil {
		t.Fatal(err)
	}
	s.Handle("GET /user/tokens/{token}", func(*cftest.Request) cftest.Response {
		policies := token["policies"].([]any)
		slices.Reverse(policies)
		for _, p := range policies {
			slices.Reverse(p.(map[string]any)["permission_groups"].([]any))
		}
		return cftest.Result(token)
	})
	app := start(t, s, look{})
	open(t, app, "Backup to R2")
	app.Press("id:edit")
	app.WaitFor("id:kept", wait)
	app.Press("id:choose.account")
	app.WaitFor("label:Queues Read", wait)
	app.Press("label:Queues Read")
	app.Press("id:permissions-done")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitForGone("id:token-form", wait)
}

// TestOwn tells a session without a token from one Cloudflare did not answer about.
func TestOwn(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	s.Handle("GET /user/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 1000, "Invalid API Token")
	})
	if id, err := c.Own(t.Context(), cftest.AccountID); err != nil || id != "" {
		t.Fatalf("Own = %q, %v", id, err)
	}
	s.Handle("GET /accounts/{account}/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "theirs", "status": "active"})
	})
	if id, err := c.Own(t.Context(), cftest.AccountID); err != nil || id != "theirs" {
		t.Fatalf("Own = %q, %v", id, err)
	}
	s.Handle("GET /accounts/{account}/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 971, "Rate limited")
	})
	if _, err := c.Own(t.Context(), cftest.AccountID); err == nil {
		t.Fatal("Own is sure without an answer")
	}
}

// TestUserID falls back to the user's tokens where the session may not read the user.
func TestUserID(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	s.Handle("GET /user", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	if id, err := c.UserID(t.Context()); err != nil || id != cftest.UserID {
		t.Fatalf("UserID = %q, %v", id, err)
	}
}

func TestGrantOf(t *testing.T) {
	known := []tokens.Group{{ID: "dns", Name: "DNS Read", Scopes: []string{tokens.ScopeZone}}, {ID: "d1", Name: "D1 Read", Scopes: []string{tokens.ScopeAccount}}}
	dns, d1 := []tokens.Group{{ID: "dns"}}, []tokens.Group{{ID: "d1"}}
	for name, g := range map[string]tokens.Grant{
		"all zones": {Scope: tokens.ScopeZone, Groups: known[:1], Reach: tokens.Every}, "zones of accounts": {Scope: tokens.ScopeZone, Groups: known[:1], Reach: tokens.Within, IDs: []string{"a", "b"}},
		"zones": {Scope: tokens.ScopeZone, Groups: known[:1], Reach: tokens.Chosen, IDs: []string{"a", "b"}}, "accounts": {Scope: tokens.ScopeAccount, Groups: known[1:], Reach: tokens.Chosen, IDs: []string{"a"}}} {
		if got, ok := tokens.GrantOf(g.Policy(), known); !ok || got.Scope != g.Scope || got.Reach != g.Reach || !slices.Equal(got.IDs, g.IDs) || len(got.Groups) != 1 || got.Groups[0].Name != g.Groups[0].Name {
			t.Errorf("%s: %+v, %v", name, got, ok)
		}
	}
	zone, all := tokens.Resource{Name: tokens.ScopeZone + ".z", Access: "*"}, tokens.Resource{Name: tokens.ScopeAccount + ".*", Access: "*"}
	for name, p := range map[string]tokens.Policy{
		"a denial": {Deny: true, Groups: dns, Resources: []tokens.Resource{zone}}, "two kinds": {Groups: dns, Resources: []tokens.Resource{zone, all}}, "a group for another kind": {Groups: d1, Resources: []tokens.Resource{zone}},
		"a bucket": {Groups: d1, Resources: []tokens.Resource{{Name: "com.cloudflare.edge.r2.bucket.x", Access: "*"}}}, "an unknown group": {Groups: []tokens.Group{{ID: "?"}}, Resources: []tokens.Resource{zone}},
		"other access": {Groups: dns, Resources: []tokens.Resource{{Name: zone.Name, Access: "read"}}}, "one zone of an account": {Groups: dns, Resources: []tokens.Resource{{Name: zone.Name, In: tokens.ScopeAccount + ".a", Access: "*"}}}} {
		if g, ok := tokens.GrantOf(p, known); ok {
			t.Errorf("%s became %+v", name, g)
		}
	}
}

func TestCleanRange(t *testing.T) {
	for in, want := range map[string]string{" 192.0.2.1 ": "192.0.2.1/32", "2001:db8::1": "2001:db8::1/128", "192.0.2.0/24": "192.0.2.0/24", "192.0.2": "", "example.com": "", "192.0.2.0/33": "", "fe80::1%en0": ""} {
		if got, ok := tokens.CleanRange(in); ok != (want != "") || ok && got != want {
			t.Errorf("CleanRange(%q) = %q, %v", in, got, ok)
		}
	}
}

// TestCreate chooses a permission, a zone, an address and a life, and shows the value until the user is done with it.
func TestCreate(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "Deploy preview")
	if app.Enabled("id:form-save") {
		t.Fatal("a token without permissions can be created")
	}
	app.Press("id:choose")
	app.WaitFor("id:search", wait)
	app.Press("id:scope.account.zone")
	app.Type("id:search", "dns")
	app.WaitFor("label:DNS Edit", wait)
	app.Press("label:DNS Read")
	app.Press("label:DNS Edit")
	app.Press("id:permissions-done")
	app.WaitForGone("id:permissions", wait)
	app.Press("id:reach.account.zone")
	app.WaitFor("text:Chosen zones", wait)
	app.Press("text:Chosen zones")
	app.WaitUntil(wait, func() bool { return !app.Enabled("id:form-save") })
	app.Type("id:places.account.zone >> role:combobox", "exam")
	app.WaitFor("text:example.com", wait)
	app.Press("text:example.com")
	app.WaitFor("label:Remove example.com", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Type("id:form-allow", "nowhere,")
	app.WaitFor("id:form-allow-bad", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("an address that is none can be saved")
	}
	app.Press("label:Remove nowhere")
	app.Type("id:form-allow", "192.0.2.9,")
	app.WaitFor("text:192.0.2.9/32", wait)
	app.Press("id:form-expiry")
	app.WaitFor("id:expiry-30", wait)
	app.Press("id:expiry-30")
	app.Press("id:form-save")
	app.WaitFor("id:value-dialog", wait)
	value := app.Find("id:value").Text
	c := tokens.NewClient(s.Session())
	made := named(t, c, tokens.User, "Deploy preview")
	if made.ID == "" || !strings.HasPrefix(value, "cfut_") || !strings.HasSuffix(value, made.Suffix) {
		t.Fatalf("the dialog shows %q for %+v", value, made)
	}
	if p := made.Policies; len(p) != 1 || len(p[0].Groups) != 1 || p[0].Groups[0].Name != "DNS Write" || len(p[0].Resources) != 1 || p[0].Resources[0].Name != tokens.ScopeZone+"."+cftest.ZoneID {
		t.Fatalf("the policies are %+v", p)
	}
	if left := time.Until(made.Expires); !slices.Equal(made.Allow, []string{"192.0.2.9/32"}) || left < 29*24*time.Hour || left > 31*24*time.Hour {
		t.Fatalf("made %+v", made)
	}
	app.Press("id:copy-value")
	app.WaitUntil(wait, func() bool { return app.Clipboard == value })
	app.Press("id:value-done")
	app.WaitForGone("id:value-dialog", wait)
	app.WaitFor("text:Deploy preview", wait)
	app.Press("text:Deploy preview")
	app.WaitFor("id:token-page", wait)
	if app.Exists("text:" + value) {
		t.Fatal("the value shows after its dialog")
	}
}

// TestCreateForUser names the user in a policy about them.
func TestCreateForUser(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "Who am I")
	app.Press("id:choose")
	app.WaitFor("id:search", wait)
	app.Press("id:scope.user")
	app.WaitFor("label:User Details Read", wait)
	app.Press("label:User Details Read")
	app.Press("id:permissions-done")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("id:value-dialog", wait)
	made := named(t, tokens.NewClient(s.Session()), tokens.User, "Who am I")
	if len(made.Policies) != 1 || made.Policies[0].Resources[0].Name != tokens.ScopeUser+"."+cftest.UserID {
		t.Fatalf("made %+v", made)
	}
}

// TestRefused keeps the form and what it holds, with Cloudflare's reason.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/tokens", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s, look{})
	app.WaitFor("text:Account tokens", wait)
	app.Press("text:Account tokens")
	app.WaitFor("text:CI deploys", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "Reader")
	app.Press("id:choose")
	app.WaitFor("label:D1 Read", wait)
	if app.Exists("id:scope.user") {
		t.Fatal("an account's token is offered the user's permissions")
	}
	app.Press("label:D1 Read")
	app.Press("id:permissions-done")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	if app.Find("id:form-name").Text != "Reader" {
		t.Fatal("the form lost its name")
	}
}

// open shows the token's page.
func open(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:token-page", wait)
}

// TestEdit changes a permission and leaves what the form cannot say, and what it was not asked to touch.
func TestEdit(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	was := named(t, c, tokens.User, "Backup to R2")
	app := start(t, s, look{})
	open(t, app, "Backup to R2")
	app.Press("id:edit")
	app.WaitFor("id:kept", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("there is something to save before a change")
	}
	app.Press("id:choose.account")
	app.WaitFor("label:Queues Read", wait)
	app.Press("label:Queues Read")
	app.Press("id:permissions-done")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitForGone("id:token-form", wait)
	app.WaitFor("text:Queues", wait)
	now := named(t, c, tokens.User, "Backup to R2")
	if len(now.Policies) != 2 || now.Policies[0].Resources[0] != was.Policies[0].Resources[0] || len(now.Policies[1].Groups) != 2 || now.Policies[1].Resources[0] != was.Policies[1].Resources[0] {
		t.Fatalf("the policies are now %+v", now.Policies)
	}
}

// TestEditStale keeps what was changed elsewhere while the form was open, and does not overwrite what both changed.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	app := start(t, s, look{})
	open(t, app, "DNS automation")
	id := named(t, c, tokens.User, "DNS automation").ID
	elsewhere := func(change func(*tokens.Token)) {
		t.Helper()
		if _, err := c.Update(t.Context(), tokens.User, id, func(k *tokens.Token) error { change(k); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
	elsewhere(func(k *tokens.Token) { k.Deny = nil })
	app.Clear("id:form-name")
	app.Type("id:form-name", "DNS robot")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitForGone("id:token-form", wait)
	if now := named(t, c, tokens.User, "DNS robot"); len(now.Deny) != 0 || len(now.Allow) != 2 {
		t.Fatalf("the token is now %+v", now)
	}
	app.WaitUntil(wait, func() bool { return !app.Exists("id:denied-ips") })
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
	elsewhere(func(k *tokens.Token) { k.Name = "Renamed" })
	app.Clear("id:form-name")
	app.Type("id:form-name", "Mine")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	if named(t, c, tokens.User, "Renamed").ID != id {
		t.Fatal("the newer name was overwritten")
	}
}

// TestLeave asks before it drops what was entered.
func TestLeave(t *testing.T) {
	app := start(t, cftest.Demo(), look{})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "x")
	app.Press("id:token-form >> label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:token-form", wait)
}

func TestTurnOffAndOn(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	app := start(t, s, look{})
	open(t, app, "DNS automation")
	app.Press("id:more")
	app.WaitFor("id:disable", wait)
	app.Press("id:disable")
	app.WaitFor("id:confirm-action", wait)
	if app.Exists("text:/another sign-in/") {
		t.Fatal("disabling another token warns of signing out")
	}
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return app.Exists("id:token-page >> text:Disabled") })
	if now := named(t, c, tokens.User, "DNS automation"); now.Status != tokens.Disabled || len(now.Deny) != 1 {
		t.Fatalf("the token is now %+v", now)
	}
	app.WaitForGone("id:confirm", wait)
	app.Press("id:more")
	app.WaitFor("id:enable", wait)
	app.Press("id:enable")
	app.WaitUntil(wait, func() bool { return app.Exists("id:token-page >> text:Active") })
}

// TestOwnToken marks the token this app signs in with, and warns before it stops working.
func TestOwnToken(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("id:own", wait)
	open(t, app, "Flaredeck")
	for _, action := range []string{"disable", "roll", "delete"} {
		app.WaitUntil(wait, func() bool { return app.Exists("id:more") && !app.Exists("id:confirm") })
		app.Press("id:more")
		app.WaitFor("id:"+action, wait)
		app.Press("id:" + action)
		app.WaitFor("text:/This app is signed in with it and will need another sign-in/", wait)
		app.Press("id:confirm-cancel")
		app.WaitForGone("id:confirm", wait)
	}
	s.Handle("GET /user/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 971, "Rate limited")
	})
	app = start(t, s, look{})
	open(t, app, "DNS automation")
	app.Press("id:more")
	app.WaitFor("id:roll", wait)
	app.Press("id:roll")
	app.WaitFor("text:/If this app is signed in with it/", wait)
}

// TestEditOwn asks before this app's own token is given other rights, and not for another name, which takes nothing from it.
func TestEditOwn(t *testing.T) {
	s := cftest.Demo()
	c := tokens.NewClient(s.Session())
	app := start(t, s, look{})
	app.WaitFor("id:own", wait)
	open(t, app, "Flaredeck")
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", " 2")
	app.Press("id:form-save")
	app.WaitForGone("id:token-form", wait)

	app.WaitFor("id:edit", wait)
	app.Press("id:edit")
	app.WaitFor("id:form-expiry", wait)
	app.Press("id:form-expiry")
	app.WaitFor("id:expiry-30", wait)
	app.Press("id:expiry-30")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("text:/This app is signed in with it and may lose access/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	if now := named(t, c, tokens.User, "Flaredeck 2"); !now.Expires.IsZero() || !app.Exists("id:token-form") {
		t.Fatalf("the form saved, or went, before the answer: %+v", now)
	}
	app.Press("id:form-save")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:token-form", wait)
	if now := named(t, c, tokens.User, "Flaredeck 2"); now.Expires.IsZero() {
		t.Fatal("the answer did not save")
	}
}

func TestRoll(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:Account tokens", wait)
	app.Press("text:Account tokens")
	open(t, app, "CI deploys")
	app.Press("id:more")
	app.WaitFor("id:roll", wait)
	app.Press("id:roll")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:value-dialog", wait)
	value := app.Find("id:value").Text
	if !strings.HasPrefix(value, "cfat_") {
		t.Fatalf("the dialog shows %q", value)
	}
	app.Press("id:value-done")
	app.WaitForGone("id:value-dialog", wait)
	app.WaitFor("text:cfat_…"+value[len(value)-4:], wait)
}

func TestDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	open(t, app, "Old laptop")
	app.Press("id:more")
	app.WaitFor("id:delete", wait)
	app.Press("id:delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:token-page", wait)
	app.WaitForGone("text:Old laptop", wait)
}

// TestLocked explains what the session lacks, in each tab by itself.
func TestLocked(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /user/tokens", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s, look{})
	app.WaitFor("id:locked", wait)
	if app.Exists("id:retry") || app.Enabled("id:add") {
		t.Fatal("a session without the permission is offered to try")
	}
	app.Press("text:Account tokens")
	app.WaitFor("text:CI deploys", wait)
	if app.Exists("id:locked") {
		t.Fatal("the account's tokens are locked too")
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /user/tokens", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "Something is off")
	})
	app := start(t, s, look{})
	app.WaitFor("text:/Something is off/", wait)
	s.Handle("GET /user/tokens", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 390})
	app.WaitFor("text:/^Used / >> nth=0", wait)
	open(t, app, "DNS automation")
	app.WaitFor("text:example.com", wait)
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
	app.WaitFor("id:choose.account.zone", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, l := range map[string]look{"desktop": {}, "phone": {width: 390}, "dark": {dark: true}, "chinese": {locale: "zh-Hans"}, "chinese-phone": {width: 390, locale: "zh-Hans"}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), l)
			shot := func(as string) {
				t.Helper()
				app.Advance(time.Second)
				app.Screenshot(name + "-" + as)
			}
			app.WaitFor("id:own", wait)
			shot("list")
			app.Press("id:add")
			app.WaitFor("id:form-template", wait)
			app.Press("id:form-template")
			app.WaitFor("id:template-edit-workers", wait)
			shot("templates")
			app.Press("id:template-edit-workers")
			app.WaitFor("id:choose.account", wait)
			shot("template")
			app.Press("id:token-form >> role:button >> nth=0")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:token-form", wait)
			app.Advance(time.Second)
			app.Press("text:DNS automation")
			app.WaitFor("text:example.com", wait)
			shot("token")
			app.Press("id:edit")
			app.WaitFor("id:place >> text:example.com", wait)
			shot("edit")
			app.Press("id:choose.account.zone")
			app.WaitFor("id:level >> nth=0", wait)
			shot("permissions")
			app.Press("id:permissions-done")
			app.WaitForGone("id:permissions", wait)
			app.Press("id:token-form >> role:button >> nth=0")
			app.WaitForGone("id:token-form", wait)
			// A page still sliding away takes the press on a platform.
			app.Advance(time.Second)
			// Another app coming to the front closes a menu.
			app.WaitUntil(4*wait, func() bool {
				if !app.Exists("id:roll") {
					app.Press("id:more")
				} else {
					app.Press("id:roll")
				}
				app.Advance(time.Second)
				return app.Exists("id:confirm-action")
			})
			shot("roll")
			app.Press("id:confirm-action")
			app.WaitFor("id:value-dialog", wait)
			shot("value")
			app.Press("id:value-done")
			app.WaitForGone("id:value-dialog", wait)
			app.Press("id:token-page >> role:button >> nth=0")
			app.WaitForGone("id:token-page", wait)
			app.Press("text:Backup to R2")
			app.WaitFor("id:token-page", wait)
			app.Press("id:edit")
			app.WaitFor("id:kept", wait)
			shot("kept")
		})
	}
	for name, l := range map[string]look{"own": {}, "chinese-own": {locale: "zh-Hans"}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), l)
			app.WaitFor("id:own", wait)
			open(t, app, "Flaredeck")
			app.Press("id:edit")
			app.WaitFor("id:remove >> nth=0", wait)
			app.Press("id:remove >> nth=0")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
			app.Press("id:form-save")
			app.WaitFor("id:confirm-action", wait)
			app.Advance(time.Second)
			app.Screenshot(name)
		})
	}
	t.Run("locked", func(t *testing.T) {
		s := cftest.Demo()
		s.Handle("GET /user/tokens", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
		})
		app := start(t, s, look{width: 390})
		app.WaitFor("id:locked", wait)
		app.Screenshot("locked")
	})
}

// TestItemUnread does not call a token gone while the user's own cannot be read, and opens it once they can.
func TestItemUnread(t *testing.T) {
	s, ok := cftest.Demo(), false
	mine := cftest.Demo()
	s.Handle("GET /user/tokens", func(r *cftest.Request) cftest.Response {
		if !ok {
			return cftest.Refuse(http.StatusBadRequest, 1000, "Something is broken")
		}
		list, err := tokens.NewClient(mine.Session()).List(t.Context(), tokens.User)
		if err != nil {
			t.Error(err)
		}
		all := []map[string]any{}
		for _, one := range list {
			all = append(all, map[string]any{"id": one.ID, "name": one.Name, "status": "active"})
		}
		return cftest.Page(r, all)
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return tokens.View{Session: s.Session(), AccountID: cftest.AccountID, Item: cftest.OwnTokenID}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:retry", wait)
	app.WaitUntil(wait, func() bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool {
			return strings.HasPrefix(r, "GET /accounts/"+cftest.AccountID+"/tokens")
		})
	})
	app.Advance(time.Second)
	if app.Exists("text:Not found") {
		t.Error("a token that could not be looked for is said to be gone")
	}
	app.Post(func() { ok = true })
	app.Press("id:retry")
	app.WaitFor("id:token-page", wait)
}
