package workflows_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const account = cftest.AccountID

func client() (*workflows.Client, *cftest.Server) {
	s := cftest.Demo()
	return workflows.NewClient(s.Session()), s
}

// step is the one called name in an instance's log.
func step(t *testing.T, d workflows.Details, name string) workflows.Step {
	t.Helper()
	i := slices.IndexFunc(d.Steps, func(s workflows.Step) bool { return s.Name == name && s.Type != workflows.StepRollback })
	if i < 0 {
		t.Fatalf("no step %s in %+v", name, d.Steps)
	}
	return d.Steps[i]
}

func instance(t *testing.T, c *workflows.Client, workflow, id string) workflows.Details {
	t.Helper()
	d, err := c.Instance(t.Context(), account, workflow, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWorkflows(t *testing.T) {
	c, _ := client()
	ctx := t.Context()
	list, err := c.List(ctx, account)
	if err != nil || len(list) != 5 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	w, err := c.Get(ctx, account, "order-fulfilment")
	if err != nil || w.Script != "acme-api" || w.Class != "OrderFulfilment" || w.Instances[workflows.Running] != 1 || w.Instances[workflows.Complete] != 1 || w.Triggered.IsZero() || w.ID != list[0].ID {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	if w, err = c.Get(ctx, account, "weekly-digest"); err != nil || len(w.Schedules) != 2 || w.Schedules[0].Cron != "0 6 * * MON" || w.Schedules[0].Next.Before(time.Now()) || w.Schedules[0].Next.UTC().Weekday() != time.Monday {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	if w, err = c.Get(ctx, account, "legacy-import"); err != nil || !w.ScriptDeleted || !w.Triggered.IsZero() {
		t.Fatalf("Get = %+v, %v", w, err)
	}
	if err := c.Delete(ctx, account, "legacy-import"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, account, "legacy-import"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Get after Delete: %v", err)
	}
	if err := c.Delete(ctx, account, "legacy-import"); err != nil {
		t.Fatalf("deleting what is gone: %v", err)
	}
}

// TestListPages reads more workflows and versions than a page has.
func TestListPages(t *testing.T) {
	s := cftest.New()
	many := make([]map[string]any, 230)
	for i := range many {
		many[i] = map[string]any{"id": fmt.Sprint("w", i), "name": fmt.Sprint("w", i), "class_name": "W", "script_name": "s", "instances": map[string]int{}, "language": "python", "created_on": "2026-12-01T09:30:00.000Z", "modified_on": "2026-12-01T09:30:00.000Z", "triggered_on": nil}
	}
	s.Handle("GET /accounts/{account}/workflows", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	c := workflows.NewClient(s.Session())
	if list, err := c.List(t.Context(), account); err != nil || len(list) != len(many) {
		t.Fatalf("List returned %d, %v", len(list), err)
	}
	if list, err := c.Versions(t.Context(), account, "w"); err != nil || len(list) != len(many) || list[0].Language != "python" {
		t.Fatalf("Versions returned %d, %v", len(list), err)
	}
}

func TestInstances(t *testing.T) {
	c, s := client()
	ctx := t.Context()
	seen := map[string]bool{}
	next, pages := "", 0
	for {
		list, more, err := c.Instances(ctx, account, "image-pipeline", "", next)
		if err != nil {
			t.Fatal(err)
		}
		if pages == 0 {
			if list[0].Created.Before(list[1].Created) || list[0].Source != workflows.SourceEvent || list[0].Event != "object-created" || list[0].Ended.IsZero() {
				t.Fatalf("the newest are %+v", list[:2])
			}
			// One started meanwhile moves nothing.
			if _, err := c.Start(ctx, account, "image-pipeline", "", ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, one := range list {
			if seen[one.ID] {
				t.Fatalf("%s came twice", one.ID)
			}
			seen[one.ID] = true
		}
		pages++
		if next = more; next == "" {
			break
		}
	}
	if pages != 3 || len(seen) != 130 {
		t.Fatalf("%d instances on %d pages", len(seen), pages)
	}
	list, next, err := c.Instances(ctx, account, "image-pipeline", workflows.Errored, "")
	if err != nil || next != "" || len(list) != 5 || slices.ContainsFunc(list, func(i workflows.Instance) bool { return i.Status != workflows.Errored }) {
		t.Fatalf("the errored ones are %+v, %q, %v", list, next, err)
	}
	for _, r := range s.Requests() {
		if strings.Contains(r, "cursor=") && strings.Contains(r, "&page=") {
			t.Fatalf("both a cursor and a page: %s", r)
		}
	}
}

// TestInstancePages reads pages by number where an answer has no cursor, and stops where it repeats one.
func TestInstancePages(t *testing.T) {
	one := map[string]any{"id": "a", "status": "running", "started_on": nil}
	s := cftest.New()
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances", func(r *cftest.Request) cftest.Response {
		return cftest.Page(&cftest.Request{Request: r.Request}, slices.Repeat([]map[string]any{one}, 60))
	})
	c := workflows.NewClient(s.Session())
	if _, next, err := c.Instances(t.Context(), account, "w", "", ""); err != nil || next != "cursor=50" {
		t.Fatalf("next is %q, %v", next, err)
	}
	info := `{"page":1,"per_page":50,"total_pages":2}`
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":[{"id":"a","status":"running"}],"result_info":`+info+`}`))
	})
	_, next, err := c.Instances(t.Context(), account, "w", "", "")
	if err != nil || next != "page=2" {
		t.Fatalf("next is %q, %v", next, err)
	}
	if _, next, err = c.Instances(t.Context(), account, "w", "", next); err != nil || next != "" {
		t.Fatalf("after the last page comes %q, %v", next, err)
	}
	info = `{"cursor":"x"}`
	if _, next, err = c.Instances(t.Context(), account, "w", "", "cursor=x"); err != nil || next != "" {
		t.Fatalf("after the same cursor comes %q, %v", next, err)
	}
}

func TestDetails(t *testing.T) {
	c, s := client()
	d := instance(t, c, "order-fulfilment", "order-A-20405")
	if d.Status != workflows.Errored || d.Error.String() != "PaymentError: The card was declined: insufficient_funds" || d.Rollback == nil || d.Rollback.Failed || !strings.Contains(d.Params, "A-20405") || d.Output != "" || d.End.IsZero() {
		t.Fatalf("Instance = %+v", d)
	}
	charge := step(t, d, "charge card-1")
	if !charge.Done || !charge.Failed || len(charge.Attempts) != 4 || charge.Attempts[0].Error.Name != "TimeoutError" || charge.Retry == nil || *charge.Retry != (workflows.Retry{Limit: 3, Delay: "10 seconds", Timeout: "30 seconds", Backoff: "exponential"}) {
		t.Fatalf("the step is %+v", charge)
	}
	if last := d.Steps[len(d.Steps)-1]; last.Type != workflows.StepRollback || !last.Done || last.Failed || last.CanRestart() {
		t.Fatalf("the rollback is %+v", last)
	}
	d = instance(t, c, "order-fulfilment", "order-A-20417")
	if waiting := step(t, d, "wait for packing-1"); d.Status != workflows.Waiting || waiting.Done || waiting.Event != "order-packed" || waiting.End.Before(time.Now()) {
		t.Fatalf("the wait is %+v", waiting)
	}
	if !step(t, d, "charge card-1").Sensitive {
		t.Fatal("the hidden output does not say so")
	}
	if d = instance(t, c, "order-fulfilment", "order-A-20409"); d.Steps[1].Type != workflows.StepTermination || d.Steps[1].Source != workflows.SourceAPI {
		t.Fatalf("the termination is %+v", d.Steps[1])
	}
	// The ID of a cron's instance has slashes and stars, and its output is a number.
	list, _, err := c.Instances(t.Context(), account, "weekly-digest", "", "")
	if err != nil || len(list) != 1 || !strings.Contains(list[0].ID, "*/30 ") {
		t.Fatalf("Instances = %+v, %v", list, err)
	}
	if d = instance(t, c, "weekly-digest", list[0].ID); d.Cron != "*/30 9-17 * * *" || d.Scheduled.IsZero() || d.Output != "4210" || d.Source != workflows.SourceCron {
		t.Fatalf("Instance = %+v", d)
	}
	if _, err := c.Restart(t.Context(), account, "weekly-digest", list[0].ID, nil); err != nil {
		t.Fatalf("Restart = %v after %v", err, s.Requests())
	}
	if _, err := c.Instance(t.Context(), account, "weekly-digest", "none"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("an instance that is not there: %v", err)
	}
}

func TestStepOutput(t *testing.T) {
	c, _ := client()
	ctx := t.Context()
	d := instance(t, c, "order-fulfilment", "order-A-20398")
	picking := step(t, d, "plan picking-1")
	out, err := c.StepOutput(ctx, account, "order-fulfilment", d.ID, picking)
	if err != nil || out.Stream || len(out.Data) <= len(picking.Output) || !strings.HasSuffix(string(out.Data), "]}") {
		t.Fatalf("StepOutput = %d bytes for %d in the log, %v", len(out.Data), len(picking.Output), err)
	}
	if out, err = c.StepOutput(ctx, account, "order-fulfilment", d.ID, step(t, d, "print label-1")); err != nil || !out.Stream || !strings.HasPrefix(string(out.Data), "%PDF") {
		t.Fatalf("StepOutput = %+v, %v", out, err)
	}
	if out, err = c.StepOutput(ctx, account, "order-fulfilment", d.ID, step(t, d, "wait for packing-1")); err != nil || !strings.Contains(string(out.Data), `"weight":2.4`) {
		t.Fatalf("StepOutput = %s, %v", out.Data, err)
	}
	if out, err = c.StepOutput(ctx, account, "order-fulfilment", d.ID, step(t, d, "send confirmation-2")); err != nil || string(out.Data) != "queued as msg_7703" {
		t.Fatalf("StepOutput = %s, %v", out.Data, err)
	}
	if _, err = c.StepOutput(ctx, account, "order-fulfilment", d.ID, workflows.Step{Type: workflows.StepDo, Name: "gone-1"}); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("the output of a step that is gone: %v", err)
	}
}

// TestLargeStream stops reading a stream that does not fit in memory.
func TestLargeStream(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/workflows/{workflow}/instances/{instance}/step", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/octet-stream", make([]byte, workflows.MaxStream+10))
	})
	out, err := workflows.NewClient(s.Session()).StepOutput(t.Context(), account, "w", "i", workflows.Step{Type: workflows.StepDo, Name: "a-1"})
	if err != nil || !out.Cut || len(out.Data) != workflows.MaxStream {
		t.Fatalf("StepOutput = %d bytes, %v, %v", len(out.Data), out.Cut, err)
	}
}

func TestStart(t *testing.T) {
	c, s := client()
	ctx := t.Context()
	made, err := c.Start(ctx, account, "order-fulfilment", "order-1", `{"order":"A-1"}`)
	if err != nil || made.ID != "order-1" || made.Status != workflows.Queued || made.Source != workflows.SourceAPI {
		t.Fatalf("Start = %+v, %v", made, err)
	}
	if _, err := c.Start(ctx, account, "order-fulfilment", "order-1", ""); !workflows.IsTaken(err) {
		t.Fatalf("a second one with the ID: %v", err)
	}
	if made, err = c.Start(ctx, account, "order-fulfilment", "", ""); err != nil || made.ID == "" {
		t.Fatalf("Start without an ID = %+v, %v", made, err)
	}
	var raw struct{ Params struct{ Order string } }
	if err := s.Session().JSON(ctx, "GET", "accounts/"+account+"/workflows/order-fulfilment/instances/order-1", nil, nil, &raw); err != nil || raw.Params.Order != "A-1" {
		t.Fatalf("the Worker gets %+v, %v", raw, err)
	}
	if d := instance(t, c, "order-fulfilment", "order-1"); d.Params != `{"order":"A-1"}` {
		t.Fatalf("its parameters are %s", d.Params)
	}
	// It runs up to the step that waits, and an event lets it end.
	for range 3 {
		instance(t, c, "order-fulfilment", "order-1")
	}
	if d := instance(t, c, "order-fulfilment", "order-1"); d.Status != workflows.Waiting {
		t.Fatalf("it is %s", d.Status)
	}
	if err := c.SendEvent(ctx, account, "order-fulfilment", "order-1", "order-packed", `{"boxes":2}`); err != nil {
		t.Fatal(err)
	}
	instance(t, c, "order-fulfilment", "order-1")
	d := instance(t, c, "order-fulfilment", "order-1")
	if d.Status != workflows.Complete || !strings.Contains(step(t, d, "wait for packing-1").Output, `"boxes":2`) || !strings.Contains(d.Output, "shipped") {
		t.Fatalf("Instance = %+v", d)
	}
	if err := c.SendEvent(ctx, account, "order-fulfilment", "order-1", "order-packed", ""); err == nil {
		t.Fatal("a finished instance took an event")
	}
	// A creation whose answer is lost is not sent again.
	fails := 0
	s.Handle("POST /accounts/{account}/workflows/{workflow}/instances", func(*cftest.Request) cftest.Response {
		fails++
		return cftest.Refuse(http.StatusInternalServerError, 10001, "workflows.api.error.internal_server")
	})
	if _, err := c.Start(ctx, account, "order-fulfilment", "", ""); err == nil || fails != 1 {
		t.Fatalf("sent %d times, %v", fails, err)
	}
}

func TestStatus(t *testing.T) {
	c, s := client()
	ctx := t.Context()
	const id = "order-A-20418"
	if now, err := c.Pause(ctx, account, "order-fulfilment", id); err != nil || now != workflows.WaitingForPause {
		t.Fatalf("Pause = %s, %v", now, err)
	}
	if d := instance(t, c, "order-fulfilment", id); d.Status != workflows.Paused {
		t.Fatalf("it is %s", d.Status)
	}
	if now, err := c.Resume(ctx, account, "order-fulfilment", id); err != nil || now != workflows.Running {
		t.Fatalf("Resume = %s, %v", now, err)
	}
	if now, err := c.Terminate(ctx, account, "order-fulfilment", id, true); err != nil || now != workflows.RollingBack {
		t.Fatalf("Terminate = %s, %v", now, err)
	}
	if d := instance(t, c, "order-fulfilment", id); d.Status != workflows.Terminated || d.Rollback == nil {
		t.Fatalf("it is %+v", d)
	}
	if _, err := c.Terminate(ctx, account, "order-fulfilment", id, false); err == nil {
		t.Fatal("a finished instance was terminated")
	}
	d := instance(t, c, "order-fulfilment", "order-A-20405")
	from := step(t, d, "charge card-1")
	if now, err := c.Restart(ctx, account, "order-fulfilment", d.ID, &from); err != nil || now != workflows.Queued {
		t.Fatalf("Restart = %s, %v", now, err)
	}
	if d = instance(t, c, "order-fulfilment", d.ID); d.Status != workflows.Running || len(d.Steps) != 2 || !d.Steps[0].Done || d.Steps[1].Done || d.Error != nil {
		t.Fatalf("after the restart it is %+v", d)
	}
	// What is sent, as the SDK has no type for it.
	var sent map[string]any
	s.Handle("PATCH /accounts/{account}/workflows/{workflow}/instances/{instance}/status", func(r *cftest.Request) cftest.Response {
		sent = nil
		r.Decode(&sent)
		return cftest.Result(map[string]any{"status": "queued"})
	})
	if _, err := c.Restart(ctx, account, "order-fulfilment", d.ID, &workflows.Step{Type: workflows.StepWait, Name: "wait-for-a-3"}); err != nil {
		t.Fatal(err)
	}
	if from := sent["from"].(map[string]any); from["name"] != "wait-for-a" || from["count"] != 3.0 || from["type"] != "waitForEvent" {
		t.Fatalf("sent %v", sent)
	}
}

func TestVersions(t *testing.T) {
	c, _ := client()
	list, err := c.Versions(t.Context(), account, "order-fulfilment")
	if err != nil || len(list) != 3 || list[0].Steps != 2000 || list[0].Concurrency != 50 || list[0].Retention != (workflows.Retention{Success: 3 * 24 * time.Hour, Error: 30 * 24 * time.Hour}) || list[1].Created.After(list[0].Created) {
		t.Fatalf("Versions = %+v, %v", list, err)
	}
	set, err := c.Retention(t.Context(), account)
	if err != nil || set.Success != 7*24*time.Hour {
		t.Fatalf("Retention = %+v, %v", set, err)
	}
	if got := (workflows.Retention{Error: time.Hour}).Or(set); got.Success != set.Success || got.Error != time.Hour {
		t.Fatalf("Or = %+v", got)
	}
}

func TestStatuses(t *testing.T) {
	for _, one := range []struct {
		status workflows.Status
		may    string
	}{
		{workflows.Queued, "pause terminate receive"},
		{workflows.Running, "pause terminate restart receive"},
		{workflows.Waiting, "pause terminate restart receive"},
		{workflows.WaitingForPause, "resume terminate receive"},
		{workflows.Paused, "resume terminate restart receive"},
		{workflows.RollingBack, "terminate"},
		{workflows.Complete, "restart"},
		{workflows.Errored, "restart"},
		{workflows.Terminated, "restart"},
		{"", ""},
	} {
		var may []string
		for _, do := range []struct {
			name string
			can  func() bool
		}{{"pause", one.status.CanPause}, {"resume", one.status.CanResume}, {"terminate", one.status.CanTerminate}, {"restart", one.status.CanRestart}, {"receive", one.status.CanReceive}} {
			if do.can() {
				may = append(may, do.name)
			}
		}
		if got := strings.Join(may, " "); got != one.may {
			t.Errorf("%s may %s, not %s", one.status, got, one.may)
		}
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{"order-1": true, "_a": true, "": false, "-a": false, "a b": false, "é": false, strings.Repeat("a", 100): true, strings.Repeat("a", 101): false} {
		if workflows.ValidID(id) != want {
			t.Errorf("ValidID(%q) = %v", id, !want)
		}
	}
}

// TestPaths checks the addresses the client builds itself: the fake's server mends a doubled slash, which Cloudflare refuses.
func TestPaths(t *testing.T) {
	c, s := client()
	ctx := t.Context()
	const id = "order-A-20418"
	_, _ = c.Retention(ctx, account)
	_, _, _ = c.Instances(ctx, account, "order-fulfilment", "", "")
	_ = instance(t, c, "order-fulfilment", id)
	_, _ = c.StepOutput(ctx, account, "order-fulfilment", id, workflows.Step{Type: workflows.StepDo, Name: "reserve stock-1"})
	_ = c.SendEvent(ctx, account, "order-fulfilment", id, "order-packed", "")
	_, _ = c.Pause(ctx, account, "order-fulfilment", id)
	at := "/accounts/" + account + "/workflows"
	one := at + "/order-fulfilment/instances/" + id
	want := []string{"GET " + at + "/settings", "GET " + at + "/order-fulfilment/instances?direction=desc&per_page=50", "GET " + one + "?order=asc", "GET " + one + "/step?name=reserve+stock-1&type=step", "POST " + one + "/events/order-packed", "PATCH " + one + "/status"}
	if got := s.Requests(); !slices.Equal(got, want) {
		t.Fatalf("sent\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRefusedWithOK takes an answer for the refusal it says it is, though its status is that of a success.
func TestRefusedWithOK(t *testing.T) {
	s := faulty.New(cftest.Demo())
	s.Fail(faulty.At(http.MethodGet, "/instances"), faulty.Answer(http.StatusOK, "application/json", `{"success":false,"errors":[{"code":10013,"message":"Not today"}],"messages":[],"result":null}`))
	if list, _, err := workflows.NewClient(s.Session()).Instances(t.Context(), account, "image-pipeline", "", ""); session.Message(err) != "Not today (10013)" {
		t.Fatalf("Instances = %v, %v", list, err)
	}
}
