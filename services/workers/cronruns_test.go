package workers_test

import (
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

// scheduled answers the runs of a script's cron triggers with those of the latest week.
func scheduled(s *cftest.Server, runs string) {
	s.HandleGraphQL("workersInvocationsScheduled", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{"w1":[],"w0":[`+runs+`]}]}}}`))
	})
}

func TestCronRuns(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	runs, err := c.CronRuns(ctx, account, "acme-api")
	if err != nil || len(runs) != 100 {
		t.Fatalf("%d runs, %v", len(runs), err)
	}
	if !slices.IsSortedFunc(runs, func(a, b workers.CronRun) int { return b.Started.Compare(a.Started) }) {
		t.Error("the newest are not first")
	}
	if r := runs[0]; r.Cron == "" || r.CPU < time.Millisecond || time.Since(r.Started) > time.Hour || r.Started.Before(r.Scheduled) || r.Status == "" {
		t.Errorf("the latest run = %+v", r)
	}
	if !slices.ContainsFunc(runs, workers.CronRun.Failed) || !slices.ContainsFunc(runs, func(r workers.CronRun) bool { return !r.Failed() }) {
		t.Error("the runs all end alike")
	}
	if runs, err := c.CronRuns(ctx, account, "auth"); err != nil || len(runs) != 0 {
		t.Errorf("a script without triggers: %d runs, %v", len(runs), err)
	}

	scheduled(s, `{"cron":"0 6 * * *","datetime":"2026-12-24T06:00:11Z","scheduledDatetime":"2026-12-24T06:00:00Z","status":"exceededResources","cpuTimeUs":1500}`)
	want := workers.CronRun{Cron: "0 6 * * *", Scheduled: time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC), Started: time.Date(2026, 12, 24, 6, 0, 11, 0, time.UTC), Status: "exceededResources", CPU: 1500 * time.Microsecond}
	if runs, err := c.CronRuns(ctx, account, "acme-api"); err != nil || len(runs) != 1 || runs[0] != want {
		t.Errorf("CronRuns = %+v, %v", runs, err)
	}
	s.HandleGraphQL("workersInvocationsScheduled", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := c.CronRuns(ctx, account, "acme-api"); session.KindOf(err) != session.KindForbidden {
		t.Errorf("a refusal: %v", err)
	}
}

// TestCronWeeks covers four weeks without a gap in queries of seven days, the most one may cover.
func TestCronWeeks(t *testing.T) {
	s := cftest.Demo()
	var asked struct {
		Query     string
		Variables map[string]string
	}
	s.HandleGraphQL("workersInvocationsScheduled", func(r *cftest.Request) cftest.Response {
		r.Decode(&asked)
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{}]}}}`))
	})
	if _, err := workers.NewClient(s.Session()).CronRuns(t.Context(), account, "acme-api"); err != nil {
		t.Fatal(err)
	}
	at := func(name string) time.Time {
		when, err := time.Parse(time.RFC3339, asked.Variables[name])
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	for i, name := range []string{"t1", "t2", "t3", "t4"} {
		if got := at("t0").Sub(at(name)); got != time.Duration(i+1)*7*24*time.Hour {
			t.Errorf("%s is %v before t0", name, got)
		}
		if !strings.Contains(asked.Query, "$"+name+": string") {
			t.Errorf("%s is not declared", name)
		}
	}
	if n := strings.Count(asked.Query, "workersInvocationsScheduled("); n != 4 {
		t.Errorf("%d queries", n)
	}
}

// openRuns opens the past runs of the script on show, which stand below what fits a small window.
func openRuns(app *nsgotest.App) {
	app.WaitFor("text:0 6 * * MON", wait)
	app.ScrollIntoView("id:show-runs")
	app.Press("id:show-runs")
}

func TestPastRuns(t *testing.T) {
	s := cftest.Demo()
	now := time.Now().UTC().Truncate(time.Minute)
	run := func(ago time.Duration, cron, status string) string {
		at := now.Add(-ago)
		return `{"cron":"` + cron + `","datetime":"` + at.Format(time.RFC3339) + `","scheduledDatetime":"` + at.Format(time.RFC3339) + `","status":"` + status + `","cpuTimeUs":2100}`
	}
	scheduled(s, strings.Join([]string{run(2*time.Hour, "*/30 * * * *", "scriptThrewException"), run(3*time.Hour, "*/30 * * * *", "success"), run(50*time.Hour, "0 6 * * MON", "success"), run(60*time.Hour, "0 6 * * MON", "somethingNew")}, ","))
	app := start(t, s, 900)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("text:/^Last run 2 .*ago: Exception$/", wait)
	app.WaitFor("text:/^Last run 2 .*ago: Succeeded$/", wait)
	if !app.Exists("label:/^\\*\\/30 \\* \\* \\* \\*, Last run .*Exception$/") {
		t.Error("a trigger is not read with its last run")
	}
	openRuns(app)
	app.WaitFor("id:past-runs >> id:past-run >> text:somethingNew", wait)
	for _, want := range []string{"text:Exception", "text:/CPU time 2.1 ms/"} {
		if !app.Exists("id:past-runs >> " + want) {
			t.Errorf("no %s among the past runs", want)
		}
	}
	app.Press("id:past-runs-close")
	app.WaitForGone("id:past-runs", wait)

	// One whose runs are over keeps them, and one that never had any has nothing to open.
	app = start(t, cftest.Demo(), 900)
	open(t, app, "auth", "triggers")
	app.WaitFor("id:add-cron", wait)
	app.Settle()
	if app.Exists("id:show-runs") {
		t.Error("a Worker without triggers has past runs")
	}
}

// TestPastRunsNone does not take what Cloudflare has not listed for what did not run.
func TestPastRunsNone(t *testing.T) {
	s := cftest.Demo()
	scheduled(s, "")
	app := start(t, s, 360)
	open(t, app, "acme-api", "triggers")
	openRuns(app)
	app.WaitFor("id:no-runs >> text:No runs listed for the last 4 weeks", wait)
	if app.Exists("text:/Last run/") {
		t.Error("a trigger has a last run that is not known")
	}
}

func TestPastRunsFailure(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("workersInvocationsScheduled", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	open(t, app, "acme-api", "triggers")
	// The triggers are there without their runs.
	openRuns(app)
	app.WaitFor("id:past-runs >> text:/lacks the permission/", wait)
	scheduled(s, "")
	app.Press("id:past-runs >> id:retry")
	app.WaitFor("id:no-runs", wait)
}

// TestPastRunsPhone keeps each run and the dialog's button within a narrow phone's window.
func TestPastRunsPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("text:/Last run/ >> nth=0", wait)
	openRuns(app)
	app.WaitFor("id:past-runs >> id:past-run >> nth=0", wait)
	app.Advance(time.Second)
	for _, selector := range []string{"id:past-runs >> id:past-run >> nth=0", "id:past-runs-close"} {
		if f := app.Find(selector).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 || f.Origin.Y+f.Size.Height > 760 {
			t.Errorf("%s is at %v", selector, f)
		}
	}
}

// TestLookPastRuns saves how past runs look; only a run on a platform draws.
func TestLookPastRuns(t *testing.T) {
	for name, width := range map[string]core.Points{"": 960, "phone-": 390} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "acme-api", "triggers")
		app.WaitFor("text:/Last run/ >> nth=0", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "cron-triggers")
		openRuns(app)
		app.WaitFor("id:past-runs >> id:past-run >> nth=0", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "dialog-past-runs")
	}
}
