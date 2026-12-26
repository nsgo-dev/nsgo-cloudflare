package workers_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// bodies is the demo's server, and what each request whose path contains part sent.
func bodies(part string) (s *session.Session, sent func() []string) {
	fake, all := cftest.Demo(), []string{}
	return detour{fake, func(r *http.Request) (*http.Response, error) {
		if r.Body != nil && strings.Contains(r.URL.Path, part) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			all = append(all, r.Method+" "+string(body))
		}
		return fake.RoundTrip(r)
	}}.session(), func() []string { return all }
}

func TestBuilds(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	list, more, err := c.Builds(ctx, account, "acme-api", 1)
	if err != nil || !more || len(list) == 0 {
		t.Fatalf("Builds = %d, %v, %v", len(list), more, err)
	}
	if b := list[0]; b.State != workers.BuildRunning || b.State.Finished() || b.Branch != "main" || b.Message != "Page orders by cursor" || b.Source != "push" || b.Started.IsZero() || !b.Ended.IsZero() || b.Took() != 0 {
		t.Errorf("the running build is %+v", b)
	}
	if b := list[1]; b.State != workers.BuildSucceeded || b.Took() != 48*time.Second || b.DeployCommand != "npx wrangler deploy" || b.PreviewURL != "" {
		t.Errorf("a build that ended is %+v", b)
	}
	if b := list[2]; b.State != workers.BuildFailed {
		t.Errorf("a build that failed is %+v", b)
	}
	if b := list[3]; b.Branch != "cursor-ties" || b.PreviewURL == "" || b.PullRequest == "" {
		t.Errorf("a build of another branch is %+v", b)
	}
	total := len(list)
	for page := 2; more; page++ {
		var next []workers.Build
		if next, more, err = c.Builds(ctx, account, "acme-api", page); err != nil {
			t.Fatal(err)
		}
		total += len(next)
	}
	if total != 64 {
		t.Errorf("the pages have %d builds", total)
	}
	// The API knows a script by its tag, which one look at the scripts tells for good.
	if got := sent(s, "GET /accounts/"+account+"/workers/scripts"); len(got) != 1 {
		t.Errorf("asked for the scripts %d times", len(got))
	}
}

// TestNoBuilds tells a Worker without a repository from one whose builds could not be read.
func TestNoBuilds(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	for _, script := range []string{"auth", "not-there"} {
		if _, err := c.BuildConfig(ctx, account, script); !errors.Is(err, workers.ErrNoBuilds) {
			t.Errorf("BuildConfig(%s) = %v", script, err)
		}
		if _, _, err := c.Builds(ctx, account, script, 1); !errors.Is(err, workers.ErrNoBuilds) {
			t.Errorf("Builds(%s) = %v", script, err)
		}
	}
}

// TestSparseBuild reads a build and settings whose parts are null or missing.
func TestSparseBuild(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/builds/builds/{build}", func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"build_uuid": "b1", "status": "stopped", "build_outcome": null, "created_on": "2026-12-01T09:00:00Z", "stopped_on": null, "pull_request": null, "deploy_hook": null, "build_trigger_metadata": null}`))
	})
	s.Handle("GET /accounts/{account}/builds/workers/{worker}", func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"git_repository": {"repo_name": "site"}, "production_settings": {"path_includes": null, "environment_variables": null}, "previews_base_config": null}`))
	})
	c, ctx := workers.NewClient(s.Session()), t.Context()
	b, err := c.Build(ctx, account, "b1")
	if err != nil || b.State != workers.BuildStopped || !b.State.Finished() || b.Took() != 0 {
		t.Errorf("Build = %+v, %v", b, err)
	}
	config, err := c.BuildConfig(ctx, account, "acme-api")
	if err != nil || config.Repository != "site" || !config.Production.Caching || config.Preview.BuildCommand != "" {
		t.Errorf("BuildConfig = %+v, %v", config, err)
	}
}

// TestBuildLog reads a log in its parts, and later only what came since.
func TestBuildLog(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	list, _, err := c.Builds(ctx, account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	running := list[0].ID
	log, err := c.BuildLog(ctx, account, running, workers.BuildLog{})
	if err != nil || len(log.Lines) == 0 || log.Lines[0].Text != "Initializing build environment..." || log.Lines[0].Time.Year() != 2026 {
		t.Fatalf("BuildLog = %+v, %v", log, err)
	}
	first := len(log.Lines)
	for range 5 {
		if _, err := c.Build(ctx, account, running); err != nil {
			t.Fatal(err)
		}
	}
	path := "GET /accounts/" + account + "/builds/builds/" + running + "/logs"
	before := len(sent(s, path))
	whole, err := c.BuildLog(ctx, account, running, log)
	if err != nil || len(log.Lines) != first || len(whole.Lines) <= first || whole.Lines[len(whole.Lines)-1].Text != "Success: Deploy command completed" {
		t.Fatalf("BuildLog = %d lines, then %d, %v", first, len(whole.Lines), err)
	}
	for _, r := range sent(s, path)[before:] {
		if !strings.Contains(r, "cursor=") {
			t.Errorf("asked for the lines it has: %s", r)
		}
	}
	again, err := c.BuildLog(ctx, account, running, workers.BuildLog{})
	if err != nil || !slices.EqualFunc(again.Lines, whole.Lines, func(a, b workers.BuildLine) bool { return a.Text == b.Text && a.Time.Equal(b.Time) }) {
		t.Errorf("the log read at once differs: %d lines, %v", len(again.Lines), err)
	}
}

// TestBuildLine reads a line's time in whichever unit it comes.
func TestBuildLine(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for body, want := range map[string]workers.BuildLine{
		`[1796117400, "text"]`:                 {Time: at, Text: "text"},
		`[1796117400000, "text"]`:              {Time: at, Text: "text"},
		`["2026-12-01T09:30:00Z", "text"]`:     {Time: at, Text: "text"},
		`[1796117400, "2026-12-01T10:00:00Z"]`: {Time: at, Text: "2026-12-01T10:00:00Z"},
		`["text"]`:                             {Text: "text"},
		`[null, null]`:                         {},
		`[]`:                                   {},
	} {
		var got workers.BuildLine
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Text != want.Text || !got.Time.Equal(want.Time) {
			t.Errorf("%s is %+v, %v", body, got, err)
		}
	}
}

func TestBuildRequests(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	list, _, err := c.Builds(ctx, account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CancelBuild(ctx, account, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if b, err := c.Build(ctx, account, list[0].ID); err != nil || b.State != workers.BuildCancelled {
		t.Errorf("the build is %+v, %v", b, err)
	}
	if err := c.CancelBuild(ctx, account, list[0].ID); err == nil {
		t.Error("a build that ended was cancelled")
	}
	if b, err := c.RetryBuild(ctx, account, "acme-api", list[2].ID); err != nil || b.State != workers.BuildQueued || b.Commit != list[2].Commit || b.ID == list[2].ID {
		t.Errorf("RetryBuild = %+v, %v", b, err)
	}
	if b, err := c.StartBuild(ctx, account, "acme-api", "main"); err != nil || b.State != workers.BuildQueued || b.Branch != "main" {
		t.Errorf("StartBuild = %+v, %v", b, err)
	}
	if _, err := c.StartBuild(ctx, account, "acme-api", "not-there"); err == nil {
		t.Error("a branch that is not there was built")
	}
}

// TestSetBuildConfig sends what changed and nothing else.
func TestSetBuildConfig(t *testing.T) {
	s, sent := bodies("/builds/workers/")
	c, ctx := workers.NewClient(s), t.Context()
	was, err := c.BuildConfig(ctx, account, "acme-api")
	if err != nil || was.Repository != "acme/acme-api" || was.Provider != "github" || was.Branch != "main" || !was.Previews || !slices.Equal(was.Production.Excludes, []string{"docs/*"}) {
		t.Fatalf("BuildConfig = %+v, %v", was, err)
	}
	if want := []workers.BuildVariable{{Name: "NODE_ENV", Value: "production"}, {Name: "SENTRY_AUTH_TOKEN", Secret: true}}; !slices.Equal(was.Production.Variables, want) {
		t.Errorf("the variables are %+v", was.Production.Variables)
	}
	now := was
	now.Production.Excludes = []string{"docs/*", "docs/*"}
	if err := c.SetBuildConfig(ctx, account, "acme-api", was, now); err != nil || len(sent()) != 0 {
		t.Errorf("sent %v for no change, %v", sent(), err)
	}
	now.Branch, now.Production.BuildCommand, now.Preview.Excludes = "release", "npm run build:prod", []string{"*.md"}
	if err := c.SetBuildConfig(ctx, account, "acme-api", was, now); err != nil {
		t.Fatal(err)
	}
	if want := `PATCH {"git_repository":{"branch":"release"},"previews_base_config":{"path_excludes":["*.md"]},"production_settings":{"build_command":"npm run build:prod"}}`; len(sent()) != 1 || sent()[0] != want {
		t.Errorf("sent %v", sent())
	}
}

func TestBuildVariables(t *testing.T) {
	s, sent := bodies("/builds/workers/")
	c, ctx := workers.NewClient(s), t.Context()
	if err := c.AddBuildVariable(ctx, account, "acme-api", false, workers.BuildVariable{Name: "NODE_ENV", Value: "test"}); !errors.Is(err, workers.ErrVariableExists) {
		t.Errorf("AddBuildVariable of a name that is taken = %v", err)
	}
	for _, err := range []error{
		c.AddBuildVariable(ctx, account, "acme-api", true, workers.BuildVariable{Name: "NPM_TOKEN", Value: "not-a-real-token", Secret: true}),
		c.DeleteBuildVariable(ctx, account, "acme-api", false, "NODE_ENV"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{`PATCH {"previews_base_config":{"environment_variables":{"NPM_TOKEN":{"is_secret":true,"value":"not-a-real-token"}}}}`, `PATCH {"production_settings":{"environment_variables":{"NODE_ENV":null}}}`}; !slices.Equal(sent(), want) {
		t.Errorf("sent %v", sent())
	}
	now, err := c.BuildConfig(ctx, account, "acme-api")
	if err != nil || len(now.Production.Variables) != 1 || !slices.Contains(now.Preview.Variables, workers.BuildVariable{Name: "NPM_TOKEN", Secret: true}) {
		t.Errorf("BuildConfig = %+v, %v", now, err)
	}
}

// openBuilds opens the builds of acme-api.
func openBuilds(t *testing.T, app *nsgotest.App) {
	t.Helper()
	open(t, app, "acme-api", "builds")
	app.WaitFor("text:Page orders by cursor", wait)
}

// leaveBuild goes back from a build to the list.
func leaveBuild(t *testing.T, app *nsgotest.App) {
	t.Helper()
	app.Press("id:build-page >> label:Back")
	app.WaitForGone("id:build-page", wait)
}

// TestFollowBuild follows a running build from its page to its end, and finds it ended in the list.
func TestFollowBuild(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 960)
	openBuilds(t, app)
	app.Press("text:Page orders by cursor")
	app.WaitFor("id:build-page >> text:Building", wait)
	app.WaitFor("text:Initializing build environment...", wait)
	if app.Exists("text:Success: Deploy command completed") {
		t.Fatal("the running build has its last line")
	}
	app.WaitUntil(wait, func() bool {
		app.Advance(3 * time.Second)
		return app.Exists("id:build-page >> text:Succeeded")
	})
	app.WaitFor("text:Success: Deploy command completed", wait)
	asked := len(sent(s, "GET /accounts/"+account+"/builds/builds/"))
	app.Advance(time.Minute)
	app.Settle()
	if got := len(sent(s, "GET /accounts/"+account+"/builds/builds/")); got != asked {
		t.Errorf("the page asks for a build that is over, %d times", got-asked)
	}
	leaveBuild(t, app)
	if app.Exists("text:Building") {
		t.Error("the list still has the build running")
	}
}

// TestBuildsPoll sees a build end while the list shows.
func TestBuildsPoll(t *testing.T) {
	app := start(t, cftest.Demo(), 960)
	openBuilds(t, app)
	app.WaitFor("text:Building", wait)
	app.WaitUntil(wait, func() bool {
		app.Advance(10 * time.Second)
		return !app.Exists("text:Building")
	})
	if !app.Exists("text:Page orders by cursor") {
		t.Error("the list lost the build")
	}
}

func TestBuildActions(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 960)
	openBuilds(t, app)
	app.Press("text:Page orders by cursor")
	app.WaitFor("id:build-page >> text:Building", wait)
	app.Press("id:build-page >> id:more")
	app.WaitFor("id:cancel-build", wait)
	if app.Exists("id:retry-build") {
		t.Error("a running build can be retried")
	}
	app.Press("id:cancel-build")
	app.WaitFor("id:build-page >> text:Canceled", wait)
	app.Press("id:build-page >> id:more")
	app.WaitFor("id:retry-build", wait)
	app.Press("id:retry-build")
	app.WaitFor("id:build-page >> text:/Queued|Building/", wait)
	// Back leads to the list, not to the build that was retried.
	leaveBuild(t, app)
	app.WaitFor("id:builds", wait)

	app.Press("id:start-build")
	app.WaitFor("id:start-branch", wait)
	if got := app.Find("id:start-branch").Text; got != "main" {
		t.Errorf("the branch starts as %q", got)
	}
	app.Clear("id:start-branch")
	app.Type("id:start-branch", "not-there")
	app.Press("id:start-submit")
	app.WaitFor("id:start-error", wait)
	app.Clear("id:start-branch")
	app.Type("id:start-branch", "main")
	app.Press("id:start-submit")
	app.WaitFor("id:build-page", wait)
	if got := sent(s, "POST /accounts/"+account+"/builds/workers/"); len(got) != 3 {
		t.Errorf("sent %v", got)
	}
}

func TestBuildSettings(t *testing.T) {
	s, sent := bodies("/builds/workers/")
	app := show(t, s, 960, desktop)
	openBuilds(t, app)
	app.Press("id:show-build-settings")
	app.WaitFor("label:Production branch, main", wait)
	app.WaitFor("label:Watched paths, All paths except docs/*", wait)
	app.Press("id:production-build")
	app.WaitFor("id:build-form-submit", wait)
	if app.Enabled("id:build-form-submit") {
		t.Error("nothing changed, and yet it can be saved")
	}
	app.Clear("id:build-skip")
	app.Type("id:build-skip", "docs/*.md/x")
	app.WaitFor("text:/start or the end of a rule/", wait)
	app.Clear("id:build-skip")
	app.Type("id:build-skip", "docs/*\n*.md")
	app.Clear("id:build-command")
	app.Type("id:build-command", "npm run build:prod")
	app.Press("id:build-form-cancel")
	app.WaitFor("id:confirm-cancel", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-cancel", wait)
	app.Press("id:build-form-submit")
	app.WaitForGone("id:build-form", wait)
	app.WaitFor("label:Build command, npm run build:prod", wait)
	if want := `PATCH {"production_settings":{"build_command":"npm run build:prod","path_excludes":["docs/*","*.md"]}}`; !slices.Contains(sent(), want) {
		t.Errorf("sent %v", sent())
	}
	app.Press("id:build-previews")
	app.WaitUntil(wait, func() bool { return !app.Find("id:build-previews").Props.Checked })
	if want := `PATCH {"previews_enabled":false}`; !slices.Contains(sent(), want) {
		t.Errorf("sent %v", sent())
	}
}

func TestBuildVariableForm(t *testing.T) {
	s, sent := bodies("/builds/workers/")
	app := show(t, s, 960, desktop)
	openBuilds(t, app)
	app.Press("id:show-build-settings")
	// A secret's value is never there to see, so the form takes only a new one.
	app.WaitFor("label:SENTRY_AUTH_TOKEN, Secret", wait)
	app.Press("label:SENTRY_AUTH_TOKEN, Secret")
	app.WaitFor("id:variable-value", wait)
	app.Press("id:variable-secret")
	if app.Enabled("id:variable-form-submit") {
		t.Error("the secret can be saved without a new value")
	}
	app.Press("id:variable-form-cancel")
	app.WaitForGone("id:variable-form", wait)

	app.Press("id:add-production-variable")
	app.WaitFor("id:variable-name", wait)
	app.Clear("id:variable-value")
	app.Type("id:variable-value", "1")
	app.Clear("id:variable-name")
	app.Type("id:variable-name", "2-bad")
	app.WaitFor("text:/not starting with a digit/", wait)
	app.Clear("id:variable-name")
	app.Type("id:variable-name", "NODE_ENV")
	app.Press("id:variable-form-submit")
	app.WaitFor("text:NODE_ENV exists already.", wait)
	app.Clear("id:variable-name")
	app.Type("id:variable-name", "CI_DEPTH")
	app.Press("id:variable-form-submit")
	app.WaitForGone("id:variable-form", wait)
	app.WaitFor("label:CI_DEPTH, 1", wait)

	app.Press("label:CI_DEPTH, 1")
	app.WaitFor("id:variable-delete", wait)
	app.Press("id:variable-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("label:CI_DEPTH, 1", wait)
	if want := []string{`PATCH {"production_settings":{"environment_variables":{"CI_DEPTH":{"is_secret":false,"value":"1"}}}}`, `PATCH {"production_settings":{"environment_variables":{"CI_DEPTH":null}}}`}; !slices.Equal(sent(), want) {
		t.Errorf("sent %v", sent())
	}
}

// TestUnconnected leads to the dashboard, where the first connection is made.
func TestUnconnected(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "auth", "builds")
	app.WaitFor("id:no-repository", wait)
	app.Press("id:open-dashboard")
	if len(app.OpenedURLs) != 1 || !strings.Contains(app.OpenedURLs[0], "/workers/services/view/auth/") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	if app.Exists("id:start-build") {
		t.Error("a Worker without a repository can be built")
	}
}

// TestAccountToken says whose token the API takes, rather than that the user has to sign in anew.
func TestAccountToken(t *testing.T) {
	s := cftest.Demo()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 12001, "Invalid token")
	}
	s.Handle("GET /accounts/{account}/builds/workers/{worker}", refuse)
	s.Handle("GET /accounts/{account}/builds/workers/{worker}/builds", refuse)
	if _, err := workers.NewClient(s.Session()).BuildConfig(t.Context(), account, "acme-api"); !workers.UserTokenOnly(err) {
		t.Errorf("BuildConfig = %v", err)
	}
	app := start(t, s, 360)
	open(t, app, "acme-api", "builds")
	app.WaitFor("text:/only the API token of a user/", wait)
}

// TestBuildsPhone keeps what the tab and a build's page show within a phone's width, and names what has only an icon.
func TestBuildsPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	openBuilds(t, app)
	within := func(ids ...string) {
		t.Helper()
		app.Advance(time.Second)
		for _, id := range ids {
			if f := app.Find(id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
				t.Errorf("%s is at %v", id, f)
			}
		}
	}
	within("id:builds", "id:start-build")
	app.Press("text:Page orders by cursor")
	app.WaitFor("text:Initializing build environment...", wait)
	within("id:build-title", "id:build-facts", "text:Initializing build environment...", "label:Copy Build log", "label:Copy Commit")
	leaveBuild(t, app)
	app.Press("id:show-build-settings")
	app.WaitFor("id:production-paths", wait)
	within("id:production-paths", "id:build-previews")
}

// TestLookBuilds saves how the builds look.
func TestLookBuilds(t *testing.T) {
	looks(func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		openBuilds(t, app)
		shot("builds")
		app.Press("text:Page orders by cursor")
		app.WaitFor("text:Initializing build environment...", wait)
		shot("build")

		app = show(t, cftest.Demo().Session(), width, env)
		openBuilds(t, app)
		app.Press("id:start-build")
		app.WaitFor("id:start-branch", wait)
		shot("build-start")
		app.Press("id:start-cancel")
		app.WaitForGone("id:start-branch", wait)
		app.Press("id:show-build-settings")
		app.WaitFor("id:production-paths", wait)
		shot("build-settings")
		app.Press("id:production-build")
		app.WaitFor("id:build-form", wait)
		shot("build-settings-form")
		app.Press("id:build-form-cancel")
		app.WaitForGone("id:build-form", wait)
		app.Press("id:add-production-variable")
		app.WaitFor("id:variable-form", wait)
		shot("build-variable")

		app = show(t, cftest.Demo().Session(), width, env)
		open(t, app, "auth", "builds")
		app.WaitFor("id:no-repository", wait)
		shot("builds-unconnected")
	})
}
