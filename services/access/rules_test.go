package access_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
)

// TestRuleForms reads the rules that say more than one thing, and writes them the way they came.
func TestRuleForms(t *testing.T) {
	const idp = "0f3b5a1e-7c0d-4a53-8b1e-5d5a4a0c2f11"
	for raw, want := range map[string]access.Rule{
		`{"github-organization":{"identity_provider_id":"` + idp + `","name":"acme","team":"platform"}}`: {Kind: access.InGitHub, Value: "acme/platform", Method: idp},
		`{"github-organization":{"identity_provider_id":"` + idp + `","name":"acme"}}`:                   {Kind: access.InGitHub, Value: "acme", Method: idp},
		`{"gsuite":{"email":"staff@example.com","identity_provider_id":"` + idp + `"}}`:                  {Kind: access.InWorkspace, Value: "staff@example.com", Method: idp},
		`{"email_list":{"id":"l"}}`:                    {Kind: access.OnEmailList, Value: "l"},
		`{"ip_list":{"id":"l"}}`:                       {Kind: access.OnIPList, Value: "l"},
		`{"device_posture":{"integration_uid":"p"}}`:   {Kind: access.WithPosture, Value: "p"},
		`{"github-organization":{"name":"acme"}}`:      {Kind: access.InGitHub, Value: `{"name":"acme"}`},
		`{"gsuite":{"email":"staff@example.com"}}`:     {Kind: access.InWorkspace, Value: `{"email":"staff@example.com"}`},
		`{"device_posture":{"integration_uid":null}}`:  {Kind: access.WithPosture, Value: `{"integration_uid":null}`},
		`{"email_list":{"id":"l","something":"else"}}`: {Kind: access.OnEmailList, Value: `{"id":"l","something":"else"}`},
	} {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/access/groups/{id}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"id": "g", "name": "G", "include": []any{json.RawMessage(raw)}})
		})
		g, err := client(s).Group(t.Context(), "a", "g")
		if err != nil || len(g.Include) != 1 {
			t.Fatalf("Group = %+v, %v", g, err)
		}
		got := g.Include[0]
		if got.Kind != want.Kind || got.Value != want.Value || got.Method != want.Method || got.Known() == strings.HasPrefix(want.Value, "{") {
			t.Errorf("%s reads as %+v", raw, got)
		}
		if back, _ := json.Marshal(got); string(back) != raw {
			t.Errorf("%s comes back as %s", raw, back)
		}
		if want.Method != "" || want.Known() {
			if made, _ := json.Marshal(access.Rule{Kind: want.Kind, Value: want.Value, Method: want.Method}); string(made) != raw {
				t.Errorf("%+v is written as %s", want, made)
			}
		}
	}
	for r, want := range map[[3]string]bool{
		{access.InGitHub, "acme", idp}: true, {access.InGitHub, "acme/platform", idp}: true, {access.InGitHub, "acme/", idp}: false, {access.InGitHub, "/platform", idp}: false, {access.InGitHub, "a/b/c", idp}: false, {access.InGitHub, "acme/Platform Team", idp}: true, {access.InGitHub, "acme/ platform", idp}: false, {access.InGitHub, "github.com/acme", idp}: false, {access.InGitHub, "acme", ""}: false,
		{access.InWorkspace, "staff@example.com", idp}: true, {access.InWorkspace, "staff", idp}: false, {access.OnEmailList, "", ""}: false,
	} {
		if (access.Rule{Kind: r[0], Value: r[1], Method: r[2]}).Valid() != want {
			t.Errorf("a rule of %v is valid: %v", r, !want)
		}
	}
}

func TestLists(t *testing.T) {
	c, ctx := client(cftest.Demo()), t.Context()
	lists, err := c.Lists(ctx, cftest.AccountID)
	i := slices.IndexFunc(lists, func(l access.List) bool { return l.Name == "Former contractors" })
	if err != nil || i < 0 || lists[i].Type != access.EmailAddresses || lists[i].Count != 2 || !slices.IsSortedFunc(lists, func(a, b access.List) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatalf("Lists = %+v, %v", lists, err)
	}
	postures, err := c.Postures(ctx, cftest.AccountID)
	if err != nil || len(postures) != 2 || postures[0].Name != "Disk encryption" || postures[0].Type != "disk_encryption" {
		t.Fatalf("Postures = %+v, %v", postures, err)
	}
}

func TestPolicyTest(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	var seen []int
	got, err := c.TestPolicy(ctx, cftest.AccountID, access.Policy{Action: access.Allow, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.EmailDomain, "example.com")}, Exclude: []access.Rule{access.NewRule(access.Email, "intern@example.com")}}}, func(now access.PolicyTest) { seen = append(seen, now.Percent) })
	if err != nil || got.Status != "complete" || got.Approved != 3 || got.Blocked != 3 || len(got.People) != got.Users || !slices.Equal(seen, []int{40, 100}) {
		t.Fatalf("TestPolicy = %+v, %v after %v", got, err, seen)
	}
	if first := got.People[0]; first.Email != "ana@example.net" || first.Result != "blocked" {
		t.Fatalf("the first is %+v", first)
	}
	if _, err := c.TestPolicy(ctx, cftest.AccountID, access.Policy{Action: access.Allow}, nil); err == nil {
		t.Fatal("a policy about nobody is tested")
	}
}

// TestAddOtherRules makes a rule of each kind that names something else of the account.
func TestAddOtherRules(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-groups")
	ui.WaitFor("text:Office network", wait)
	ui.Press("id:add")
	ui.WaitFor("id:group-form", wait)
	ui.Type("id:group-name", "Trusted")
	ui.Press("id:include-add")
	choose(ui, "id:include-kind", "id:kind-github-organization")
	ui.Type("id:include-values", "acme-labs,acme-labs/,acme-labs/a/b,")
	text(ui, "id:bad-value", "acme-labs/a/b")
	if ui.Exists("id:include-method") {
		t.Fatal("there is a choice of one login method")
	}
	ui.Press("label:Remove acme-labs/a/b")
	ui.WaitForGone("id:bad-value", wait)
	ui.Press("id:include-add")
	choose(ui, "id:include-kind >> nth=1", "id:kind-gsuite")
	ui.Type("id:include-values >> nth=1", "Staff@Example.com,")
	ui.Press("id:require-add")
	choose(ui, "id:require-kind", "id:kind-email_list")
	ui.Press("id:require-pick")
	ui.WaitFor("role:option >> text:Security reviewers", wait)
	if n := len(ui.Query("role:option >> text:Partner offices")); n != 0 {
		t.Fatal("a list of addresses of the network is offered for people's")
	}
	ui.Press("role:option >> text:Security reviewers")
	ui.WaitFor("id:picked >> nth=0", wait)
	ui.Press("id:require-add")
	choose(ui, "id:require-kind >> nth=1", "id:kind-device_posture")
	choose(ui, "id:require-pick >> nth=1", "text:Disk encryption")
	ui.Press("id:exclude-add")
	choose(ui, "id:exclude-kind", "id:kind-ip_list")
	choose(ui, "id:exclude-pick", "text:Partner offices")
	ui.Press("id:form-save")
	ui.WaitForGone("id:group-form", wait)
	ui.WaitFor("text:/GitHub organization acme-labs, Google Workspace group staff@example.com/", wait)

	groups, err := client(s).Groups(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	made := groups[slices.IndexFunc(groups, func(g access.Group) bool { return g.Name == "Trusted" })]
	raw, _ := json.Marshal(made.Include)
	if want := `[{"github-organization":{"identity_provider_id":"` + method(t, s, "GitHub").ID + `","name":"acme-labs"}},{"gsuite":{"email":"staff@example.com","identity_provider_id":"` + method(t, s, "Acme Google").ID + `"}}]`; string(raw) != want {
		t.Fatalf("saved %s, not %s", raw, want)
	}
	if len(made.Require) != 2 || made.Require[0].Kind != access.OnEmailList || made.Require[1].Value != "8f1c2a4e-6b1d-4b3f-9f0e-2f5f0c6f7a10" || len(made.Exclude) != 1 || made.Exclude[0].Kind != access.OnIPList {
		t.Fatalf("saved %+v", made)
	}
}

// TestRuleMethods chooses between two GitHub login methods, and says so where there is none.
func TestRuleMethods(t *testing.T) {
	s := cftest.Demo()
	second, err := client(s).CreateLoginMethod(t.Context(), cftest.AccountID, access.LoginMethod{Name: "GitHub of a partner", Type: access.GitHub, ClientID: "partner"}, "hush")
	if err != nil {
		t.Fatal(err)
	}
	ui := desktop(t, s)
	open(ui, "groups", "Engineering", "group-form")
	ui.WaitFor("id:include-method", wait)
	choose(ui, "id:include-method", "text:GitHub of a partner")
	ui.Press("id:form-save")
	ui.WaitForGone("id:group-form", wait)
	ui.WaitFor("text:/acme-labs.platform .GitHub of a partner./", wait)
	groups, err := client(s).Groups(t.Context(), cftest.AccountID)
	if err != nil || groups[1].Include[1].Method != second.ID || groups[1].Include[1].Value != "acme-labs/platform" {
		t.Fatalf("saved %+v, %v", groups, err)
	}

	s = cftest.Demo()
	if err := client(s).DeleteLoginMethod(t.Context(), cftest.AccountID, method(t, s, "Acme Google").ID); err != nil {
		t.Fatal(err)
	}
	ui = desktop(t, s)
	ui.Press("id:tab-groups")
	ui.WaitFor("text:Office network", wait)
	ui.Press("id:add")
	ui.WaitFor("id:group-form", wait)
	ui.Type("id:group-name", "Staff")
	ui.Press("id:include-add")
	choose(ui, "id:include-kind", "id:kind-gsuite")
	text(ui, "id:no-method", "Google Workspace")
	ui.Type("id:include-values", "staff@example.com,")
	if ui.Enabled("id:form-save") {
		t.Fatal("a rule about no login method can be saved")
	}
}

// TestTestPolicy tries what the form says before it is saved.
func TestTestPolicy(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-policies")
	ui.WaitFor("text:Deploy pipeline", wait)
	ui.Press("id:add")
	ui.WaitFor("id:policy-form", wait)
	if ui.Enabled("id:policy-test") {
		t.Fatal("a policy without a rule can be tested")
	}
	ui.Press("id:include-add")
	ui.WaitFor("id:include-values", wait)
	ui.Type("id:include-values", "ana@example.net,")
	ui.Press("id:policy-test")
	ui.WaitFor("id:test-page", wait)
	text(ui, "id:testing", "40%")
	text(ui, "id:test-counts", "1 allowed, 5 blocked")
	ui.WaitForGone("id:testing", wait)
	ui.WaitFor("text:ana@example.net", wait)
	ui.Type("id:search", "maya")
	ui.WaitForGone("text:ana@example.net", wait)
	if len(ui.Query("text:Blocked")) != 1 {
		t.Fatal("Maya gets in")
	}
	ui.Press("id:test-page >> label:Back")
	ui.WaitForGone("id:test-page", wait)
	ui.WaitFor("id:include-values", wait)
	if asked(s, http.MethodPost, "/access/policies") {
		t.Fatal("the test saved the policy")
	}
}

// TestPolicyTestAgain starts from nothing each time.
func TestPolicyTestAgain(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "policies", "Deploy pipeline", "policy-form")
	ui.Press("id:policy-test")
	ui.WaitFor("id:test-counts", wait)
	ui.WaitForGone("id:testing", wait)
	answer := make(chan struct{})
	s.Handle("POST /accounts/{account}/access/policy-tests", func(*cftest.Request) cftest.Response {
		<-answer
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:test-page >> id:refresh") })
	ui.Press("id:test-page >> id:refresh")
	ui.WaitFor("text:Testing… 0%", wait)
	close(answer)
	ui.WaitForGone("id:testing", wait)
}

func TestRefusedPolicyTest(t *testing.T) {
	s := cftest.Demo()
	refuse, nobody := true, false
	s.Handle("POST /accounts/{account}/access/policy-tests", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"id": "t", "status": "success"})
	})
	s.Handle("GET /accounts/{account}/access/policy-tests/t", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "t", "status": "exceeded time", "percent_users_processed": 10, "users_approved": 1, "users_blocked": 0, "users_errored": 2, "total_users": nil})
	})
	s.Handle("GET /accounts/{account}/access/policy-tests/t/users", func(*cftest.Request) cftest.Response {
		if nobody {
			return cftest.Result(nil)
		}
		return cftest.Result([]any{map[string]any{"id": "u", "email": nil, "name": nil, "status": "error"}})
	})
	ui := desktop(t, s)
	open(ui, "policies", "Deploy pipeline", "policy-form")
	ui.Press("id:policy-test")
	ui.WaitFor("id:test-page >> id:retry", wait)
	refuse = false
	ui.Press("id:test-page >> id:retry")
	ui.WaitFor("id:test-stopped", wait)
	text(ui, "id:test-counts", "1 allowed, 0 blocked, 2 not tested")
	ui.WaitFor("text:Not tested", wait)

	// It got to nobody, which is not a search that found nothing.
	nobody = true
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:test-page >> id:refresh") })
	ui.Press("id:test-page >> id:refresh")
	ui.WaitForGone("text:Not tested", wait)
	ui.WaitForGone("id:testing", wait)
	if ui.Exists("id:no-match") || ui.Exists("id:test-page >> id:search") || !ui.Exists("id:test-stopped") {
		t.Fatalf("a test that got to nobody shows %q", ui.Texts())
	}
}

// TestRuleNames gives every control of the editor a name of its own, also where two rows are about the same kind.
func TestRuleNames(t *testing.T) {
	s := cftest.Demo()
	if _, err := client(s).CreateLoginMethod(t.Context(), cftest.AccountID, access.LoginMethod{Name: "GitHub of a partner", Type: access.GitHub, ClientID: "partner"}, "hush"); err != nil {
		t.Fatal(err)
	}
	ui := desktop(t, s)
	ui.Press("id:tab-groups")
	ui.WaitFor("text:Engineering", wait)
	ui.Press("id:add")
	ui.WaitFor("id:group-form", wait)
	once := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			ui.WaitUntil(wait, func() bool { return ui.Exists("label:Include any of: " + label) })
			if n := len(ui.Query("label:Include any of: " + label)); n != 1 {
				t.Errorf("%d controls are called %s", n, label)
			}
		}
	}
	ui.Press("id:include-add")
	ui.Press("id:include-add")
	choose(ui, "id:include-kind >> nth=1", "id:kind-email")
	once("Kind of rule 1", "Kind of rule 2", "Email", "Email 2", "Remove Email", "Remove Email 2")
	for _, i := range []string{"0", "1"} {
		choose(ui, "id:include-kind >> nth="+i, "id:kind-github-organization")
	}
	once("GitHub organization", "GitHub organization 2", "GitHub organization: Login method", "GitHub organization 2: Login method")
	for _, i := range []string{"0", "1"} {
		choose(ui, "id:include-kind >> nth="+i, "id:kind-login_method")
	}
	once("Login method: Add…", "Login method 2: Add…")
	ui.Press("label:Include any of: Remove Login method")
	ui.WaitForGone("label:Include any of: Remove Login method 2", wait)
	once("Remove Login method", "Login method: Add…")
}

func TestNarrowRules(t *testing.T) {
	s := cftest.Demo()
	if _, err := client(s).CreateLoginMethod(t.Context(), cftest.AccountID, access.LoginMethod{Name: "GitHub of a partner", Type: access.GitHub, ClientID: "partner"}, "hush"); err != nil {
		t.Fatal(err)
	}
	ui := start(t, s, 360, core.Environment{})
	ui.WaitFor("text:Grafana", wait)
	open(ui, "groups", "Engineering", "group-form")
	ui.WaitFor("id:include-method", wait)
	inside(t, ui, 360, "include-kind >> nth=1", "include-method", "include-values >> nth=1")
	for _, label := range []string{"Include any of: GitHub organization: Login method", "Include any of: GitHub organization", "Include any of: Kind of rule 2"} {
		if len(ui.Query("label:"+label)) == 0 {
			t.Errorf("nothing is called %s", label)
		}
	}
	ui.Key("Escape")
	ui.WaitForGone("id:group-form", wait)
	open(ui, "policies", "Health checks", "policy-form")
	inside(t, ui, 360, "policy-test")
	ui.Press("id:policy-test")
	ui.WaitFor("id:test-counts", wait)
	inside(t, ui, 360, "test-counts", "search")
}
