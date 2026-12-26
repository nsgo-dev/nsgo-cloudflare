package access_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func client(s *cftest.Server) *access.Client { return access.NewClient(s.Session()) }

// app returns the account's application called name.
func app(t *testing.T, s *cftest.Server, name string) access.App {
	t.Helper()
	list, err := client(s).Apps(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(a access.App) bool { return a.Name == name })
	if i < 0 {
		t.Fatalf("no application %q", name)
	}
	return list[i]
}

func policy(t *testing.T, s *cftest.Server, name string) access.Policy {
	t.Helper()
	list, err := client(s).Policies(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(p access.Policy) bool { return p.Name == name })
	if i < 0 {
		t.Fatalf("no policy %q", name)
	}
	return list[i]
}

func token(t *testing.T, s *cftest.Server, name string) access.ServiceToken {
	t.Helper()
	list, err := client(s).Tokens(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(o access.ServiceToken) bool { return o.Name == name })
	if i < 0 {
		return access.ServiceToken{}
	}
	return list[i]
}

// kept is what the API has of a path now.
func kept(t *testing.T, s *cftest.Server, path string) map[string]any {
	t.Helper()
	var got map[string]any
	if err := s.Session().JSON(t.Context(), http.MethodGet, "accounts/"+cftest.AccountID+"/access/"+path, nil, nil, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestApps(t *testing.T) {
	s := cftest.Demo()
	c := client(s)
	ctx := t.Context()
	team, health := policy(t, s, "Engineering"), policy(t, s, "Health checks")
	made, err := c.CreateApp(ctx, cftest.AccountID, access.App{Name: "Wiki", Session: "24h", Launcher: true, Policies: []access.Policy{team, health},
		Destinations: []access.Destination{{Type: access.Public, Address: "wiki.example.com"}, {Type: access.Public, Address: "example.com/wiki"}}})
	if err != nil || made.ID == "" || made.Domain != "wiki.example.com" || len(made.Destinations) != 2 || made.Audience == "" {
		t.Fatalf("CreateApp = %+v, %v", made, err)
	}
	if len(made.Policies) != 2 || made.Policies[0].Name != "Engineering" || made.Policies[1].Action != access.Bypass {
		t.Fatalf("the application has the policies %+v", made.Policies)
	}
	changed, err := c.UpdateApp(ctx, cftest.AccountID, made.ID, func(a *access.App) error {
		a.Policies = []access.Policy{health, team}
		a.Destinations = a.Destinations[1:]
		return nil
	})
	if err != nil || changed.Domain != "example.com/wiki" || changed.Policies[0].Name != "Health checks" || changed.Audience != made.Audience {
		t.Fatalf("UpdateApp = %+v, %v", changed, err)
	}
	no := errors.New("no")
	if _, err := c.UpdateApp(ctx, cftest.AccountID, made.ID, func(*access.App) error { return no }); err != no {
		t.Fatalf("UpdateApp answers %v, not the error of change", err)
	}
	if err := c.RevokeSessions(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.DeleteApp(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.App(ctx, cftest.AccountID, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted application answers %v", err)
	}
}

// TestAppKeepsSettings changes a name, and nothing else of what Cloudflare keeps.
func TestAppKeepsSettings(t *testing.T) {
	for _, name := range []string{"Admin", "Grafana", "Deploy hooks", "Notion", "Outline", "Runbooks"} {
		s := cftest.Demo()
		id := app(t, s, name).ID
		before := kept(t, s, "apps/"+id)
		if _, err := client(s).UpdateApp(t.Context(), cftest.AccountID, id, func(a *access.App) error { a.Name += "!"; return nil }); err != nil {
			t.Fatal(err)
		}
		after := kept(t, s, "apps/"+id)
		if after["name"] != name+"!" {
			t.Errorf("the application is called %v", after["name"])
		}
		for k, v := range before {
			was, _ := json.Marshal(v)
			is, _ := json.Marshal(after[k])
			if k != "name" && k != "updated_at" && string(is) != string(was) && v != nil {
				t.Errorf("%s: %s was %s and is %s", name, k, was, is)
			}
		}
	}
}

// TestSettings lists what the fields leave out, but no secret.
func TestSettings(t *testing.T) {
	s := cftest.Demo()
	got := map[string]string{}
	for _, set := range app(t, s, "Admin").Settings() {
		got[set.Name] = set.Value
	}
	if got["cors_headers.allowed_origins"] != "https://app.example.com" || got["cors_headers.max_age"] != "600" || got["scim_config.remote_uri"] == "" {
		t.Errorf("Settings = %v", got)
	}
	for name, value := range got {
		if strings.Contains(value, "demo-password") || strings.Contains(name, "authentication") {
			t.Errorf("%s shows %s", name, value)
		}
	}
	if list := app(t, s, "Production SSH").Settings(); !slices.Contains(list, access.Setting{Name: "target_criteria[0].target_attributes.hostname", Value: "prod-1, prod-2"}) {
		t.Errorf("Settings = %v", list)
	}
}

// TestPages reads lists to their end, and stops where a list ignores the page it is asked for.
func TestPages(t *testing.T) {
	s := cftest.New()
	many := make([]map[string]any, 230)
	for i := range many {
		many[i] = map[string]any{"id": strconv.Itoa(i), "name": strconv.Itoa(i), "type": "bookmark", "decision": "allow"}
	}
	for _, kind := range []string{"apps", "policies", "groups", "service_tokens", "identity_providers"} {
		s.Handle("GET /accounts/{account}/access/"+kind, func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	}
	c, ctx := client(s), t.Context()
	apps, err := c.Apps(ctx, "a")
	policies, err2 := c.Policies(ctx, "a")
	groups, err3 := c.Groups(ctx, "a")
	tokens, err4 := c.Tokens(ctx, "a")
	methods, err5 := c.LoginMethods(ctx, "a")
	if err := errors.Join(err, err2, err3, err4, err5); err != nil {
		t.Fatal(err)
	}
	if len(apps) != 230 || len(policies) != 230 || len(groups) != 230 || len(tokens) != 230 || len(methods) != 230 {
		t.Fatalf("%d applications, %d policies, %d groups, %d tokens, %d login methods", len(apps), len(policies), len(groups), len(tokens), len(methods))
	}
	s.Handle("GET /accounts/{account}/access/groups", func(*cftest.Request) cftest.Response { return cftest.Result(many) })
	if groups, err = c.Groups(ctx, "a"); err != nil || len(groups) != 230 {
		t.Fatalf("%d groups, %v", len(groups), err)
	}
}

// TestPolicies keeps rules and settings the fields do not know.
func TestPolicies(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	old := policy(t, s, "Contractors, approved")
	if old.Session != "6h" || old.Apps != 1 || len(old.Require) != 3 || old.Require[0].Kind != access.WithPosture || old.Require[0].Value != "8f1c2a4e-6b1d-4b3f-9f0e-2f5f0c6f7a10" || old.Require[2].Known() || !strings.Contains(old.Require[2].Value, "mfa") {
		t.Fatalf("the policy is %+v", old)
	}
	before := kept(t, s, "policies/"+old.ID)
	changed, err := c.UpdatePolicy(ctx, cftest.AccountID, old.ID, func(p *access.Policy) error {
		p.Include = append(p.Include, access.NewRule(access.EmailDomain, "example.org"), access.NewRule(access.Everyone, ""))
		p.Session = ""
		return nil
	})
	if err != nil || len(changed.Include) != 4 || changed.Session != "" {
		t.Fatalf("UpdatePolicy = %+v, %v", changed, err)
	}
	after := kept(t, s, "policies/"+old.ID)
	for _, k := range []string{"require", "approval_groups", "approval_required", "purpose_justification_prompt", "account_id"} {
		was, _ := json.Marshal(before[k])
		if is, _ := json.Marshal(after[k]); string(is) != string(was) {
			t.Errorf("%s was %s and is %s", k, was, is)
		}
	}
	if include, _ := json.Marshal(after["include"]); !strings.Contains(string(include), `{"email_domain":{"domain":"example.org"}},{"everyone":{}}`) {
		t.Errorf("include is %s", include)
	}
	made, err := c.CreatePolicy(ctx, cftest.AccountID, access.Policy{Name: "All", Action: access.Block, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.Everyone, "")}}})
	if err != nil || made.ID == "" || made.Action != access.Block {
		t.Fatalf("CreatePolicy = %+v, %v", made, err)
	}
	for range 2 {
		if err := c.DeletePolicy(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.DeletePolicy(ctx, cftest.AccountID, old.ID); err == nil {
		t.Fatal("a policy in use was deleted")
	}
}

func TestGroups(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	made, err := c.CreateGroup(ctx, cftest.AccountID, access.Group{Name: "Japan", Rules: access.Rules{Include: []access.Rule{access.NewRule(access.Country, "JP")}}})
	if err != nil || made.ID == "" {
		t.Fatalf("CreateGroup = %+v, %v", made, err)
	}
	changed, err := c.UpdateGroup(ctx, cftest.AccountID, made.ID, func(g *access.Group) error {
		g.Exclude = []access.Rule{access.NewRule(access.IP, "192.0.2.0/24")}
		return nil
	})
	if err != nil || len(changed.Exclude) != 1 || changed.Include[0].Value != "JP" {
		t.Fatalf("UpdateGroup = %+v, %v", changed, err)
	}
	if err := c.DeleteGroup(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := c.Groups(ctx, cftest.AccountID); err != nil || len(list) != 3 || list[0].Name != "Contractors" {
		t.Fatalf("Groups = %+v, %v", list, err)
	}
}

func TestTokens(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	made, err := c.CreateToken(ctx, cftest.AccountID, "backup", "8760h")
	if err != nil || made.ClientSecret == "" || made.ClientID == "" || time.Until(made.Expires) < 364*24*time.Hour {
		t.Fatalf("CreateToken = %+v, %v", made.ServiceToken, err)
	}
	next, err := c.RotateToken(ctx, cftest.AccountID, made.ID, time.Hour)
	if err != nil || next.ClientSecret == made.ClientSecret || next.ClientID != made.ClientID {
		t.Fatalf("RotateToken = %+v, %v", next.ServiceToken, err)
	}
	old := token(t, s, "legacy-sync")
	if !old.Expires.Before(time.Now()) {
		t.Fatalf("legacy-sync expires %v", old.Expires)
	}
	if fresh, err := c.RefreshToken(ctx, cftest.AccountID, old.ID); err != nil || !fresh.Expires.After(time.Now()) {
		t.Fatalf("RefreshToken = %+v, %v", fresh, err)
	}
	if leaked := token(t, s, "notebook"); !leaked.Disabled || leaked.Leaked.IsZero() || !leaked.Used.IsZero() {
		t.Fatalf("notebook is %+v", leaked)
	}
	if forever := token(t, s, "warehouse-export"); !forever.Expires.IsZero() || forever.Disabled {
		t.Fatalf("warehouse-export is %+v", forever)
	}
	if err := c.DeleteToken(ctx, cftest.AccountID, token(t, s, "ci-deploy").ID); !access.InUse(err) {
		t.Fatalf("deleting a token in use answers %v", err)
	}
	for range 2 {
		if err := c.DeleteToken(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestLostAnswer sends nothing twice that would make a second secret or application.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	for _, path := range []string{"service_tokens", "service_tokens/{id}/rotate", "apps", "policies", "groups", "identity_providers"} {
		s.Handle("POST /accounts/{account}/access/"+path, func(*cftest.Request) cftest.Response {
			asked++
			return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
		})
	}
	c, ctx := client(s), t.Context()
	_, err := c.CreateToken(ctx, "a", "x", access.Forever)
	_, err2 := c.RotateToken(ctx, "a", "x", 0)
	_, err3 := c.CreateApp(ctx, "a", access.App{Name: "x"})
	_, err4 := c.CreatePolicy(ctx, "a", access.Policy{Name: "x"})
	_, err5 := c.CreateGroup(ctx, "a", access.Group{Name: "x"})
	_, err6 := c.CreateLoginMethod(ctx, "a", access.LoginMethod{Name: "x", Type: access.OneTimePIN}, "")
	if err == nil || err2 == nil || err3 == nil || err4 == nil || err5 == nil || err6 == nil || asked != 6 {
		t.Fatalf("%d requests; %v, %v, %v, %v, %v, %v", asked, err, err2, err3, err4, err5, err6)
	}
}

func TestLogins(t *testing.T) {
	c, ctx := client(cftest.Demo()), t.Context()
	seen := map[string]bool{}
	until := time.Now()
	for page := 1; ; page++ {
		list, err := c.Logins(ctx, cftest.AccountID, access.LoginQuery{Until: until, Page: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range list {
			seen[l.Key()] = true
		}
		if len(list) < access.LoginLimit {
			break
		}
	}
	if len(seen) != 130 {
		t.Fatalf("%d logins", len(seen))
	}
	list, err := c.Logins(ctx, cftest.AccountID, access.LoginQuery{Email: "stranger"})
	if err != nil || len(list) == 0 || slices.ContainsFunc(list, func(l access.Login) bool { return l.Allowed || l.Email != "stranger@example.org" }) {
		t.Fatalf("Logins = %+v, %v", list, err)
	}
}

func TestRules(t *testing.T) {
	for r, want := range map[[2]string]bool{
		{access.Email, "ana@example.com"}: true, {access.Email, "ana"}: false, {access.Email, "@example.com"}: false, {access.EmailDomain, "example.com"}: true, {access.EmailDomain, "@example.com"}: false,
		{access.IP, "192.0.2.1"}: true, {access.IP, "2001:db8::/32"}: true, {access.IP, "192.0.2.0/40"}: false, {access.Country, "JP"}: true, {access.Country, "Japan"}: false, {access.Everyone, ""}: true, {access.InGroup, ""}: false,
	} {
		if access.NewRule(r[0], r[1]).Valid() != want {
			t.Errorf("a rule of %v is valid: %v", r, !want)
		}
	}
}

// notEnabled makes s an account whose Zero Trust nobody set up.
func notEnabled(s *cftest.Server) {
	for _, kind := range []string{"apps", "policies", "groups", "service_tokens", "identity_providers", "logs/access_requests"} {
		s.Handle("GET /accounts/{account}/access/"+kind, func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 9999, "access.api.error.not_enabled: Access is not enabled. Visit the Access dashboard at https://dash.cloudflare.com/ and click the 'Enable Access' button.")
		})
	}
}

func TestNotEnabled(t *testing.T) {
	s := cftest.New()
	notEnabled(s)
	if _, err := client(s).Apps(t.Context(), "a"); !access.NotEnabled(err) {
		t.Fatalf("Apps answers %v", err)
	}
	if access.NotEnabled(errors.New("access.api.error.not_enabled")) || access.NotEnabled(nil) {
		t.Fatal("an error that is no answer of Cloudflare's says Zero Trust is not set up")
	}
}

// TestEnableToken disables a token and takes it back, but not one whose secret leaked before it is rotated.
func TestEnableToken(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	was := token(t, s, "ci-deploy")
	for _, on := range []bool{false, true} {
		if now, err := c.EnableToken(ctx, cftest.AccountID, was.ID, on); err != nil || now.Disabled == on || now.Name != was.Name || now.Duration != was.Duration || !now.Expires.Equal(was.Expires) {
			t.Fatalf("EnableToken(%v) = %+v, %v", on, now, err)
		}
	}
	if tags := kept(t, s, "service_tokens/"+was.ID)["tags"]; !reflect.DeepEqual(tags, map[string]any{"environment": "production"}) {
		t.Fatalf("the tags are %v", tags)
	}
	leaked := token(t, s, "notebook")
	if _, err := c.EnableToken(ctx, cftest.AccountID, leaked.ID, true); err == nil {
		t.Fatal("a leaked token can be enabled")
	}
	if _, err := c.RotateToken(ctx, cftest.AccountID, leaked.ID, 0); err != nil {
		t.Fatal(err)
	}
	if now, err := c.EnableToken(ctx, cftest.AccountID, leaked.ID, true); err != nil || now.Disabled {
		t.Fatalf("EnableToken = %+v, %v", now, err)
	}
}

// TestOtherTypes refuses to save an application of a type whose settings App does not know, before anything is sent.
func TestOtherTypes(t *testing.T) {
	s := cftest.Demo()
	for _, name := range []string{"Production SSH", "App Launcher"} {
		id := app(t, s, name).ID
		before := kept(t, s, "apps/"+id)
		if _, err := client(s).UpdateApp(t.Context(), cftest.AccountID, id, func(a *access.App) error { a.Name += "!"; return nil }); err == nil {
			t.Errorf("%s was saved", name)
		}
		if after := kept(t, s, "apps/"+id); after["name"] != before["name"] || asked(s, http.MethodPut, id) {
			t.Errorf("%s was changed: %v", name, after)
		}
	}
}

// TestLauncherDefault keeps an application in the App Launcher when the answer leaves out that it is, which is the default.
func TestLauncherDefault(t *testing.T) {
	s := cftest.New()
	var sent map[string]any
	s.Handle("GET /accounts/{account}/access/apps/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "x", "name": "Old", "type": "self_hosted", "domain": "old.example.com"})
	})
	s.Handle("PUT /accounts/{account}/access/apps/{id}", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	if _, err := client(s).UpdateApp(t.Context(), "a", "x", func(a *access.App) error { a.Name = "New"; return nil }); err != nil {
		t.Fatal(err)
	}
	if sent["app_launcher_visible"] != true || sent["name"] != "New" {
		t.Fatalf("sent %v", sent)
	}
}

// TestLastPublicHost takes away the only public hostname, which must not stay as the primary address.
func TestLastPublicHost(t *testing.T) {
	s := cftest.Demo()
	id := app(t, s, "Admin").ID
	changed, err := client(s).UpdateApp(t.Context(), cftest.AccountID, id, func(a *access.App) error {
		a.Destinations = slices.DeleteFunc(a.Destinations, func(d access.Destination) bool { return d.Type == access.Public })
		return nil
	})
	if err != nil || changed.Domain != "" || len(changed.Destinations) != 1 {
		t.Fatalf("UpdateApp = %+v, %v", changed, err)
	}
}

// TestPublicPaths says which paths of an application are open to everyone.
func TestPublicPaths(t *testing.T) {
	if list := app(t, cftest.Demo(), "Grafana").Settings(); !slices.Contains(list, access.Setting{Name: "destinations[1].overrides[0].path_pattern", Value: "/health"}) {
		t.Errorf("Settings = %v", list)
	}
}

// TestCreateForWorker makes an application of a script, with a policy that is its own.
func TestCreateForWorker(t *testing.T) {
	c, ctx := client(cftest.Demo()), t.Context()
	id := strings.Repeat("a1", 16)
	company := access.Policy{Name: "Company", Action: access.Allow, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.EmailDomain, "example.com")}}}
	for _, d := range []access.Destination{{Type: access.Worker, Address: id}, {Type: access.WorkerPreviews, Address: id}, {Type: access.AllWorkers}, {Type: access.AllWorkerPreviews}} {
		made, err := c.CreateApp(ctx, cftest.AccountID, access.App{Name: "Worker", Destinations: []access.Destination{d}, Policies: []access.Policy{company}})
		if err != nil || made.Domain != "" || len(made.Destinations) != 1 || made.Destinations[0].Type != d.Type || made.Destinations[0].Address != d.Address {
			t.Fatalf("CreateApp = %+v, %v", made, err)
		}
		if p := made.Policies; len(p) != 1 || p[0].ID == "" || p[0].Name != "Company" || len(p[0].Include) != 1 || p[0].Include[0].Value != "example.com" {
			t.Errorf("its policies are %+v", p)
		}
	}
}
