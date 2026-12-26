package turnstile_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
)

// events answers the query for a widget's challenges with body, the accounts' part of it.
func events(s *cftest.Server, body string) {
	s.HandleGraphQL("turnstileAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":`+body+`}}}`))
	})
}

func TestSolves(t *testing.T) {
	s := cftest.Demo()
	c := turnstile.NewClient(s.Session())
	events(s, `[{"events":[{"count":200,"dimensions":{"eventType":"challenge_issued"}},{"count":30,"dimensions":{"eventType":"challenge_interactive_solved"}},{"count":120,"dimensions":{"eventType":"challenge_non_interactive_solved"}},
		{"count":100,"dimensions":{"eventType":"challenge_non_interactive_siteverify_solved"}},{"count":20,"dimensions":{"eventType":"challenge_interactive_siteverify_solved"}},{"count":1,"dimensions":{"eventType":"challenge_clearance_siteverify_solved"}},
		{"count":3,"dimensions":{"eventType":"challenge_siteverify_failed_double_redemption"}},{"count":2,"dimensions":{"eventType":"challenge_siteverify_ratelimited"}},{"count":9,"dimensions":{"eventType":"something_new"}},{"count":4,"dimensions":null}]}]`)
	got, err := c.Solves(t.Context(), cftest.AccountID, "0x4")
	if want := (turnstile.Solves{Issued: 200, Interactive: 30, NonInteractive: 120, Accepted: 121, Refused: 5}); err != nil || got != want || got.Rate() != 0.75 {
		t.Errorf("Solves = %+v, %v, want %+v", got, err, want)
	}
	// The numbers are of a sample: more can be solved than were shown.
	if r := (turnstile.Solves{Issued: 10, Interactive: 11}).Rate(); r != 1 {
		t.Errorf("Rate = %v", r)
	}
	events(s, `[{"events":null}]`)
	if got, err := c.Solves(t.Context(), cftest.AccountID, "0x4"); err != nil || got != (turnstile.Solves{}) || got.Rate() != 0 {
		t.Errorf("Solves without events = %+v, %v", got, err)
	}
	events(s, `[]`)
	if _, err := c.Solves(t.Context(), cftest.AccountID, "0x4"); err == nil {
		t.Error("an account without analytics counts as one without visitors")
	}
}

// TestSolvesPeriod asks for no more than the Free plan keeps, whose limit has moved on by the time the question arrives.
func TestSolvesPeriod(t *testing.T) {
	s := cftest.Demo()
	var from time.Time
	s.HandleGraphQL("turnstileAdaptiveGroups", func(r *cftest.Request) cftest.Response {
		var in struct{ Variables struct{ From time.Time } }
		r.Decode(&in)
		from = in.Variables.From
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{"events":[]}]}}}`))
	})
	if _, err := turnstile.NewClient(s.Session()).Solves(t.Context(), cftest.AccountID, "0x4"); err != nil {
		t.Fatal(err)
	}
	if ago := time.Since(from); ago >= turnstile.SolvesDays*24*time.Hour || ago < turnstile.SolvesDays*24*time.Hour-time.Hour {
		t.Errorf("it asks for the last %v", ago)
	}
}

// TestSolvesSection shows the numbers of a widget, and the widget itself where they cannot be read.
func TestSolvesSection(t *testing.T) {
	const wait = 5 * time.Second
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width, false)
		app.WaitFor("text:Sign in", wait)
		app.Press("text:Sign in")
		app.WaitFor("id:issued >> text:18,420", wait)
		app.Find("id:solve-rate >> text:90%")
		app.Find("id:refused >> text:214")
	}
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("text:Checkout", wait)
	app.Press("text:Checkout")
	app.WaitFor("id:solve-rate >> text:—", wait)

	s := cftest.Demo()
	s.HandleGraphQL("turnstileAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = start(t, s, 900, false)
	app.WaitFor("text:Checkout", wait)
	app.Press("text:Checkout")
	app.WaitFor("id:solves >> id:retry", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:reveal") })
}

func TestLookSolves(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 360} {
		app := start(t, cftest.Demo(), width, false)
		app.WaitFor("text:Sign in", 5*time.Second)
		app.Press("text:Sign in")
		app.WaitFor("id:issued", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(prefix + "solves")
	}
}
