package workflows_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

// start shows the account's workflows in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points, change ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	for _, c := range change {
		c(&env)
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return workflows.View{Session: s.Session(), AccountID: account} },
		nsgotest.Size(width, 700), nsgotest.Environment(env))
}

// press waits for what it presses, and for the page or the dialog that brings.
func press(app *nsgotest.App, at string) {
	app.WaitFor(at, wait)
	app.Press(at)
	app.Advance(time.Second)
}

// fill replaces what a field holds.
func fill(app *nsgotest.App, at, text string) {
	app.WaitFor(at, wait)
	app.Clear(at)
	app.Type(at, text)
}

// see waits until something matches at, once or more often.
func see(app *nsgotest.App, at string) {
	app.WaitUntil(wait, func() bool { return app.Exists(at) })
}

// open goes to a workflow's page, and on to an instance of it.
func open(app *nsgotest.App, workflow string, instance ...string) {
	press(app, "id:workflow-"+workflow)
	app.WaitFor("id:tab-instances", wait)
	for _, id := range instance {
		press(app, "id:instance-"+id)
		app.WaitFor("id:tab-steps", wait)
	}
}

// choose opens the instance's menu and picks from it.
func choose(app *nsgotest.App, item string) {
	press(app, "id:instance-page >> id:more")
	press(app, "id:"+item)
}

func badge(app *nsgotest.App, status string) {
	app.WaitFor("id:status >> text:/^"+status+"$/", wait)
}

func sent(s *cftest.Server, request string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, request) {
			n++
		}
	}
	return n
}

func TestList(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:workflow-image-pipeline >> text:Errored\u00a05 · Complete\u00a0125", wait)
	app.WaitFor("id:workflow-legacy-import >> text:Worker deleted · Never run", wait)
	app.WaitFor("id:workflow-onboarding >> text:Never run", wait)
	fill(app, "id:search", "weekly")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:workflow-onboarding") && app.Exists("id:workflow-weekly-digest") })
	fill(app, "id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestEmpty(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/workflows", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{}) })
	start(t, s, 900).WaitFor("id:no-workflows", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workflows", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("id:failure-text", wait)
	app.WaitFor("id:retry", wait)
}

// TestInstanceList filters by status, pages through all, and opens an instance by its ID.
func TestInstanceList(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "image-pipeline")
	app.WaitFor("text:/Kept for 7 days|Kept after the end: 7 days/", wait)
	press(app, "id:status")
	press(app, "id:status-errored")
	app.WaitUntil(wait, func() bool {
		return sent(s, "GET /accounts/"+account+"/workflows/image-pipeline/instances?direction=desc&per_page=50&status=errored") > 0 && app.Exists("id:workflow-page >> id:instance >> text:Errored") && !app.Exists("id:workflow-page >> text:Complete")
	})
	press(app, "id:status")
	press(app, "id:status-paused")
	app.WaitFor("id:no-instances", wait)
	press(app, "id:status")
	press(app, "id:status-all")
	see(app, "id:workflow-page >> text:Complete")
	for sent(s, "GET /accounts/"+account+"/workflows/image-pipeline/instances?cursor=") < 2 {
		before := sent(s, "GET /accounts/"+account+"/workflows/image-pipeline/instances?cursor=")
		app.WaitUntil(wait, func() bool {
			patient.ScrollOn(app, "id:instance", 4000)
			app.Advance(100 * time.Millisecond)
			return sent(s, "GET /accounts/"+account+"/workflows/image-pipeline/instances?cursor=") > before
		})
	}
	fill(app, "id:search", "none-of-these")
	app.WaitFor("id:none-found", wait)
	press(app, "id:open-id")
	app.WaitFor("id:instance-gone", wait)
}

func TestOpenByID(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "order-fulfilment")
	app.WaitFor("id:instance-order-A-20398", wait)
	fill(app, "id:search", " order-A-20398x")
	app.WaitFor("id:open-id", wait)
	fill(app, "id:search", "20398")
	app.WaitUntil(wait, func() bool {
		return app.Exists("id:instance-order-A-20398") && !app.Exists("id:instance-order-A-20405")
	})
}

// TestStartInstance starts one, follows it without a touch, and answers the event it waits for.
func TestStartInstance(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment")
	press(app, "id:start")
	fill(app, "id:start-id", "-bad id")
	app.WaitFor("id:start-id-problem", wait)
	fill(app, "id:start-params", "{")
	app.WaitFor("id:start-params-problem", wait)
	fill(app, "id:start-params", `{"order":"A-20420"}`)
	fill(app, "id:start-id", "order-A-20398")
	press(app, "id:start-form-submit")
	app.WaitFor("id:start-form-error", wait)
	see(app, "text:Another instance has this ID.")
	fill(app, "id:start-id", "order-A-20420")
	press(app, "id:start-form-submit")
	app.WaitFor("id:instance-page >> id:tab-steps", wait)
	app.WaitUntil(30*time.Second, func() bool { app.Advance(time.Second); return app.Exists("id:answer") })
	badge(app, "Waiting")
	press(app, "id:answer")
	fill(app, "id:event-payload", `{"boxes":2}`)
	press(app, "id:event-form-submit")
	app.WaitUntil(30*time.Second, func() bool {
		app.Advance(time.Second)
		return app.Exists("id:status >> text:/^Complete$/")
	})
	if sent(s, "POST /accounts/"+account+"/workflows/order-fulfilment/instances/order-A-20420/events/order-packed") != 1 {
		t.Fatalf("the event was not sent once: %v", s.Requests())
	}
	press(app, "id:tab-data")
	app.WaitFor("id:output", wait)
	app.WaitFor("id:params", wait)
	// Nothing runs any more, so nothing is asked.
	app.Advance(5 * time.Second)
	before := len(s.Requests())
	app.Advance(5 * time.Minute)
	if after := len(s.Requests()); after != before {
		t.Fatalf("a finished instance is still polled: %v", s.Requests()[before:])
	}
}

func TestPauseAndTerminate(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "order-fulfilment", "order-A-20418")
	badge(app, "Running")
	app.Press("id:instance-page >> id:more")
	app.WaitFor("id:pause", wait)
	if app.Exists("id:resume") {
		t.Fatal("a running instance offers to resume")
	}
	press(app, "id:pause")
	app.WaitUntil(wait, func() bool { app.Advance(time.Second); return app.Exists("id:status >> text:/^Paused$/") })
	choose(app, "resume")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:status >> text:/^Paused$/") })
	choose(app, "rollback")
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { app.Advance(time.Second); return app.Exists("id:status >> text:/^Terminated$/") })
	app.WaitFor("id:rolled-back", wait)
	app.Press("id:instance-page >> id:more")
	app.WaitFor("id:restart", wait)
	for _, gone := range []string{"pause", "resume", "terminate", "rollback", "send-event"} {
		if app.Exists("id:" + gone) {
			t.Fatalf("a terminated instance offers %s", gone)
		}
	}
	press(app, "id:restart")
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:status >> text:/^Terminated$/") })
}

// TestSteps opens steps of every kind, and restarts from one.
func TestSteps(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20398")
	badge(app, "Complete")
	back := func() {
		app.Press("id:step-page >> label:Back")
		app.WaitUntil(wait, func() bool { return !app.Exists("id:step-page") })
		app.Advance(time.Second)
	}
	press(app, "id:step-step-plan picking-1")
	app.WaitFor("id:step-output", wait)
	if app.Exists("id:maybe-cut") {
		t.Fatal("the whole output says that it may be cut")
	}
	back()
	press(app, "id:step-step-print label-1")
	app.WaitFor("id:step-binary", wait)
	back()
	press(app, "id:step-sleep-let the courier collect-1")
	app.WaitFor("id:step-about >> text:Sleep", wait)
	back()
	press(app, "id:step-waitForEvent-wait for packing-1")
	app.WaitFor("id:step-output", wait)
	back()
	// The whole output does not load: the log's shows, and says so.
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}/step", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusInternalServerError, 10001, "Stored step output is corrupt")
	})
	press(app, "id:step-step-plan picking-1")
	app.WaitFor("id:maybe-cut", wait)
	app.WaitFor("id:trouble", wait)
	press(app, "id:restart-here")
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:step-page") })
	app.WaitUntil(wait, func() bool { return !app.Exists("id:step-step-print label-1") })
	app.WaitFor("id:step-step-reserve stock-1", wait)
}

func TestFailedStep(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "order-fulfilment", "order-A-20405")
	app.WaitFor("id:error", wait)
	see(app, "text:/card was declined/")
	app.WaitFor("id:rolled-back", wait)
	press(app, "id:step-step-charge card-1")
	app.WaitFor("id:step-error", wait)
	app.WaitUntil(wait, func() bool { return len(app.Query("id:attempt")) == 4 })
	app.WaitFor("id:retry >> text:10 seconds, exponential", wait)
	app.WaitFor("id:retry >> text:Up to 3 retries", wait)
}

func TestHiddenOutput(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20417")
	press(app, "id:step-step-charge card-1")
	app.WaitFor("id:step-hidden", wait)
	if n := sent(s, "GET /accounts/"+account+"/workflows/order-fulfilment/instances/order-A-20417/step"); n != 0 {
		t.Fatalf("asked %d times for an output nobody may see", n)
	}
}

func TestVersionsAndDetails(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "order-fulfilment")
	press(app, "id:tab-versions")
	app.WaitUntil(wait, func() bool { return app.Exists("id:workflow-page >> text:Current") })
	app.Press("id:workflow-page >> text:Current")
	app.WaitFor("id:version-info >> text:2,000", wait)
	press(app, "id:version-info-close")
	press(app, "id:tab-details")
	see(app, "id:retention >> text:3 days")
	app.WaitFor("id:retention >> text:30 days", wait)
	app.WaitFor("id:limits >> text:50", wait)
	app.Press("id:workflow-page >> label:Back")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:workflow-page") })
	app.Advance(time.Second)
	open(app, "weekly-digest")
	press(app, "id:tab-details")
	app.WaitFor("id:schedule >> text:0 6 * * MON", wait)
	// The account's default, as the workflow has none.
	app.WaitFor("id:retention >> text:14 days", wait)
}

func TestCron(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(app, "weekly-digest")
	press(app, "text:/^cron-/")
	badge(app, "Complete")
	press(app, "id:tab-about")
	see(app, "id:instance-about >> text:*/30 9-17 * * *")
}

func TestDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "legacy-import")
	app.WaitFor("id:no-instances", wait)
	press(app, "id:more")
	press(app, "id:delete-workflow")
	fill(app, "id:confirm-name", "legacy-import")
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:workflow-page") && !app.Exists("id:workflow-legacy-import") })
	app.WaitFor("id:workflow-onboarding", wait)
}

// TestRefused keeps the dialog open with what Cloudflare says.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusConflict, 10403, "Instance not in a restartable state")
	})
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20405")
	choose(app, "restart")
	press(app, "id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	see(app, "text:/restartable/")
	press(app, "id:confirm-cancel")
	badge(app, "Errored")
}

// TestPollFails keeps what shows when a poll fails, asks less and less often, and recovers.
func TestPollFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20418")
	badge(app, "Running")
	fails, polls := true, 0
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}", func(*cftest.Request) cftest.Response {
		polls++
		if fails {
			return cftest.Refuse(http.StatusBadGateway, 10001, "workflows.api.error.internal_server")
		}
		return cftest.Result(map[string]any{"status": "complete", "steps": []any{}, "queued": "2026-12-01T09:30:00.000Z"})
	})
	app.WaitUntil(30*time.Second, func() bool { app.Advance(time.Second); return app.Exists("id:trouble") })
	badge(app, "Running")
	for range 300 {
		app.Advance(time.Second)
	}
	if polls > 20 {
		t.Fatalf("asked %d times in five minutes of failures", polls)
	}
	fails = false
	press(app, "id:try-again")
	badge(app, "Complete")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:trouble") })
}

// TestLatePoll drops the answer to a question asked before the user paused the instance.
func TestLatePoll(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20418")
	badge(app, "Running")
	paused := false
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(r *cftest.Request) cftest.Response {
		var b map[string]string
		_ = json.Unmarshal(r.Body, &b)
		paused = b["status"] == "pause"
		return cftest.Result(map[string]any{"status": "paused", "timestamp": "2026-12-25T09:30:00.000Z"})
	})
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}", func(*cftest.Request) cftest.Response {
		status := "running"
		if paused {
			status = "paused"
		}
		return cftest.Result(map[string]any{"status": status, "steps": []any{}})
	})
	choose(app, "pause")
	badge(app, "Paused")
	app.Advance(time.Minute)
	badge(app, "Paused")
}

// gate keeps an answer Cloudflare has given from arriving.
type gate struct {
	*cftest.Server
	mu   sync.Mutex
	path string
	held chan struct{}
}

// hold keeps the next answer to a request whose path ends so, until the function it returns is called.
func (g *gate) hold(path string) (release func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.path, g.held = path, make(chan struct{})
	return sync.OnceFunc(func() { close(g.held) })
}

// holds reports whether an answer is held.
func (g *gate) holds() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.held != nil && g.path == "" }

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := g.Server.RoundTrip(r)
	g.mu.Lock()
	held := g.held
	mine := r.Method == http.MethodGet && g.path != "" && strings.HasSuffix(r.URL.Path, g.path)
	if mine {
		g.path = ""
	}
	g.mu.Unlock()
	if mine {
		select {
		case <-held:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return resp, err
}

// TestLateRefresh drops what a refresh had asked before the user restarted the instance: it is of a finished one, after which nothing would be asked again.
func TestLateRefresh(t *testing.T) {
	g := &gate{Server: cftest.Demo()}
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: g}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return workflows.View{Session: s, AccountID: account} }, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	open(app, "order-fulfilment", "order-A-20405")
	badge(app, "Errored")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:instance-page >> id:refresh") })
	release := g.hold("/instances/order-A-20405")
	defer release()
	app.Press("id:instance-page >> id:refresh")
	app.WaitUntil(wait, g.holds)
	choose(app, "restart")
	press(app, "id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:confirm-action") })
	release()
	app.WaitUntil(wait, func() bool { app.Advance(time.Second); return app.Exists("id:status >> text:/^Waiting$/") })
}

// TestOutcome says what became of the instance, not what was asked for.
func TestOutcome(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(r *cftest.Request) cftest.Response {
		var b struct{ Rollback bool }
		r.Decode(&b)
		if b.Rollback {
			return cftest.Result(map[string]any{"status": "terminated"})
		}
		return cftest.Result(map[string]any{"status": "running"})
	})
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20418")
	badge(app, "Running")
	choose(app, "pause")
	see(app, "text:Pauses after the current step")
	if app.Exists("text:Instance paused") {
		t.Fatal("a running instance is called paused")
	}
	choose(app, "rollback")
	press(app, "id:confirm-action")
	see(app, "text:Instance terminated")
}

// TestCountsFollow brings what was done to an instance to the first page, which asks for nothing itself while nothing runs.
func TestCountsFollow(t *testing.T) {
	s := cftest.New()
	status := "paused"
	one := func() map[string]any {
		return map[string]any{"id": "w", "name": "w", "class_name": "W", "script_name": "s", "instances": map[string]int{status: 1}, "triggered_on": "2026-12-01T09:30:00.000Z"}
	}
	s.Handle("GET /accounts/{account}/workflows", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{one()}) })
	s.Handle("GET /accounts/{account}/workflows/{workflow}", func(*cftest.Request) cftest.Response { return cftest.Result(one()) })
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "i", "status": status}})
	})
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"status": status, "steps": []any{}})
	})
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(*cftest.Request) cftest.Response {
		status = "terminated"
		return cftest.Result(map[string]any{"status": status})
	})
	app := start(t, s, 900)
	app.WaitFor("id:workflow-w >> text:Paused\u00a01", wait)
	open(app, "w", "i")
	badge(app, "Paused")
	choose(app, "terminate")
	press(app, "id:confirm-action")
	badge(app, "Terminated")
	press(app, "id:instance-page >> label:Back")
	press(app, "id:workflow-page >> label:Back")
	app.WaitFor("id:workflow-w >> text:Terminated\u00a01", wait)
}

// TestStepRefreshFails says on the step's page why it could not be brought up to date.
func TestStepRefreshFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment", "order-A-20398")
	press(app, "id:step-step-plan picking-1")
	app.WaitFor("id:step-output", wait)
	fails := true
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}", func(*cftest.Request) cftest.Response {
		if fails {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"status": "complete", "steps": []any{}})
	})
	press(app, "id:step-page >> id:refresh")
	app.WaitFor("id:step-page >> id:trouble", wait)
	fails = false
	press(app, "id:step-page >> id:try-again")
	app.WaitFor("id:step-gone", wait)
}

// TestOpenWithin opens an ID that is the start of one in the list.
func TestOpenWithin(t *testing.T) {
	s := cftest.Demo()
	many := make([]map[string]any, 90)
	for i := range many {
		many[i] = map[string]any{"id": "order-A-20398" + strconv.Itoa(i), "status": "complete"}
	}
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	app := start(t, s, 360)
	open(app, "order-fulfilment")
	app.WaitFor("id:instance-order-A-203980", wait)
	fill(app, "id:search", "order-A-203980")
	app.WaitUntil(wait, func() bool { return !app.Exists("id:open-id") })
	fill(app, "id:search", "order-A-20398")
	app.WaitFor("id:instance-order-A-203980", wait)
	press(app, "id:open-id")
	badge(app, "Complete")
}

// TestMoreFails offers the next page again after it failed, and forgets the failure with the list it was for.
func TestMoreFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "image-pipeline")
	see(app, "id:workflow-page >> text:Complete")
	list := func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Has("cursor") {
			return cftest.Refuse(http.StatusInternalServerError, 10001, "workflows.api.error.internal_server")
		}
		return cftest.Raw("application/json", []byte(`{"success":true,"result":[{"id":"only","status":"errored"}],"result_info":{"count":1,"per_page":50,"total_count":1}}`))
	}
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances", list)
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:instance", 4000)
		app.Advance(100 * time.Millisecond)
		return app.Exists("id:trouble")
	})
	press(app, "id:status")
	press(app, "id:status-errored")
	app.WaitFor("id:instance-only", wait)
	app.WaitUntil(wait, func() bool { return !app.Exists("id:trouble") })
}

// TestKept says how long instances are kept where only one of the two lengths is set.
func TestKept(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workflows/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"default_retention": map[string]any{"success_retention": 24 * 3600 * 1000}})
	})
	app := start(t, s, 900)
	open(app, "image-pipeline")
	app.WaitFor("text:Kept after the end: 1 day if complete or terminated, the plan’s default if errored", wait)
}

func TestPhone(t *testing.T) {
	for _, width := range []core.Points{360, 390} {
		app := start(t, cftest.Demo(), width)
		open(app, "order-fulfilment", "order-A-20417")
		app.WaitFor("id:answer", wait)
		press(app, "id:step-waitForEvent-wait for packing-1")
		app.WaitFor("id:step-about", wait)
	}
}

func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	t.Run("workflow", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		app.WaitFor("id:workflow-onboarding", wait)
		shot(app, "workflows")
		open(app, "order-fulfilment")
		app.WaitFor("id:instance-order-A-20398", wait)
		app.WaitFor("text:/Kept/", wait)
		shot(app, "instances")
		press(app, "id:start")
		fill(app, "id:start-params", `{"order":"A-20420"`)
		shot(app, "start")
		press(app, "id:start-form-cancel")
		press(app, "id:tab-versions")
		app.WaitFor("id:workflow-page >> text:Current", wait)
		shot(app, "versions")
		press(app, "id:workflow-page >> text:Current")
		shot(app, "version")
		press(app, "id:version-info-close")
		press(app, "id:tab-details")
		app.WaitFor("id:limits", wait)
		shot(app, "details")
	})
	t.Run("instance", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(app, "order-fulfilment", "order-A-20405")
		shot(app, "errored")
		press(app, "id:step-step-charge card-1")
		app.WaitFor("id:step-error", wait)
		shot(app, "step-errored")
		press(app, "id:step-page >> label:Back")
		press(app, "id:instance-page >> label:Back")
		press(app, "id:instance-order-A-20398")
		app.WaitFor("id:tab-steps", wait)
		shot(app, "complete")
		press(app, "id:step-step-plan picking-1")
		app.WaitFor("id:step-output", wait)
		shot(app, "step")
		press(app, "id:step-page >> label:Back")
		press(app, "id:tab-data")
		app.WaitFor("id:params", wait)
		shot(app, "data")
		press(app, "id:instance-page >> label:Back")
		press(app, "id:instance-order-A-20417")
		app.WaitFor("id:answer", wait)
		shot(app, "waiting")
		app.Press("id:instance-page >> id:more")
		app.WaitFor("id:terminate", wait)
		shot(app, "menu")
		press(app, "id:terminate")
		shot(app, "terminate")
		press(app, "id:confirm-cancel")
		press(app, "id:answer")
		shot(app, "event")
	})
	t.Run("phone", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		app.WaitFor("id:workflow-onboarding", wait)
		shot(app, "phone-workflows")
		open(app, "order-fulfilment")
		app.WaitFor("id:instance-order-A-20398", wait)
		app.WaitFor("text:/Kept/", wait)
		shot(app, "phone-instances")
		press(app, "id:instance-order-A-20417")
		app.WaitFor("id:answer", wait)
		shot(app, "phone-instance")
		press(app, "id:step-step-reserve stock-1")
		app.WaitFor("id:step-output", wait)
		shot(app, "phone-step")
	})
	t.Run("chinese", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Locale = "zh-Hans" })
		open(app, "order-fulfilment")
		app.WaitFor("id:instance-order-A-20398", wait)
		app.WaitFor("text:/保留/", wait)
		shot(app, "chinese-instances")
		press(app, "id:instance-order-A-20405")
		app.WaitFor("id:error", wait)
		shot(app, "chinese-instance")
		press(app, "id:step-step-charge card-1")
		app.WaitFor("id:step-error", wait)
		shot(app, "chinese-step")
	})
	t.Run("dark", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Dark = true })
		app.WaitFor("id:workflow-onboarding", wait)
		shot(app, "dark-workflows")
		open(app, "order-fulfilment", "order-A-20398")
		shot(app, "dark-instance")
		press(app, "id:step-step-plan picking-1")
		app.WaitFor("id:step-output", wait)
		shot(app, "dark-step")
	})
}
