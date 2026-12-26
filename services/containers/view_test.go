package containers_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait     = 5 * time.Second
	renderer = "id:app-" + cftest.ContainerID
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return containers.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// open starts the view in English with an application's page.
func open(t *testing.T, s *session.Session, row string) *nsgotest.App {
	t.Helper()
	app := start(t, s, 900, "en-US", false)
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitFor("id:app-page", wait)
	return app
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(renderer+" >> text:4 of 10", wait)
	for _, want := range []string{"text:renderer:v12", "text:Healthy", "text:5 running", "text:Unhealthy", "text:0 of 5"} {
		if !app.Exists(want) {
			t.Errorf("%s is missing", want)
		}
	}
	app.Type("id:search", "sandbox")
	app.WaitForGone(renderer, wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

// TestApplication shows an application's settings, and never the values of its variables.
func TestApplication(t *testing.T) {
	app := open(t, cftest.Demo().Session(), renderer)
	app.WaitFor("id:app-page >> text:standard-1", wait)
	if strings.Contains(strings.Join(app.Texts(), "\n"), "never-show-this") {
		t.Error("a variable's value shows")
	}
	app.Press("id:tab-instances")
	app.WaitFor("text:render-a", wait)
	for _, want := range []string{"text:Provisioning", "text:Failed", "text:fra02"} {
		if !app.Exists(want) {
			t.Errorf("%s is missing", want)
		}
	}
	app.Type("id:app-page >> id:search", "failed")
	app.WaitForGone("text:render-a", wait)
	app.Press("text:render-e")
	app.WaitFor("id:instance-page >> text:137", wait)
	app.Press("id:instance-page >> label:Back")
	app.WaitForGone("id:instance-page", wait)
	app.Press("id:tab-versions")
	app.WaitFor("text:75%", wait)
	app.Press("id:tab-rollouts")
	app.WaitFor("text:11 to 12", wait)
	app.WaitFor("text:3 of 4 instances", wait)
	app.WaitFor("text:In progress", wait)
	app.Press("id:tab-overview")
	app.WaitFor("id:limit", wait)
}

// TestProblems says what keeps an application's instances from running, the last first.
func TestProblems(t *testing.T) {
	app := open(t, cftest.Demo().Session(), "text:image-resizer")
	app.WaitFor("id:problems >> text:/exited with code 1/", wait)
	if app.Find("id:problems >> text:/exited with code 1/").Bounds().Origin.Y > app.Find("id:problems >> text:/could not be pulled/").Bounds().Origin.Y {
		t.Error("the older problem is first")
	}
}

func TestLimit(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), renderer)
	app.WaitFor("id:change-limit", wait)
	app.Press("id:change-limit")
	app.WaitFor("id:limit-form", wait)
	if app.Enabled("id:limit-form-submit") {
		t.Error("the limit it has can be saved")
	}
	for _, bad := range []string{"0", "-3", "many", "2.5"} {
		app.Clear("id:limit-value")
		app.Type("id:limit-value", bad)
		if app.Enabled("id:limit-form-submit") {
			t.Errorf("%s can be saved", bad)
		}
	}
	app.Clear("id:limit-value")
	app.Type("id:limit-value", "15")
	no := s.Fail(faulty.Writes, faulty.Refused(http.StatusBadRequest, 1000, "Over the account's vCPU"))
	app.Press("id:limit-form-submit")
	app.WaitFor("id:limit-form-error", wait)
	no.Stop()
	app.Press("id:limit-form-submit")
	app.WaitForGone("id:limit-form", wait)
	app.WaitFor("id:limit >> text:15", wait)
	app.Press("id:app-page >> label:Back")
	app.WaitFor("text:4 of 15", wait)
}

// TestObjectApplication has no limit to change where Durable Objects start the instances.
func TestObjectApplication(t *testing.T) {
	app := open(t, cftest.Demo().Session(), "text:acme-sandbox")
	app.WaitFor("text:A Durable Object", wait)
	if app.Exists("id:limit") {
		t.Error("it has a limit")
	}
	// Cloudflare says nothing of its health.
	if app.Exists("id:app-page >> id:health") || app.Exists("id:app-page >> text:Health") {
		t.Error("it has a health")
	}
	app.Press("id:tab-rollouts")
	app.WaitFor("id:no-rollouts", wait)
	app.Press("id:tab-versions")
	app.WaitFor("id:no-versions", wait)
}

// TestImageDelete says who runs an image before it is deleted.
func TestImageDelete(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(renderer, wait)
	app.Press("id:tab-images")
	app.WaitFor("text:renderer:v10", wait)
	if app.Exists("text:/sha256/") {
		t.Error("a digest shows as a tag")
	}
	app.Press("label:Delete renderer:v12")
	app.WaitFor("text:/^New instances of acme-renderer cannot start without this image/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	app.Press("label:Delete renderer:v10")
	app.WaitFor("text:/^A Worker that still uses this image can neither start/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	app.WaitForGone("text:renderer:v10", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if app.Exists("text:renderer:v10") || !app.Exists("text:renderer:v11") {
		t.Error("another image is gone")
	}
}

// TestImageDeleteUnfreed removes an image from the list though the registry did not free its room, which is no failure of the deletion.
func TestImageDeleteUnfreed(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(renderer, wait)
	app.Press("id:tab-images")
	app.WaitFor("text:renderer:v10", wait)
	s.Fail(faulty.At(http.MethodPut, "/gc/layers"), faulty.Refused(http.StatusInternalServerError, 0, "garbage collection is running"))
	app.Press("label:Delete renderer:v10")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:Image deleted, but its storage is not freed yet", wait)
	app.WaitForGone("text:renderer:v10", wait)
}

// TestImagesWithoutApplications shows no image as one that nothing runs while what runs is not known.
func TestImagesWithoutApplications(t *testing.T) {
	s := faulty.New(cftest.Demo())
	apps := s.Fail(faulty.At(http.MethodGet, "/applications"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:failure", wait)
	app.Press("id:tab-images")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.WaitFor("id:failure", wait)
	if app.Exists("id:delete-image") {
		t.Error("an image can be deleted without a word on who runs it")
	}
	apps.Stop()
	app.Press("id:retry")
	app.WaitFor("label:Delete renderer:v12", wait)
	app.Press("label:Delete renderer:v12")
	app.WaitFor("text:/^New instances of acme-renderer cannot start without this image/", wait)
}

func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	apps := s.Fail(faulty.At(http.MethodGet, "/applications"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	images := s.Fail(faulty.At(http.MethodPost, "/credentials"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	apps.Stop()
	app.Press("id:retry")
	app.WaitFor(renderer, wait)
	app.Press("id:tab-images")
	app.WaitFor("id:failure", wait)
	images.Stop()
	app.Press("id:retry")
	app.WaitFor("text:renderer:v12", wait)
}

// TestReadOnlyView has neither the images, which a read-only session cannot ask for, nor a limit to change.
func TestReadOnlyView(t *testing.T) {
	app := start(t, session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: cftest.Demo()}, ReadOnly: true}), 900, "en-US", false)
	app.WaitFor(renderer, wait)
	if app.Exists("id:tab-images") {
		t.Error("the images have a tab")
	}
}

// TestUnknown shows what a newer API may answer as it is.
func TestUnknown(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+account+"/applications", func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"id": "a", "name": "one", "scheduling_policy": "regional", "health": map[string]any{"summary": "resting"}}, map[string]any{"id": "b", "name": "two", "health": nil}, map[string]any{"id": "c", "name": "three", "health": map[string]any{"summary": "degraded"}}})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:resting", wait)
	app.WaitFor("id:app-c >> text:Degraded", wait)
	if n := len(app.Query("id:health")); n != 2 {
		t.Errorf("%d badges of health", n)
	}
}

// TestPhone keeps every control of the pages and dialogs within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	app.WaitFor(renderer, wait)
	within("list", "id:search", "id:menu", "id:tab-images", renderer+" >> text:健康")
	app.Press("id:tab-images")
	within("images", "label:删除 renderer:v12")
	app.Press("id:tab-applications")
	app.WaitFor(renderer, wait)
	app.Press(renderer)
	within("application", "label:更改实例上限", "label:复制 应用 ID", "id:tab-overview")
	app.Press("id:change-limit")
	within("limit", "id:limit-value", "id:limit-form-submit")
	app.Press("id:limit-form-cancel")
	app.WaitForGone("id:limit-form", wait)
	app.Press("id:tab-instances")
	within("instances", "text:render-a", "text:准备中")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			app.WaitFor(renderer, wait)
			shoot("applications")
			app.Press("id:tab-images")
			app.WaitFor("text:renderer:v12", wait)
			shoot("images")
			app.Press("id:delete-image >> nth=2")
			app.WaitFor("id:confirm-action", wait)
			shoot("delete-image")
			app.Press("id:confirm-cancel")
			app.WaitForGone("id:confirm", wait)
			app.Press("id:tab-applications")
			app.WaitFor("text:image-resizer", wait)
			app.Press("text:image-resizer")
			app.WaitFor("id:problems", wait)
			shoot("problems")
			app.Press("id:app-page >> label:/^(Back|返回)$/")
			app.WaitForGone("id:app-page", wait)
			app.Press(renderer)
			app.WaitFor("id:change-limit", wait)
			shoot("application")
			app.Press("id:change-limit")
			app.WaitFor("id:limit-form", wait)
			shoot("limit")
			app.Press("id:limit-form-cancel")
			app.WaitForGone("id:limit-form", wait)
			for tab, row := range map[string]string{"instances": "text:render-a", "versions": "text:renderer:v11", "rollouts": "id:rollout-r-12"} {
				app.Press("id:tab-" + tab)
				app.WaitFor(row, wait)
				shoot(tab)
			}
			app.Press("id:tab-instances")
			app.WaitFor("text:render-e", wait)
			app.Press("text:render-e")
			app.WaitFor("id:instance-page", wait)
			shoot("instance")
		})
	}
}
