package tokens_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
)

// TestTemplates gives each template's permissions, whichever way Cloudflare writes them, and says which are not there.
func TestTemplates(t *testing.T) {
	c := tokens.NewClient(cftest.Demo().Session())
	known, err := c.Groups(t.Context(), tokens.User)
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range tokens.Templates {
		grants, missing := template.Grants(tokens.User, known)
		if len(grants) == 0 || len(missing) > 0 {
			t.Errorf("%s gives %+v and lacks %q", template, grants, missing)
		}
		for _, g := range grants {
			for _, group := range g.Groups {
				if !slices.Contains(group.Scopes, g.Scope) {
					t.Errorf("%s has %s for %s", template, group.Name, g.Scope)
				}
				if _, level := group.Product(); template == tokens.ReadAll && level != tokens.Read {
					t.Errorf("reading everything takes %s", group.Name)
				}
			}
		}
	}
	workers, _ := tokens.EditWorkers.Grants(tokens.User, known)
	if len(workers) != 3 || len(workers[0].Groups) != 5 || workers[0].Reach != tokens.Chosen || workers[0].IDs != nil {
		t.Errorf("editing Workers gives %+v", workers)
	}
	blog, _ := tokens.WordPress.Grants(tokens.User, known)
	if len(blog) != 2 || blog[0].Reach != tokens.Every || blog[1].Reach != tokens.Every {
		t.Errorf("WordPress gives %+v", blog)
	}
	mine := tokens.Owner{AccountID: cftest.AccountID}
	blog, _ = tokens.WordPress.Grants(mine, known)
	if len(blog) != 2 || !slices.Equal(blog[0].IDs, []string{cftest.AccountID}) || blog[1].Reach != tokens.Within || !slices.Equal(blog[1].IDs, []string{cftest.AccountID}) {
		t.Errorf("WordPress gives an account's token %+v", blog)
	}
	// The dashboard's words for the same groups.
	renamed := []tokens.Group{{ID: "1", Name: "DNS Edit", Scopes: []string{tokens.ScopeZone}}, {ID: "2", Name: "User Memberships Read", Scopes: []string{tokens.ScopeUser}}}
	if grants, missing := tokens.EditDNS.Grants(tokens.User, renamed); len(grants) != 1 || grants[0].Groups[0].ID != "1" || len(missing) != 0 {
		t.Errorf("DNS Edit: %+v, %q", grants, missing)
	}
	if grants, missing := tokens.EditWorkers.Grants(tokens.User, renamed); len(grants) != 1 || grants[0].Groups[0].ID != "2" || len(missing) != 7 || missing[0] != "Workers Scripts Write" {
		t.Errorf("a list of two: %+v, %q", grants, missing)
	}
	if grants, _ := tokens.CreateTokens.Grants(mine, slices.DeleteFunc(slices.Clone(known), func(g tokens.Group) bool { return g.Scopes[0] == tokens.ScopeUser })); len(grants) != 0 {
		t.Errorf("an account's token can create others: %+v", grants)
	}
}

// TestStartFromTemplate fills the form for a website's DNS, asks for the website, and makes the token, on a phone's width.
func TestStartFromTemplate(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{width: 360})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-template", wait)
	if got := app.Find("id:form-template").Props.Label; got != "Template" {
		t.Errorf("the choice is called %q", got)
	}
	app.Press("id:form-template")
	app.WaitFor("id:template-read-all", wait)
	app.Press("id:template-read-all")
	app.WaitFor("label:Remove D1 Read", wait)
	if app.Exists("label:/^Remove .* Edit$/") || app.Find("id:form-name").Text != "Read all resources" {
		t.Fatalf("reading everything fills in more, or the name %q", app.Find("id:form-name").Text)
	}
	app.ScrollIntoView("id:form-template")
	app.Press("id:form-template")
	app.WaitFor("id:template-edit-dns", wait)
	app.Press("id:template-edit-dns")
	app.WaitFor("label:Remove DNS Edit", wait)
	app.WaitForGone("label:Remove D1 Read", wait)
	if app.Find("id:form-name").Text != "Edit zone DNS" || app.Enabled("id:form-save") {
		t.Fatal("a token for no website can be created, or its name is another's")
	}
	app.Clear("id:form-name")
	app.Type("id:form-name", "Renewals")
	app.ScrollIntoView("id:places.account.zone")
	app.Type("id:places.account.zone >> role:combobox", "exam")
	app.WaitFor("text:example.com", wait)
	app.Press("text:example.com")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("id:value-dialog", wait)
	made := named(t, tokens.NewClient(s.Session()), tokens.User, "Renewals")
	if p := made.Policies; len(p) != 1 || len(p[0].Groups) != 1 || p[0].Groups[0].Name != "DNS Write" || len(p[0].Resources) != 1 || p[0].Resources[0].Name != tokens.ScopeZone+"."+cftest.ZoneID {
		t.Fatalf("the policies are %+v", p)
	}
}

// TestTemplateReach starts over with no template after one for every account and zone: a permission chosen by hand then is for the account shown.
func TestTemplateReach(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:add")
	app.WaitFor("id:form-template", wait)
	for _, template := range []string{"id:template-wordpress", "id:template-none"} {
		app.Press("id:form-template")
		app.WaitFor(template, wait)
		app.Press(template)
		app.WaitForGone(template, wait)
	}
	app.Type("id:form-name", "By hand")
	app.Press("id:choose")
	app.WaitFor("label:D1 Read", wait)
	app.Press("label:D1 Read")
	app.Press("id:scope.account.zone")
	app.WaitFor("label:DNS Read", wait)
	app.Press("label:DNS Read")
	app.Press("id:permissions-done")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-save") })
	app.Press("id:form-save")
	app.WaitFor("id:value-dialog", wait)
	made := named(t, tokens.NewClient(s.Session()), tokens.User, "By hand")
	if len(made.Policies) != 2 {
		t.Fatalf("the policies are %+v", made.Policies)
	}
	for _, p := range made.Policies {
		for _, r := range p.Resources {
			if here := tokens.ScopeAccount + "." + cftest.AccountID; r.Name != here && r.In != here {
				t.Errorf("%s reaches %+v", p.Groups[0].Name, p.Resources)
			}
		}
	}
}

// TestTemplateForAccount offers an account's token what it can have, says what it cannot, and takes everything back for no template.
func TestTemplateForAccount(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{locale: "zh-Hans"})
	app.WaitFor("text:DNS automation", wait)
	app.Press("id:tabs >> role:tab >> nth=1")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-template", wait)
	app.Press("id:form-template")
	app.WaitFor("id:template-edit-workers", wait)
	if app.Exists("id:template-create-tokens") {
		t.Error("an account's token can create a user's")
	}
	app.Press("id:template-edit-workers")
	app.WaitFor("id:template-lacks", wait)
	if got := app.Find("id:template-lacks").Text; !strings.HasPrefix(got, "此处不提供：") || !strings.Contains(got, "User Details Read") || !strings.Contains(got, "Memberships Read") {
		t.Errorf("the form says %q", got)
	}
	if got := app.Find("id:form-name").Text; got != "编辑 Cloudflare Workers" {
		t.Errorf("the token is called %q", got)
	}
	app.Press("id:form-template")
	app.WaitFor("id:template-none", wait)
	app.Press("id:template-none")
	app.WaitForGone("id:template-lacks", wait)
	if app.Find("id:form-name").Text != "" || !app.Exists("id:choose") {
		t.Error("something of the template stays")
	}
	app.Press("id:token-form >> role:button >> nth=0")
	app.WaitForGone("id:token-form", wait)
}
