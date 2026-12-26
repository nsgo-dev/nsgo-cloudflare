package pages_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
)

// patched has s keep what PATCH sends a project, and answer it as ever.
func patched(t *testing.T, s *cftest.Server, project any) *map[string]any {
	t.Helper()
	body := &map[string]any{}
	s.Handle("GET /accounts/{account}/pages/projects/{project}", func(*cftest.Request) cftest.Response { return cftest.Result(project) })
	s.Handle("PATCH /accounts/{account}/pages/projects/{project}", func(r *cftest.Request) cftest.Response {
		*body = map[string]any{}
		if err := json.Unmarshal(r.Body, body); err != nil {
			t.Error(err)
		}
		return cftest.Result(project)
	})
	return body
}

func TestClientGit(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	read := func(name string) pages.Project {
		t.Helper()
		p, err := c.Project(ctx, cftest.AccountID, name)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	git := read("acme-docs").Source.Git
	if !git.Production || git.Previews != pages.SomePreviews || !git.Comments || !slices.Equal(git.BranchExcludes, []string{"dependabot/*"}) || !slices.Equal(git.PathIncludes, []string{"docs/*", "package.json"}) {
		t.Fatalf("Git = %+v", git)
	}
	want := pages.GitSettings{Previews: pages.SomePreviews, BranchIncludes: []string{"feat/*"}, BranchExcludes: []string{}, PathIncludes: []string{"*"}, PathExcludes: []string{"*.md"}}
	if err := c.SetGit(ctx, cftest.AccountID, "acme-docs", want); err != nil {
		t.Fatal(err)
	}
	if p := read("acme-docs"); !reflect.DeepEqual(p.Source.Git, want) || p.Source.Owner != "acme-labs" || p.Source.Repo != "acme-docs" || p.Build.Command == "" {
		t.Fatalf("after SetGit the project is %+v of %+v", p, p.Source)
	}
	for _, name := range []string{"acme-docs", "status-page"} {
		if err := c.SetProductionBranch(ctx, cftest.AccountID, name, "release"); err != nil {
			t.Fatal(err)
		}
		if p := read(name); p.ProductionBranch != "release" {
			t.Fatalf("the production branch of %s is %q", name, p.ProductionBranch)
		}
	}
	if git := read("acme-docs").Source.Git; !reflect.DeepEqual(git, want) {
		t.Fatalf("SetProductionBranch changed the rest to %+v", git)
	}
	before := sent(s, "PATCH")
	if err := c.SetGit(ctx, cftest.AccountID, "status-page", want); !errors.Is(err, pages.ErrNoSource) || sent(s, "PATCH") != before {
		t.Fatalf("SetGit of a project of uploads = %v", err)
	}
}

// TestClientGitKeeps sends the source back whole, with fields this package does not know, and keeps the older switch from undoing the newer ones.
func TestClientGitKeeps(t *testing.T) {
	s := cftest.New()
	body := patched(t, s, map[string]any{"name": "a", "production_branch": "main", "source": map[string]any{"type": "gitlab", "config": map[string]any{
		"owner": "o", "owner_id": "1", "repo_id": "2", "repo_name": "r", "production_branch": "main", "deployments_enabled": false, "production_deployments_enabled": true, "preview_deployment_setting": "all", "path_includes": nil, "path_excludes": []string{"*.md"}, "later": "x"}}})
	c, ctx := pages.NewClient(s.Session()), t.Context()
	p, err := c.Project(ctx, cftest.AccountID, "a")
	if err != nil || p.Source.Git.Production || p.Source.Git.Previews != pages.NoPreviews {
		t.Fatalf("a source that deploys nothing reads as %+v, %v", p.Source, err)
	}
	source := func() (typ any, config map[string]any) {
		t.Helper()
		if len(*body) == 0 {
			t.Fatal("nothing was sent")
		}
		source := (*body)["source"].(map[string]any)
		return source["type"], source["config"].(map[string]any)
	}
	for _, git := range []pages.GitSettings{{Previews: pages.NoPreviews}, {Production: true, Previews: pages.NoPreviews}, {Previews: pages.AllPreviews}} {
		if err := c.SetGit(ctx, cftest.AccountID, "a", git); err != nil {
			t.Fatal(err)
		}
		typ, config := source()
		if len(*body) != 1 || typ != "gitlab" || config["owner_id"] != "1" || config["repo_id"] != "2" || config["later"] != "x" || config["production_branch"] != "main" {
			t.Fatalf("SetGit sent %v", *body)
		}
		if on := git.Production || git.Previews != pages.NoPreviews; config["deployments_enabled"] != on || config["production_deployments_enabled"] != git.Production {
			t.Fatalf("SetGit(%+v) sent %v", git, config)
		}
		if list, ok := config["path_excludes"].([]any); !ok || len(list) != 0 {
			t.Fatalf("no rules are sent as %v", config["path_excludes"])
		}
		if list, ok := config["path_includes"]; ok {
			t.Fatalf("paths that were never set are sent as %v", list)
		}
	}
	if err := c.SetProductionBranch(ctx, cftest.AccountID, "a", "trunk"); err != nil {
		t.Fatal(err)
	}
	if _, config := source(); (*body)["production_branch"] != "trunk" || config["production_branch"] != "trunk" || config["owner_id"] != "1" || config["deployments_enabled"] != false {
		t.Fatalf("SetProductionBranch sent %v", *body)
	}
}

func TestGitSettings(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", wait)
	app.Press("text:Settings")
	app.WaitFor("id:preview-pushes >> text:All branches except dependabot/*", wait)
	app.WaitFor("label:Watched paths, docs/*, package.json except *.test.ts", wait)
	app.Press("id:preview-pushes")
	app.WaitFor("id:git-form", wait)
	if app.Enabled("id:git-form-submit") {
		t.Fatal("settings that did not change can be saved")
	}
	app.Press("id:git-production")
	app.Clear("id:git-branches")
	app.Type("id:git-branches", "feat/*/ui\nfix/*")
	if app.Enabled("id:git-form-submit") || !app.Exists("text:* works only at the start or the end of a line.") {
		t.Fatal("a rule that never matches can be saved")
	}
	app.Clear("id:git-branches")
	app.Type("id:git-branches", " feat/* \n\nfix/*\n")
	app.Clear("id:git-paths")
	// Closing it now would lose what was typed.
	app.Press("id:git-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-cancel")
	app.Press("id:git-form-submit")
	app.WaitForGone("id:git-form", wait)
	app.WaitFor("label:Production deployments, Off", wait)
	p, err := pages.NewClient(s.Session()).Project(t.Context(), cftest.AccountID, "acme-docs")
	if err != nil {
		t.Fatal(err)
	}
	want := pages.GitSettings{Previews: pages.SomePreviews, BranchIncludes: []string{"feat/*", "fix/*"}, BranchExcludes: []string{"dependabot/*"}, PathIncludes: []string{"*"}, PathExcludes: []string{"*.test.ts"}, Comments: true}
	if !reflect.DeepEqual(p.Source.Git, want) {
		t.Fatalf("Git = %+v", p.Source.Git)
	}
	app.WaitFor("label:Watched paths, All paths except *.test.ts", wait)

	app.Press("id:pr-comments")
	app.WaitFor("id:git-form", wait)
	app.Press("id:git-previews")
	app.Press("id:previews-none")
	if app.Exists("id:git-branches") {
		t.Fatal("no previews still ask for branches")
	}
	app.Press("id:git-form-submit")
	app.WaitFor("label:Preview deployments, Off", wait)
}

// TestGitFirstRules has some branches deployed for the first time, all of them when none is named: an empty list would deploy none.
func TestGitFirstRules(t *testing.T) {
	s := cftest.Demo()
	body := patched(t, s, map[string]any{"name": "acme-docs", "production_branch": "main", "source": map[string]any{"type": "github", "config": map[string]any{
		"owner": "o", "repo_name": "r", "production_branch": "main", "production_deployments_enabled": true, "preview_deployment_setting": "all", "preview_branch_includes": []string{}, "preview_branch_excludes": []string{}, "path_includes": []string{}}}})
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", wait)
	app.Press("text:Settings")
	app.WaitFor("id:preview-pushes", wait)
	app.Press("id:preview-pushes")
	app.WaitFor("id:git-form", wait)
	if app.Enabled("id:git-form-submit") {
		t.Fatal("lists that are empty count as changed")
	}
	app.Press("id:git-previews")
	app.Press("id:previews-custom")
	app.WaitFor("id:git-no-branches", wait)
	app.Type("id:git-no-branches", "dependabot/*")
	app.Press("id:git-form-submit")
	app.WaitForGone("id:git-form", wait)
	config := (*body)["source"].(map[string]any)["config"].(map[string]any)
	if !reflect.DeepEqual(config["preview_branch_includes"], []any{"*"}) || !reflect.DeepEqual(config["preview_branch_excludes"], []any{"dependabot/*"}) || !reflect.DeepEqual(config["path_includes"], []any{}) {
		t.Fatalf("the rules are sent as %v", config)
	}
}

func TestProductionBranch(t *testing.T) {
	s := cftest.Demo()
	// A project of uploads has a production branch and nothing else of Git.
	app := start(t, s, 900, "status-page")
	app.WaitFor("id:tabs", wait)
	app.Press("text:Settings")
	app.WaitFor("label:Production branch, main", wait)
	if app.Exists("id:watched-paths") {
		t.Fatal("a project of uploads watches paths")
	}
	app.Press("id:production-branch")
	app.WaitFor("id:branch-form", wait)
	if app.Enabled("id:branch-form-submit") {
		t.Fatal("the branch it is can be saved")
	}
	app.Clear("id:branch-name")
	app.Type("id:branch-name", " release ")
	refuse := true
	s.Handle("PATCH /accounts/{account}/pages/projects/{project}", func(r *cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{})
	})
	app.Press("id:branch-form-submit")
	app.WaitFor("id:branch-form-error", wait)
	refuse = false
	app.Press("id:branch-form-submit")
	app.WaitForGone("id:branch-form", wait)
}

// within fails for each of ids that runs out of a window of width.
func within(t *testing.T, app *nsgotest.App, width core.Points, ids ...string) {
	t.Helper()
	for _, id := range ids {
		app.WaitFor(id, wait)
		if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
			t.Errorf("%s runs out of the window: %+v", id, b)
		}
	}
}

func TestGitPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360, "acme-docs")
	app.WaitFor("id:tabs", wait)
	app.ScrollIntoView("id:tab-settings")
	app.Press("id:tab-settings")
	app.WaitFor("id:watched-paths", wait)
	inside := func(ids ...string) { t.Helper(); within(t, app, 360, ids...) }
	inside("id:production-branch", "id:preview-pushes", "id:watched-paths", "id:pr-comments")
	app.Press("id:watched-paths")
	inside("id:git-form-submit", "id:git-paths", "id:git-previews", "id:git-production")
	app.ScrollIntoView("id:git-comments")
	inside("id:git-comments")
	if app.Find("id:git-comments").Props.Label != "Comment on pull requests" {
		t.Error("the switch has no name")
	}
}
