package workers_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

const accessApps = "/accounts/" + account + "/access/apps"

// own are the guards that name the script itself.
func own(list []workers.Guard) []workers.Guard {
	return slices.DeleteFunc(slices.Clone(list), func(g workers.Guard) bool { return !g.Own })
}

// TestGuard puts an application in front of a script, by a rule of its own and by a policy of the account, and takes it away.
func TestGuard(t *testing.T) {
	s, bodies := bodies("/access/apps")
	c, ctx := workers.NewClient(s), t.Context()
	list, err := c.Guards(ctx, account, "auth")
	if err != nil || len(list) != 1 || list[0].Own || list[0].Scope != workers.GuardVersions || !list[0].Shared {
		t.Fatalf("before that %+v, %v", list, err)
	}
	company := access.Policy{Name: "example.com", Action: access.Allow, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.EmailDomain, "example.com")}}}
	made, err := c.Guard(ctx, account, "auth", true, company)
	if err != nil || made.App.ID == "" || !made.Own || made.Scope != workers.GuardVersions {
		t.Fatalf("Guard = %+v, %v", made, err)
	}
	var body struct {
		Type, Name, Domain string
		Destinations       []map[string]string
		Policies           []struct {
			Decision string
			Include  []map[string]map[string]string
		}
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(bodies()[len(bodies())-1], "POST ")), &body); err != nil {
		t.Fatal(err)
	}
	if body.Type != "self_hosted" || body.Name != "Access for auth" || body.Domain != "" || len(body.Destinations) != 1 || body.Destinations[0]["type"] != "preview_worker" || len(body.Destinations[0]["worker_id"]) != 32 ||
		len(body.Policies) != 1 || body.Policies[0].Decision != "allow" || body.Policies[0].Include[0]["email_domain"]["domain"] != "example.com" {
		t.Errorf("sent %+v", body)
	}
	if list, err = c.Guards(ctx, account, "auth"); err != nil || len(own(list)) != 1 || own(list)[0].App.ID != made.App.ID || own(list)[0].Shared {
		t.Errorf("then %+v, %v", list, err)
	}
	if other, err := c.Guards(ctx, account, "webhooks"); err != nil || len(own(other)) != 0 {
		t.Errorf("another script has %+v, %v", other, err)
	}
	if err := c.Unguard(ctx, account, "auth", made.App.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Unguard(ctx, account, "auth", made.App.ID); err != nil {
		t.Errorf("once more: %v", err)
	}
	policies, err := access.NewClient(s).Policies(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	if made, err = c.Guard(ctx, account, "auth", false, policies[0]); err != nil || made.Scope != workers.GuardAll || made.App.Policies[0].ID != policies[0].ID || made.App.Destinations[0].Type != access.Worker {
		t.Errorf("by a policy of the account %+v, %v", made, err)
	}
	if _, err := c.Guard(ctx, account, "nobody", false, policies[0]); err == nil {
		t.Error("a script that is not there is guarded")
	}
}

// TestUnguardShared leaves an application what else it guards.
func TestUnguardShared(t *testing.T) {
	s := cftest.Demo()
	c, a, ctx := workers.NewClient(s.Session()), access.NewClient(s.Session()), t.Context()
	policies, err := a.Policies(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	made, err := c.Guard(ctx, account, "auth", false, policies[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpdateApp(ctx, account, made.App.ID, func(app *access.App) error {
		app.Destinations = append(app.Destinations, access.Destination{Type: access.Public, Address: "auth.example.com"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Unguard(ctx, account, "auth", made.App.ID); err != nil {
		t.Fatal(err)
	}
	if app, err := a.App(ctx, account, made.App.ID); err != nil || len(app.Destinations) != 1 || app.Destinations[0].Address != "auth.example.com" {
		t.Errorf("left is %+v, %v", app, err)
	}
}

// TestUnguardElsewhere leaves an application alone that was given to something else since it was read.
func TestUnguardElsewhere(t *testing.T) {
	s := cftest.Demo()
	c, a, ctx := workers.NewClient(s.Session()), access.NewClient(s.Session()), t.Context()
	policies, err := a.Policies(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	made, err := c.Guard(ctx, account, "auth", false, policies[0])
	if err != nil {
		t.Fatal(err)
	}
	s.Handle("GET /accounts/{account}/access/apps/{app}", func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"id":"` + made.App.ID + `","type":"self_hosted","name":"Access for auth","destinations":[]}`))
	})
	if err := c.Unguard(ctx, account, "auth", made.App.ID); err != nil {
		t.Fatal(err)
	}
	if sent(s, "DELETE "+accessApps) != nil || sent(s, "PUT "+accessApps) != nil {
		t.Error("an application that does not name the script was changed")
	}
}

// TestGuardException tells an application that lets everyone through from one that asks for a sign-in, as turning it off does the opposite.
func TestGuardException(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	policies, err := access.NewClient(s.Session()).Policies(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(policies, func(p access.Policy) bool { return p.Action == access.Bypass })
	made, err := c.Guard(ctx, account, "auth", false, policies[i])
	if err != nil || !made.Opens() {
		t.Fatalf("Guard = %+v, %v", made, err)
	}
	if made.App.Policies = append(made.App.Policies, policies[0]); made.Opens() || (workers.Guard{}).Opens() {
		t.Error("one that asks for a sign-in, or lets nobody in, counts as open")
	}
	app := start(t, s, 360)
	open(t, app, "auth", "triggers")
	app.WaitFor("text:The whole Worker · Health checks, without sign-in", wait)
	app.Press("id:unguard")
	app.WaitFor("text:Remove the exception?", wait)
	app.WaitFor("text:/lets people in without sign-in.*Access for auth is deleted/", wait)
	if app.Exists("text:/Everyone with the address gets in/") {
		t.Error("it warns of the opposite")
	}
	app.Press("id:confirm-action")
	app.WaitFor("id:add-guard", wait)
	app.WaitFor("text:Exception removed", wait)
}

// TestGuardHosts finds the applications of a hostname on workers.dev, as were made before a script could be named.
func TestGuardHosts(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/apps", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []json.RawMessage{
			json.RawMessage(`{"id":"1","type":"self_hosted","name":"address","domain":"auth.acme-labs.workers.dev","policies":[]}`),
			json.RawMessage(`{"id":"2","type":"self_hosted","name":"versions","destinations":[{"type":"public","uri":"*-auth.acme-labs.workers.dev/admin"}]}`),
			json.RawMessage(`{"id":"3","type":"self_hosted","name":"another","destinations":[{"type":"public","uri":"oauth.acme-labs.workers.dev"},null]}`),
			json.RawMessage(`{"id":"4","type":"saas","name":"software","destinations":[{"type":"all_workers"}]}`),
			json.RawMessage(`{"id":"5","type":"self_hosted","name":"everything","destinations":[{"type":"all_workers"}]}`),
		})
	})
	list, err := workers.NewClient(s.Session()).Guards(t.Context(), account, "auth")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range list {
		got = append(got, g.App.Name+" "+g.Host)
	}
	slices.Sort(got)
	if want := []string{"address auth.acme-labs.workers.dev", "everything ", "versions *-auth.acme-labs.workers.dev/admin"}; !slices.Equal(got, want) {
		t.Errorf("Guards = %q", got)
	}
}

// TestGuardFlow turns sign-in on and off from the page of a script, at a phone's width.
func TestGuardFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 360)
	open(t, app, "auth", "triggers")
	app.WaitFor("id:add-guard", wait)
	app.Press("id:add-guard")
	app.WaitFor("id:guard-form-submit", wait)
	if app.Find("id:guard-form-submit").Props.Disabled != true {
		t.Error("it can be turned on for nobody")
	}
	app.Press("id:guard-all")
	app.WaitFor("text:/ask for a sign-in at once/", wait)
	app.Type("id:guard-domain", "@example.com")
	app.Press("id:guard-form-submit")
	app.WaitForGone("id:guard-form", wait)
	app.WaitFor("text:The whole Worker · example.com", wait)
	app.WaitForGone("id:add-guard", wait)
	if got := app.Find("id:unguard").Props.Label; got != "Turn off Access for auth" {
		t.Errorf("the button is called %q", got)
	}
	if f := app.Find("id:unguard").WindowFrame(); f.Origin.X+f.Size.Width > 360 {
		t.Errorf("the button ends at %v", f.Origin.X+f.Size.Width)
	}
	app.Press("id:unguard")
	app.WaitFor("text:/Access for auth is deleted/", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:add-guard", wait)
	if len(sent(s, "DELETE "+accessApps)) != 1 {
		t.Error("the application stayed")
	}
}

// TestGuardTrouble says that Zero Trust is missing, and keeps the dialog with what Cloudflare refused.
func TestGuardTrouble(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/apps", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9999, "access.api.error.not_enabled: Access is not enabled. Visit the Access dashboard at https://dash.cloudflare.com/ and click the 'Enable Access' button.")
	})
	app := start(t, s, 900)
	open(t, app, "auth", "triggers")
	app.WaitFor("id:no-zero-trust", wait)
	app.Press("id:open-dashboard")
	if len(app.OpenedURLs) != 1 || !strings.HasPrefix(app.OpenedURLs[0], "https://one.dash.cloudflare.com/") {
		t.Errorf("opened %v", app.OpenedURLs)
	}

	s = cftest.Demo()
	s.Handle("POST /accounts/{account}/access/apps", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = start(t, s, 900)
	open(t, app, "auth", "triggers")
	app.WaitFor("id:add-guard", wait)
	app.Press("id:add-guard")
	app.WaitFor("id:guard-policy", wait)
	app.Settle()
	app.Press("id:guard-policy")
	app.WaitFor("text:Engineering", wait)
	if app.Exists("text:Sanctioned countries") || app.Exists("text:Health checks") {
		t.Error("a policy that lets nobody or everybody in is offered")
	}
	app.Press("text:Engineering")
	app.WaitForGone("id:guard-domain", wait)
	app.Press("id:guard-form-submit")
	app.WaitFor("text:/Authentication error/", wait)
}

// TestLookGuard saves how sign-in is asked for and shown.
func TestLookGuard(t *testing.T) {
	looks(func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		open(t, app, "auth", "triggers")
		app.WaitFor("id:add-guard", wait)
		app.Press("id:add-guard")
		app.WaitFor("id:guard-form-submit", wait)
		app.Press("id:guard-all")
		app.Type("id:guard-domain", "example.com")
		shot("access-form")
		app.Press("id:guard-form-submit")
		app.WaitFor("id:unguard", wait)
		shot("access")
	})
}
