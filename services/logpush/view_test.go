package logpush_test

import (
	"fmt"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/logpush"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

var (
	working = fmt.Sprintf("id:job-%d", cftest.LogpushJobID)
	failing = fmt.Sprintf("id:job-%d", cftest.FailingLogpushJobID)
	ofZone  = fmt.Sprintf("id:job-%d", cftest.ZoneLogpushJobID)
)

func start(t *testing.T, v logpush.View, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	v.AccountID = cftest.AccountID
	return nsgotest.Start(t, func(*core.Scope) core.Node { return v }, nsgotest.Size(width, 860), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// ofWebsite is the view of the website's jobs.
func ofWebsite(s *session.Session, back func()) logpush.View {
	return logpush.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
}

func press(app *nsgotest.App, selectors ...string) {
	for _, s := range selectors {
		app.WaitUntil(wait, func() bool { return app.Exists(s) && app.Enabled(s) })
		app.Press(s)
	}
}

func TestList(t *testing.T) {
	app := start(t, logpush.View{Session: cftest.Demo().Session()}, 1000, "en-US", false)
	for _, want := range []string{working + " >> text:Working", working + " >> text:Workers Trace Events", working + " >> text:r2://acme-logs/workers/{DATE}", failing + " >> text:Failing", "id:job-482990 >> text:Off"} {
		app.WaitFor(want, wait)
	}
	app.Type("id:search", "gateway dns")
	app.WaitForGone(working, wait)
	app.WaitFor("id:job-482990", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestDetail(t *testing.T) {
	app := start(t, logpush.View{Session: cftest.Demo().Session()}, 900, "en-US", false)
	press(app, failing)
	for _, want := range []string{"text:Audit Logs v2", "text:/^https:..siem.example.com$/", "text:Last failure", "text:error uploading to https://siem.example.com: unexpected status 503", "text:ActionResult, ActionTimestamp, ActorEmail"} {
		app.WaitFor("id:job-page >> "+want, wait)
	}
	if app.Exists("text:/demo-/") {
		t.Error("what signs in to the destination shows")
	}
}

// TestSwitch turns a job off only after the question, and on at once.
func TestSwitch(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, logpush.View{Session: s.Session()}, 1000, "en-US", false)
	press(app, working+" >> id:job-enabled")
	app.WaitFor("id:confirm-action", wait)
	no := s.Fail(faulty.Writes, faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { return no.Hits() == 1 && app.Enabled("id:confirm-action") })
	no.Stop()
	press(app, "id:confirm-action")
	app.WaitFor(working+" >> text:Off", wait)
	press(app, working+" >> id:job-enabled")
	app.WaitFor(working+" >> text:Working", wait)
	press(app, working)
	app.WaitFor("id:job-page", wait)
	press(app, "id:job-page >> id:enabled", "id:confirm-action")
	app.WaitForGone("id:confirm-action", wait)
	press(app, "id:job-page >> label:Back")
	app.WaitFor(working+" >> text:Off", wait)
}

// TestSwitchLost shows what became of a change whose answer never came.
func TestSwitchLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, logpush.View{Session: s.Session()}, 1000, "en-US", false)
	press(app, working)
	app.WaitFor("id:job-page", wait)
	lost := s.Fail(faulty.Writes, faulty.Lost)
	press(app, "id:job-page >> id:enabled", "id:confirm-action")
	app.WaitUntil(wait, func() bool { return lost.Hits() == 1 && app.Enabled("id:confirm-cancel") })
	lost.Stop()
	press(app, "id:confirm-cancel", "id:job-page >> label:Back")
	app.WaitFor(working+" >> text:Off", wait)
}

func TestCreateToBucket(t *testing.T) {
	s := cftest.Demo()
	app := start(t, logpush.View{Session: s.Session()}, 900, "en-US", false)
	press(app, "id:add")
	app.WaitFor("id:job-bucket", wait)
	app.Type("id:job-bucket", "Acme_Logs")
	app.WaitFor("text:3 to 63 lowercase letters, digits and hyphens", wait)
	app.Clear("id:job-bucket")
	app.Type("id:job-bucket", "acme-logs")
	app.Type("id:job-path", "workers/raw")
	app.Type("id:job-key", "demo-key")
	if app.Enabled("id:job-form-submit") {
		t.Error("a job without a key for its bucket can be created")
	}
	app.Type("id:job-secret", "demo-secret")
	app.Type("id:job-name", "raw")
	app.Type("id:job-fields", "Outcomes,")
	app.WaitFor("id:no-field", wait)
	press(app, "label:Remove Outcomes")
	app.WaitForGone("id:no-field", wait)
	// What is typed and not entered counts.
	app.Type("id:job-fields", "Event, Outcome")
	press(app, "id:job-form-submit")
	for _, want := range []string{"text:/^raw$/", "text:r2://acme-logs/workers/raw/{DATE}", "text:Event, Outcome", "text:Never"} {
		app.WaitFor("id:job-page >> "+want, wait)
	}
}

func TestCreateToEndpoint(t *testing.T) {
	app := start(t, ofWebsite(cftest.Demo().Session(), nil), 900, "en-US", false)
	press(app, "id:add", "id:to-https")
	app.WaitFor("id:job-url", wait)
	app.Type("id:job-url", "http://logs.example.com")
	app.WaitFor("text:An https address", wait)
	app.Clear("id:job-url")
	app.Type("id:job-url", "https://logs.example.com/my logs")
	app.WaitFor("text:An https address", wait)
	app.Clear("id:job-url")
	app.Type("id:job-url", "https://logs.example.com/refused")
	app.Type("id:job-header", "Authorization")
	if app.Enabled("id:job-form-submit") {
		t.Error("a header without a value can be sent")
	}
	app.Type("id:job-value", "Bearer demo-secret")
	press(app, "id:job-dataset", "id:dataset-firewall_events", "id:job-form-submit")
	app.WaitFor("text:/^error validating destination/", wait)
	if said := app.Find("id:job-form-error").Text; strings.Contains(said, "secret") || strings.Contains(said, "/refused") {
		t.Errorf("the refusal shows what signs in: %s", said)
	}
	app.Clear("id:job-url")
	app.Type("id:job-url", "https://logs.example.com/in")
	press(app, "id:job-form-submit")
	for _, want := range []string{"text:/^example.com$/", "text:Firewall Events", "text:https://logs.example.com"} {
		app.WaitFor("id:job-page >> "+want, wait)
	}
}

// TestOther leads to the dashboard for a destination that asks for proof first, and forgets the keys typed before.
func TestOther(t *testing.T) {
	app := start(t, ofWebsite(cftest.Demo().Session(), nil), 900, "en-US", false)
	press(app, "id:add")
	app.WaitFor("id:job-secret", wait)
	app.Type("id:job-secret", "demo-secret")
	press(app, "id:to-other", "id:job-form >> id:open-dashboard")
	app.WaitUntil(wait, func() bool { return len(app.OpenedURLs) == 1 })
	if to := app.OpenedURLs[0]; !strings.HasSuffix(to, "/"+cftest.AccountID+"/example.com/analytics/logs") {
		t.Errorf("the dashboard is at %s", to)
	}
	if app.Enabled("id:job-form-submit") {
		t.Error("a job to nowhere can be created")
	}
	press(app, "id:job-form-cancel", "id:confirm-action")
	app.WaitForGone("id:job-form", wait)
	press(app, "id:add")
	app.WaitFor("id:job-secret", wait)
	if text := app.Find("id:job-secret").Text; text != "" {
		t.Error("the dialog remembers the key")
	}
}

// TestUnsaved asks before what was typed is lost, whichever field it is in, and not when nothing was.
func TestUnsaved(t *testing.T) {
	app := start(t, ofWebsite(cftest.Demo().Session(), nil), 900, "en-US", false)
	for _, field := range []string{"id:job-path", "id:job-name", "id:job-fields"} {
		press(app, "id:add")
		app.WaitFor(field, wait)
		app.Type(field, "RayID")
		press(app, "id:job-form-cancel", "id:confirm-action")
		app.WaitForGone("id:job-form", wait)
	}
	press(app, "id:add")
	app.WaitFor("id:job-bucket", wait)
	press(app, "id:job-form-cancel")
	app.WaitForGone("id:job-form", wait)
}

func TestDelete(t *testing.T) {
	app := start(t, logpush.View{Session: cftest.Demo().Session()}, 900, "en-US", false)
	press(app, failing, "id:job-page >> id:more", "id:delete", "id:confirm-action")
	app.WaitForGone("id:job-page", wait)
	app.WaitForGone(failing, wait)
}

func TestWebsite(t *testing.T) {
	left := false
	app := start(t, ofWebsite(cftest.Demo().Session(), func() { left = true }), 900, "en-US", false)
	press(app, ofZone)
	app.WaitFor("id:job-page >> text:10%", wait)
	press(app, "id:job-page >> label:Back")
	app.WaitForGone("id:job-page", wait)
	press(app, "label:Back")
	app.WaitUntil(wait, func() bool { return left })
}

func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	refused := faulty.Refused(http.StatusForbidden, 10000, "Authentication error")
	list := s.Fail(faulty.At(http.MethodGet, "/logpush/jobs"), refused)
	fields := s.Fail(faulty.At(http.MethodGet, "/fields"), refused)
	app := start(t, logpush.View{Session: s.Session()}, 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	list.Stop()
	press(app, "id:retry")
	app.WaitFor(working, wait)
	// A dataset that the plan has not says so in the form.
	press(app, "id:add")
	app.WaitFor("id:job-form >> text:/lacks the permission/", wait)
	fields.Stop()
	press(app, "id:job-form >> id:try-again")
	app.WaitForGone("id:job-form >> text:/lacks the permission/", wait)
}

// TestPhone keeps every control of the pages and the dialog within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, logpush.View{Session: cftest.Demo().Session()}, width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	within("list", "id:search", "label:创建作业", working)
	press(app, failing)
	within("job", "label:更多", "id:job-page >> label:启用", "id:destination", "id:error")
	press(app, "id:job-page >> label:/^返回/")
	app.WaitForGone("id:job-page", wait)
	press(app, "id:add")
	within("bucket", "label:目标", "id:to-other", "label:存储桶", "label:文件夹", "label:每天一个文件夹", "label:访问密钥 ID", "label:机密访问密钥", "label:数据集", "label:名称", "label:字段", "id:job-form-submit")
	press(app, "id:to-https")
	within("endpoint", "label:地址", "label:标头", "label:标头的值")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, logpush.View{Session: cftest.Demo().Session()}, look.width, look.locale, look.dark)
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			app.WaitFor(working, wait)
			shoot("jobs")
			press(app, "id:add")
			app.WaitFor("id:job-bucket", wait)
			shoot("create-to-r2")
			press(app, "id:to-https")
			app.WaitFor("id:job-url", wait)
			shoot("create-to-https")
			press(app, "id:to-other")
			app.WaitFor("id:job-form >> id:open-dashboard", wait)
			shoot("create-to-other")
			press(app, "id:job-form-cancel")
			app.WaitForGone("id:job-form", wait)
			press(app, failing)
			app.WaitFor("id:error", wait)
			shoot("job")
			press(app, "id:job-page >> id:enabled")
			app.WaitFor("id:confirm-action", wait)
			shoot("turn-off")
		})
	}
}
