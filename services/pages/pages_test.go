package pages_test

import (
	"encoding/json"
	"errors"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

// start shows the demo's projects, and project over them when it is not empty, in a window of width points.
func start(t *testing.T, s *cftest.Server, width core.Points, project string, env ...core.Environment) *nsgotest.App {
	t.Helper()
	e := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	if len(env) > 0 {
		e = env[0]
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return pages.View{Session: s.Session(), AccountID: cftest.AccountID, Item: project}
	}, nsgotest.Size(width, 760), nsgotest.Environment(e))
}

// row selects the row of the demo's i-th deployment of acme-docs, newest first.
func row(t *testing.T, s *cftest.Server, i int) string {
	t.Helper()
	got, err := pages.NewClient(s.Session()).Deployments(t.Context(), cftest.AccountID, "acme-docs", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	return "id:deployment-" + got.Deployments[i].ID
}

func sent(s *cftest.Server, prefix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

const docs = "/accounts/" + cftest.AccountID + "/pages/projects/acme-docs"

func TestClientProjects(t *testing.T) {
	s := cftest.Demo()
	c := pages.NewClient(s.Session())
	list, err := c.Projects(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 4 || list[0].Name != "acme-docs" {
		t.Fatalf("Projects = %+v, %v", list, err)
	}
	p := list[0]
	if p.Source == nil || p.Source.Owner != "acme-labs" || p.CustomDomain() != "docs.example.com" || p.Live == nil || p.Latest == nil || p.Live.State != pages.Deployed {
		t.Fatalf("acme-docs = %+v", p)
	}
	if upload := list[3]; upload.Source != nil || upload.CustomDomain() != "" {
		t.Fatalf("status-page = %+v", upload)
	}
	if fresh := list[2]; fresh.Latest != nil || fresh.Live != nil {
		t.Fatalf("launch-party = %+v", fresh)
	}
	if err := c.DeleteProject(t.Context(), cftest.AccountID, "status-page"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Project(t.Context(), cftest.AccountID, "status-page"); err == nil {
		t.Fatal("a deleted project is still there")
	}
}

// TestClientProjectPages reads past the ten projects Cloudflare lists at once.
func TestClientProjectPages(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/pages/projects", func(r *cftest.Request) cftest.Response {
		all := make([]map[string]any, 20)
		for i := range all {
			all[i] = map[string]any{"name": string(rune('a' + i))}
		}
		return cftest.Page(r, all)
	})
	if list, err := pages.NewClient(s.Session()).Projects(t.Context(), cftest.AccountID); err != nil || len(list) != 20 {
		t.Fatalf("Projects = %d, %v", len(list), err)
	}
}

// TestClientProjectsRepeat ends where every page is the same one.
func TestClientProjectsRepeat(t *testing.T) {
	s, asked := cftest.New(), 0
	s.Handle("GET /accounts/{account}/pages/projects", func(*cftest.Request) cftest.Response {
		if asked++; asked > 20 {
			return cftest.Refuse(http.StatusBadRequest, 10000, "asked for ever")
		}
		all := make([]map[string]any, 10)
		for i := range all {
			all[i] = map[string]any{"name": string(rune('a' + i))}
		}
		return cftest.Result(all)
	})
	if list, err := pages.NewClient(s.Session()).Projects(t.Context(), cftest.AccountID); err != nil || len(list) != 10 {
		t.Fatalf("Projects = %d, %v after %d requests", len(list), err, asked)
	}
}

// TestClientVariables sends only the variable that changes, so no secret is replaced by the nothing it reads as.
func TestClientVariables(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	p, err := c.Project(ctx, cftest.AccountID, "acme-storefront")
	if err != nil || !p.Configs[pages.Production].FromFile || p.Configs[pages.Preview].FromFile {
		t.Fatalf("Project = %+v, %v", p, err)
	}
	var body struct {
		Configs map[string]struct {
			Variables map[string]any `json:"env_vars"`
			Hash      string         `json:"wrangler_config_hash"`
		} `json:"deployment_configs"`
	}
	s.Handle("PATCH /accounts/{account}/pages/projects/{project}", func(r *cftest.Request) cftest.Response {
		clear(body.Configs)
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Error(err)
		}
		return cftest.Result(map[string]any{})
	})
	if err := c.SetVariable(ctx, cftest.AccountID, "acme-storefront", pages.Production, pages.Variable{Name: "PAYMENTS_KEY", Value: "new", Secret: true}); err != nil {
		t.Fatal(err)
	}
	production := body.Configs["production"]
	if len(body.Configs) != 1 || len(production.Variables) != 1 || production.Hash != "5f0c1d7be2a94c36" || production.Variables["PAYMENTS_KEY"].(map[string]any)["type"] != "secret_text" {
		t.Fatalf("SetVariable sent %+v", body)
	}
	if err := c.DeleteVariable(ctx, cftest.AccountID, "acme-docs", pages.Preview, "NODE_VERSION"); err != nil {
		t.Fatal(err)
	}
	if v, ok := body.Configs["preview"].Variables["NODE_VERSION"]; !ok || v != nil {
		t.Fatalf("DeleteVariable sent %+v", body)
	}
	before := sent(s, "PATCH")
	if err := c.AddVariable(ctx, cftest.AccountID, "acme-docs", pages.Production, pages.Variable{Name: "SEARCH_API_KEY", Value: "x"}); !errors.Is(err, pages.ErrVariableExists) {
		t.Fatalf("AddVariable over a secret = %v", err)
	}
	if err := c.SetVariable(ctx, cftest.AccountID, "acme-docs", pages.Production, pages.Variable{Name: "SEARCH_API_KEY", Secret: true}); !errors.Is(err, pages.ErrEmptySecret) {
		t.Fatalf("SetVariable of an empty secret = %v", err)
	}
	if sent(s, "PATCH") != before {
		t.Fatal("a refused change was sent")
	}
}

// TestClientSecret keeps no value of a secret, even if Cloudflare answered something for it.
func TestClientSecret(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/pages/projects/{project}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"name": "a", "deployment_configs": map[string]any{"preview": map[string]any{"env_vars": map[string]any{"KEY": map[string]any{"type": "secret_text", "value": "********"}}}}})
	})
	p, err := pages.NewClient(s.Session()).Project(t.Context(), cftest.AccountID, "a")
	if err != nil || len(p.Configs[pages.Preview].Variables) != 1 || p.Configs[pages.Preview].Variables[0] != (pages.Variable{Name: "KEY", Secret: true}) {
		t.Fatalf("Project = %+v, %v", p, err)
	}
}

// TestClientBuild sends back what the build config holds beside the settings.
func TestClientBuild(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	want := pages.BuildSettings{Command: "make site", Output: "public", Root: "docs"}
	if err := c.SetBuild(ctx, cftest.AccountID, "acme-docs", want); err != nil {
		t.Fatal(err)
	}
	if p, err := c.Project(ctx, cftest.AccountID, "acme-docs"); err != nil || p.Build != want {
		t.Fatalf("Build = %+v, %v", p.Build, err)
	}
	var raw struct {
		Build map[string]any `json:"build_config"`
	}
	if err := s.Session().JSON(ctx, "GET", strings.TrimPrefix(docs, "/"), nil, nil, &raw); err != nil || raw.Build["web_analytics_token"] != "demo-analytics-token" {
		t.Fatalf("the analytics token is gone: %+v, %v", raw.Build, err)
	}
}

func TestClientDeployments(t *testing.T) {
	c, ctx := pages.NewClient(cftest.Demo().Session()), t.Context()
	first, err := c.Deployments(ctx, cftest.AccountID, "acme-docs", "", 1)
	if err != nil || len(first.Deployments) != 25 || !first.More {
		t.Fatalf("Deployments = %d, %v, %v", len(first.Deployments), first.More, err)
	}
	second, err := c.Deployments(ctx, cftest.AccountID, "acme-docs", "", 2)
	if err != nil || len(second.Deployments) != 16 || second.More {
		t.Fatalf("page 2 = %d, %v, %v", len(second.Deployments), second.More, err)
	}
	previews, err := c.Deployments(ctx, cftest.AccountID, "acme-docs", pages.Preview, 1)
	if err != nil || slices.ContainsFunc(previews.Deployments, func(d pages.Deployment) bool { return d.Environment != pages.Preview }) {
		t.Fatalf("previews = %+v, %v", previews, err)
	}
	if err := c.DeleteDeployment(ctx, cftest.AccountID, "acme-docs", previews.Deployments[0].ID, true); err != nil {
		t.Fatal(err)
	}
	d, err := c.Deploy(ctx, cftest.AccountID, "acme-docs", "webhooks")
	if err != nil || d.Environment != pages.Preview || d.Branch != "webhooks" || d.State != pages.Queued {
		t.Fatalf("Deploy = %+v, %v", d, err)
	}
	early, err := c.Log(ctx, cftest.AccountID, "acme-docs", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if d, err = c.Deployment(ctx, cftest.AccountID, "acme-docs", d.ID); err != nil {
			t.Fatal(err)
		}
	}
	if d.State != pages.Deployed || len(d.Stages) != 5 {
		t.Fatalf("Deployment = %+v", d)
	}
	if log, err := c.Log(ctx, cftest.AccountID, "acme-docs", d.ID); err != nil || len(log.Lines) <= len(early.Lines) || log.Total != len(log.Lines) || log.Lines[0].Time.IsZero() {
		t.Fatalf("Log = %+v, %v", log, err)
	}
	if again, err := c.Retry(ctx, cftest.AccountID, "acme-docs", d.ID); err != nil || again.ID == d.ID || again.Branch != "webhooks" {
		t.Fatalf("Retry = %+v, %v", again, err)
	}
	old := first.Deployments[3]
	if err := c.Rollback(ctx, cftest.AccountID, "acme-docs", old.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := c.Project(ctx, cftest.AccountID, "acme-docs"); err != nil || p.Live == nil || p.Live.ID != old.ID {
		t.Fatalf("Live after Rollback = %+v, %v", p.Live, err)
	}
}

// TestLostAnswer sends once what would start another build, and takes a deletion whose answer was lost for done when the next one finds nothing.
func TestLostAnswer(t *testing.T) {
	s, ctx := cftest.Demo(), t.Context()
	c := pages.NewClient(s.Session())
	const at = " /accounts/{account}/pages/projects/{project}"
	lost := cftest.Refuse(http.StatusBadGateway, 0, "Bad gateway")
	for pattern, call := range map[string]func() error{
		"POST" + at + "/deployments":                       func() error { _, err := c.Deploy(ctx, cftest.AccountID, "acme-docs", ""); return err },
		"POST" + at + "/deployments/{deployment}/retry":    func() error { _, err := c.Retry(ctx, cftest.AccountID, "acme-docs", "x"); return err },
		"POST" + at + "/deployments/{deployment}/rollback": func() error { return c.Rollback(ctx, cftest.AccountID, "acme-docs", "x") },
	} {
		n := 0
		s.Handle(pattern, func(*cftest.Request) cftest.Response { n++; return lost })
		if err := call(); err == nil || n != 1 {
			t.Errorf("%s was sent %d times: %v", pattern, n, err)
		}
	}
	for pattern, call := range map[string]func() error{
		"DELETE" + at: func() error { return c.DeleteProject(ctx, cftest.AccountID, "acme-docs") },
		"DELETE" + at + "/deployments/{deployment}": func() error { return c.DeleteDeployment(ctx, cftest.AccountID, "acme-docs", "x", false) },
	} {
		n := 0
		s.Handle(pattern, func(*cftest.Request) cftest.Response {
			if n++; n == 1 {
				return lost
			}
			return cftest.Refuse(http.StatusNotFound, 8000007, "not found")
		})
		if err := call(); err != nil || n != 2 {
			t.Errorf("%s was sent %d times: %v", pattern, n, err)
		}
	}
}

// TestState reads a deployment's state off its latest stage.
func TestState(t *testing.T) {
	for _, c := range []struct {
		stage, status string
		skipped       bool
		want          pages.State
	}{
		{"queued", "active", false, pages.Queued}, {"queued", "idle", false, pages.Queued}, {"build", "success", false, pages.Building}, {"build", "active", false, pages.Building},
		{"deploy", "idle", false, pages.Building}, {"deploy", "success", false, pages.Deployed}, {"clone_repo", "failure", false, pages.Failed}, {"build", "canceled", false, pages.Canceled}, {"queued", "idle", true, pages.Skipped},
	} {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/pages/projects/{project}/deployments/{deployment}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"id": "x", "is_skipped": c.skipped, "latest_stage": map[string]any{"name": c.stage, "status": c.status, "started_on": nil, "ended_on": nil}})
		})
		if d, err := pages.NewClient(s.Session()).Deployment(t.Context(), cftest.AccountID, "p", "x"); err != nil || d.State != c.want {
			t.Errorf("%s %s = %q, %v; want %q", c.stage, c.status, d.State, err, c.want)
		}
	}
}

func TestClientDomains(t *testing.T) {
	c, ctx := pages.NewClient(cftest.Demo().Session()), t.Context()
	list, err := c.Domains(ctx, cftest.AccountID, "acme-docs")
	if err != nil || len(list) != 2 || list[1].Problem == "" || list[1].TXTValue == "" || list[1].Created.IsZero() {
		t.Fatalf("Domains = %+v, %v", list, err)
	}
	if d, err := c.RetryDomain(ctx, cftest.AccountID, "acme-docs", list[1].Name); err != nil || d.Status != "active" {
		t.Fatalf("RetryDomain = %+v, %v", d, err)
	}
	if d, err := c.AddDomain(ctx, cftest.AccountID, "acme-docs", "new.example.com"); err != nil || d.Name != "new.example.com" {
		t.Fatalf("AddDomain = %+v, %v", d, err)
	}
	if err := c.DeleteDomain(ctx, cftest.AccountID, "acme-docs", "new.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteDomain(ctx, cftest.AccountID, "acme-docs", "new.example.com"); err != nil {
		t.Fatalf("DeleteDomain of what is gone = %v", err)
	}
	if list, err = c.Domains(ctx, cftest.AccountID, "acme-docs"); err != nil || len(list) != 2 {
		t.Fatalf("Domains after DeleteDomain = %+v, %v", list, err)
	}
}

func TestSearchAndOpen(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "")
	app.WaitFor("id:project-acme-storefront", 5*time.Second)
	app.Type("id:search", "shop.example")
	app.WaitForGone("id:project-acme-docs", 5*time.Second)
	app.Press("id:project-acme-storefront")
	app.WaitFor("text:Show delivery dates at checkout", 5*time.Second)
}

// TestDeploy starts a build and follows it to its end, when the page stops asking.
func TestDeploy(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:deploy", 5*time.Second)
	app.Press("id:deploy")
	app.Press("id:deploy-form-submit")
	app.WaitFor("id:deployment-page", 5*time.Second)
	app.WaitFor("id:stage-clone_repo-active", 10*time.Second)
	app.WaitFor("id:stage-deploy-success", 30*time.Second)
	app.WaitFor("text:Live", 2*time.Second)
	// The list behind the page is loaded once more, page by page, as the build ends. Advance takes no real time, which its requests and answers need.
	minute := func() (asked []string) {
		before := len(s.Requests())
		for range 4 {
			app.Advance(15 * time.Second)
			time.Sleep(50 * time.Millisecond)
		}
		return s.Requests()[before:]
	}
	asked := minute()
	for i := 0; i < 5 && len(asked) > 0; i++ {
		asked = minute()
	}
	if len(asked) > 0 {
		t.Fatalf("a finished build is still asked for: %v", asked)
	}
}

// TestLeave stops following a build whose page was closed.
func TestLeave(t *testing.T) {
	s := cftest.Demo()
	// This build never ends.
	s.Handle("GET /accounts/{account}/pages/projects/{project}/deployments/{deployment}", func(r *cftest.Request) cftest.Response {
		stage := map[string]any{"name": "build", "status": "active", "started_on": nil, "ended_on": nil}
		return cftest.Result(map[string]any{"id": r.PathValue("deployment"), "short_id": "abcdef01", "latest_stage": stage, "stages": []any{stage}})
	})
	newest := row(t, s, 0)
	app := start(t, s, 900, "acme-docs")
	app.WaitFor(newest, 5*time.Second)
	app.Press(newest)
	app.WaitFor("id:stage-build-active", 5*time.Second)
	for n := range 6 {
		app.WaitUntil(5*time.Second, func() bool { return sent(s, "GET "+docs+"/deployments/") > n })
		app.Advance(3 * time.Second)
	}
	app.Press("label:Back")
	app.WaitForGone("id:deployment-page", 5*time.Second)
	before := len(s.Requests())
	app.Advance(time.Minute)
	if after := len(s.Requests()); after != before {
		t.Fatalf("a closed page still asks: %v", s.Requests()[before:])
	}
}

func TestRollbackRetryDelete(t *testing.T) {
	s := cftest.Demo()
	newest, preview, older, failed := row(t, s, 0), row(t, s, 1), row(t, s, 3), row(t, s, 4)
	app := start(t, s, 900, "acme-docs")
	app.WaitFor(older, 5*time.Second)
	// The live one can be neither deleted nor rolled back to.
	app.Press(newest)
	app.WaitFor("text:Live", 5*time.Second)
	app.Press("label:More")
	if app.Exists("id:rollback") || app.Exists("id:delete-deployment") || !app.Exists("id:retry-deployment") {
		t.Fatal("the live deployment offers what Cloudflare refuses")
	}
	app.Key("escape")
	app.Press("label:Back")

	app.Press(older)
	app.WaitFor("id:stage-deploy-success", 5*time.Second)
	app.Press("label:More")
	app.Press("id:rollback")
	app.Press("id:confirm-action")
	app.WaitFor("text:Live", 5*time.Second)
	if sent(s, "POST "+docs+"/deployments/") != 1 {
		t.Fatalf("requests: %v", s.Requests())
	}
	app.Press("label:Back")

	app.Press(preview)
	app.WaitFor("id:message", 5*time.Second)
	app.Press("label:More")
	if app.Exists("id:rollback") {
		t.Fatal("a preview can be rolled back to")
	}
	app.Press("id:delete-deployment")
	app.WaitFor("text:/stop working/", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:deployment-page", 5*time.Second)
	if !slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, "DELETE ") && strings.HasSuffix(r, "?force=true") }) {
		t.Fatalf("an aliased preview is not deleted with force: %v", s.Requests())
	}

	app.Press(failed)
	app.WaitFor("text:/Failed: build command exited/", 5*time.Second)
	app.Press("label:More")
	app.Press("id:retry-deployment")
	app.WaitFor("text:/Queued|Building/", 5*time.Second)
}

func TestLoadMore(t *testing.T) {
	s := cftest.Demo()
	fail := true
	s.Handle("GET /accounts/{account}/pages/projects/{project}/deployments", func(r *cftest.Request) cftest.Response {
		page := r.URL.Query().Get("page")
		if page == "2" && fail {
			return cftest.Refuse(http.StatusInternalServerError, 8000000, "An unknown error occurred.")
		}
		list := []map[string]any{}
		for i := range 30 {
			id := page + "-" + string(rune('A'+i))
			list = append(list, map[string]any{"id": id, "short_id": id, "environment": "production", "created_on": time.Now().Add(-time.Duration(i) * time.Hour), "latest_stage": map[string]any{"name": "deploy", "status": "success"}})
		}
		if page == "1" {
			return cftest.Result(list[:25])
		}
		return cftest.Result(list[25:])
	})
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:deployment-1-A", 5*time.Second)
	app.Scroll("id:deployment", 5000)
	app.WaitFor("id:trouble", 10*time.Second)
	fail = false
	app.Press("id:try-again")
	app.WaitForGone("id:trouble", 10*time.Second)
	// The list has nowhere to scroll until the next page is in it.
	app.WaitFor("id:deployment-2-Z", 10*time.Second)
	app.Scroll("id:deployment", 5000)
	app.WaitFor("id:deployment-2-^", 5*time.Second)
}

func TestDomains(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Domains")
	app.WaitFor("id:domain-handbook.example.net", 5*time.Second)
	app.Press("id:domain-handbook.example.net")
	app.WaitFor("text:CNAME record not set.", 5*time.Second)
	app.Press("id:domain-retry")
	app.WaitForGone("text:CNAME record not set.", 5*time.Second)
	app.Press("id:domain-info-close")
	app.Press("id:add-domain")
	if app.Enabled("id:domain-form-submit") {
		t.Fatal("a domain without a name can be added")
	}
	app.Type("id:domain-name", "https://Help.example.com./")
	app.Press("id:domain-form-submit")
	app.WaitFor("id:domain-info >> text:acme-docs.pages.dev", 5*time.Second)
	app.Press("id:domain-delete")
	app.WaitFor("id:confirm-action >> text:Remove", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "DELETE "+docs+"/domains/help.example.com") == 1 })
	app.WaitForGone("id:domain-help.example.com", 5*time.Second)
}

func TestVariables(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Variables")
	app.Press("id:variable-SEARCH_API_KEY")
	if app.Enabled("id:variable-form-submit") {
		t.Fatal("a secret can be replaced by nothing")
	}
	app.Press("id:variable-form-cancel")
	app.Press("id:variable-PUBLIC_API_URL")
	app.Clear("id:variable-value")
	app.Type("id:variable-value", "https://api.example.com/v3")
	app.Press("id:variable-form-submit")
	app.WaitFor("text:https://api.example.com/v3", 5*time.Second)

	app.Press("id:add-variable")
	app.Type("id:variable-name", "NODE_VERSION")
	app.Type("id:variable-value", "26")
	app.Press("id:variable-form-submit")
	app.WaitFor("text:NODE_VERSION exists already.", 5*time.Second)
	app.Clear("id:variable-name")
	app.Type("id:variable-name", "SIGNING_KEY")
	app.Press("id:variable-secret")
	app.Press("id:variable-form-submit")
	app.WaitFor("id:variable-SIGNING_KEY >> text:Encrypted", 5*time.Second)

	app.Press("id:variable-SIGNING_KEY")
	app.Press("id:variable-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("id:variable-SIGNING_KEY", 5*time.Second)
	app.Press("id:variable-environment >> text:Preview")
	app.WaitFor("text:https://staging.example.com/v2", 5*time.Second)
}

// TestLanguageWhileTyping keeps the value that was typed when the system's language changes, and speaks the new one once the dialog is closed.
func TestLanguageWhileTyping(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	app := start(t, cftest.Demo(), 900, "acme-docs")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Variables")
	app.Press("id:variable-SEARCH_API_KEY")
	app.Type("id:variable-value", "hush-hush")
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"})
	if app.Find("id:variable-value").Text != "hush-hush" {
		t.Fatal("the value went with the language")
	}
	app.Press("id:variable-form-submit")
	app.WaitForGone("id:variable-form", 5*time.Second)
	app.WaitFor("label:刷新", 5*time.Second)
}

// TestLanguageOnTabs does the same in the tabs whose dialogs live no longer than they do.
func TestLanguageOnTabs(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	for field, steps := range map[string][]string{
		"build-command": {"id:tab-settings", "id:command"},
		"binding-name":  {"id:tab-functions", "id:add-binding"},
		"domain-name":   {"id:tab-domains", "id:add-domain"},
	} {
		app := start(t, cftest.Demo(), 900, "acme-docs")
		app.WaitFor("id:tabs", 5*time.Second)
		for _, step := range steps {
			app.WaitFor(step, 5*time.Second)
			app.Press(step)
		}
		app.WaitFor("id:"+field, 5*time.Second)
		app.Clear("id:" + field)
		app.Type("id:"+field, "half a word")
		app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"})
		if !app.Exists("id:"+field) || app.Find("id:"+field).Text != "half a word" {
			t.Errorf("%s lost what was typed", field)
		}
	}
}

// TestVariableLineBreaks changes a line of a value without changing how the others end.
func TestVariableLineBreaks(t *testing.T) {
	s := cftest.Demo()
	c := pages.NewClient(s.Session())
	if err := c.SetVariable(t.Context(), cftest.AccountID, "acme-docs", pages.Production, pages.Variable{Name: "HOSTS", Value: "one\r\ntwo\r\nthree"}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Variables")
	app.WaitFor("id:variable-HOSTS", 5*time.Second)
	app.Press("id:variable-HOSTS")
	app.WaitFor("id:variable-form", 5*time.Second)
	app.Clear("id:variable-value")
	// The systems' text fields hand back plain line breaks.
	app.Type("id:variable-value", "one\ntwo\nfour")
	app.Press("id:variable-form-submit")
	app.WaitForGone("id:variable-form", 5*time.Second)
	p, err := c.Project(t.Context(), cftest.AccountID, "acme-docs")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range p.Configs[pages.Production].Variables {
		if v.Name == "HOSTS" && v.Value != "one\r\ntwo\r\nfour" {
			t.Errorf("the value is now %q", v.Value)
		}
	}
}

// TestWranglerFile leaves the variables of a Wrangler file to it, and only takes secrets.
func TestWranglerFile(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "acme-storefront")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Variables")
	app.Press("id:variable-PUBLIC_CURRENCY")
	app.WaitFor("id:variable-info", 5*time.Second)
	app.Press("id:variable-info-close")
	app.Press("id:add-variable")
	app.WaitFor("id:variable-form", 5*time.Second)
	if app.Exists("id:variable-secret") {
		t.Fatal("a plain variable can be added beside a Wrangler file")
	}
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "acme-docs")
	app.WaitFor("id:tabs", 5*time.Second)
	app.Press("text:Settings")
	app.Press("id:command")
	app.Clear("id:build-command")
	app.Type("id:build-command", "make site")
	app.Press("id:build-form-submit")
	app.WaitFor("text:make site", 5*time.Second)
	app.Press("id:clear-cache")
	app.WaitFor("text:Build cache cleared", 5*time.Second)

	app.Press("id:delete-project")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a project is deleted without its name")
	}
	app.Type("id:confirm-name", "acme-docs")
	app.Press("id:confirm-action")
	app.WaitForGone("id:project-acme-docs", 5*time.Second)
	app.WaitFor("id:project-acme-storefront", 5*time.Second)
}

// TestUpload offers no build of a project that takes uploads.
func TestUpload(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "status-page")
	app.WaitFor("id:deployment >> text:Direct upload", 5*time.Second)
	if app.Exists("id:deploy") {
		t.Fatal("a project of uploads can be deployed")
	}
	app.Press("id:deployment >> text:Direct upload")
	app.WaitFor("id:no-log", 5*time.Second)
	app.Press("id:visit")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], ".status-page.pages.dev") {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
}

func TestFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/pages/projects", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900, "")
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /accounts/{account}/pages/projects", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

func TestPhone(t *testing.T) {
	s := cftest.Demo()
	older := row(t, s, 3)
	app := start(t, s, 390, "acme-docs")
	app.WaitFor(older, 5*time.Second)
	app.Press(older)
	app.WaitFor("id:stage-deploy-success", 5*time.Second)
	for _, id := range []string{"id:message", "id:stages", "id:copy-log"} {
		app.WaitFor(id, 5*time.Second)
		if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 390 {
			t.Fatalf("%s runs out of the window: %+v", id, b)
		}
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	s := cftest.Demo()
	older := row(t, s, 3)
	app := start(t, s, 900, "")
	app.WaitFor("id:project-acme-docs", 5*time.Second)
	app.Screenshot("projects")
	app.Press("id:project-acme-docs")
	app.WaitFor(older, 5*time.Second)
	app.Screenshot("deployments")
	app.Press(older)
	app.WaitFor("id:stage-deploy-success", 5*time.Second)
	app.Screenshot("deployment")
	app.ScrollIntoView("id:live-log-row")
	app.Press("id:live-log-row")
	app.WaitFor("text:POST /api/feedback", 5*time.Second)
	app.Screenshot("live-log")
	app.Press("text:POST /api/feedback")
	app.WaitFor("id:run-info", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("run")
	app.Press("id:run-info-close")
	app.WaitForGone("id:run-info", 5*time.Second)
	app.Press("id:live-page >> label:Back")
	app.WaitForGone("id:live-page", 5*time.Second)
	app.Press("label:Back")
	app.Press("text:Domains")
	app.WaitFor("id:domain-handbook.example.net", 5*time.Second)
	app.Screenshot("domains")
	app.Press("id:domain-handbook.example.net")
	app.Advance(time.Second)
	app.Screenshot("domain")
	app.Press("id:domain-info-close")
	app.Press("text:Variables")
	app.WaitFor("id:variable-NODE_VERSION", 5*time.Second)
	app.Screenshot("variables")
	app.Press("id:variable-PUBLIC_API_URL")
	app.Advance(time.Second)
	app.Screenshot("variable")
	app.Press("id:variable-form-cancel")
	app.Press("id:add-variable")
	app.Advance(time.Second)
	app.Screenshot("add-variable")
	app.Press("id:variable-form-cancel")
	app.Press("id:deploy")
	app.Advance(time.Second)
	app.Screenshot("deploy")
	app.Press("id:deploy-form-cancel")
	app.Press("text:Settings")
	app.WaitFor("id:delete-project", 5*time.Second)
	app.Screenshot("settings")
	app.Press("id:command")
	app.Advance(time.Second)
	app.Screenshot("build")
	app.Press("id:build-form-cancel")
	app.Press("id:watched-paths")
	app.Advance(time.Second)
	app.Screenshot("git")
	app.Press("id:git-form-cancel")
	app.Press("id:production-branch")
	app.Advance(time.Second)
	app.Screenshot("branch")
	app.Press("id:branch-form-cancel")
	app.Press("id:delete-project")
	app.Advance(time.Second)
	app.Screenshot("delete")
}

func TestLookPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390, "")
	app.WaitFor("id:project-acme-docs", 5*time.Second)
	app.Screenshot("phone-projects")
	app.Press("id:project-acme-storefront")
	app.WaitFor("text:Show delivery dates at checkout", 5*time.Second)
	app.Screenshot("phone-deployments")
	app.Press("text:Show delivery dates at checkout")
	app.WaitFor("id:stage-build-failure", 5*time.Second)
	app.Screenshot("phone-deployment")
	app.Press("label:Back")
	app.Press("text:Load product images lazily")
	app.WaitFor("id:stage-deploy-success", 5*time.Second)
	app.ScrollIntoView("id:live-log-row")
	app.Press("id:live-log-row")
	app.WaitFor("text:POST /api/feedback", 5*time.Second)
	app.Screenshot("phone-live-log")
	app.Press("text:POST /api/feedback")
	app.WaitFor("id:run-info", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("phone-run")
	app.Press("id:run-info-close")
	app.WaitForGone("id:run-info", 5*time.Second)
	app.Press("id:live-page >> label:Back")
	app.WaitForGone("id:live-page", 5*time.Second)
	app.Press("label:Back")
	app.ScrollIntoView("id:tab-settings")
	app.Press("id:tab-settings")
	app.WaitFor("id:watched-paths", 5*time.Second)
	app.Screenshot("phone-settings")
	app.Press("id:watched-paths")
	app.Advance(time.Second)
	app.Screenshot("phone-git")
}

func TestLookDark(t *testing.T) {
	i18n.SetApp(locales.Catalog)
	t.Cleanup(func() { i18n.SetApp(nil) })
	app := start(t, cftest.Demo(), 900, "acme-docs", core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans", Dark: true})
	app.WaitFor("text:Upgrade the search index >> nth=0", 5*time.Second)
	app.Screenshot("dark-deployments")
	app.Press("id:deploy")
	app.Press("id:deploy-form-submit")
	// On a platform only Advance moves the clock by which the page asks for news.
	for _, stage := range []string{"initialize", "clone_repo"} {
		app.WaitFor("id:stage-"+stage+"-active", 5*time.Second)
		app.Advance(3 * time.Second)
	}
	app.WaitFor("id:stage-build-active", 5*time.Second)
	app.Screenshot("dark-building")
}

// TestFollowFails says on the project's page that its builds can no longer be followed, for as long as that is so, and takes it back once they can.
func TestFollowFails(t *testing.T) {
	s := faulty.New(cftest.Demo())
	// This build never ends.
	s.Handle("GET /accounts/{account}/pages/projects/{project}/deployments", func(r *cftest.Request) cftest.Response {
		stage := map[string]any{"name": "build", "status": "active", "started_on": nil, "ended_on": nil}
		return cftest.Page(r, []any{map[string]any{"id": "d1", "short_id": "abcdef01", "latest_stage": stage, "stages": []any{stage}}})
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return pages.View{Session: s.Session(option.WithMaxRetries(0)), AccountID: cftest.AccountID, Item: "acme-docs"}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:deployment-d1", 5*time.Second)
	list := faulty.At(http.MethodGet, "/deployments")
	down := s.Fail(list, faulty.Refused(http.StatusBadGateway, 0, "Bad gateway"))
	app.Advance(11 * time.Second)
	app.WaitFor("id:trouble", 5*time.Second)
	silent := s.Fail(list, faulty.Silent)
	app.Advance(11 * time.Second)
	app.WaitUntil(5*time.Second, func() bool { return silent.Hits() > 0 })
	if !app.Exists("id:trouble") {
		t.Error("the failure goes while another try is on its way")
	}
	silent.Stop()
	down.Stop()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitForGone("id:trouble", 5*time.Second)
}
