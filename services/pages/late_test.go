package pages_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
)

const wait = 5 * time.Second

func startLate(t *testing.T, s *late.Server) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return pages.View{Session: s.Session(), AccountID: cftest.AccountID, Project: "acme-docs"}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestDomainDuringRefresh checks a domain again while an answer from before that is on its way.
func TestDomainDuringRefresh(t *testing.T) {
	const problem = "text:CNAME record not set."
	s := late.New(cftest.Demo())
	app := startLate(t, s)
	app.WaitFor("id:tabs", wait)
	app.Press("text:Domains")
	app.WaitFor("id:domain-handbook.example.net", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/domains")
	app.Press("id:refresh")
	old.Given()
	app.Press("id:domain-handbook.example.net")
	app.WaitFor(problem, wait)
	app.Press("id:domain-retry")
	app.WaitForGone(problem, wait)
	old.Arrive()
	app.Press("id:domain-info-close")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:domain-handbook.example.net")
	app.WaitFor("id:domain-info", wait)
	if app.Exists(problem) {
		t.Fatal("the older answer shows the domain as it was before")
	}
}

// TestLogDuringRefresh follows a build to its end while a log from its beginning is on its way, which nothing would replace after that.
func TestLogDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	app := startLate(t, s)
	app.WaitFor("id:deploy", wait)
	app.Press("id:deploy")
	app.WaitFor("id:deploy-form", wait)
	app.Press("id:deploy-form-submit")
	app.WaitFor("id:deployment-page", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:deployment-page >> id:refresh") })
	old := s.Hold(http.MethodGet, "/history/logs")
	app.Press("id:deployment-page >> id:refresh")
	old.Given()
	app.WaitUntil(wait, func() bool {
		app.Advance(3 * time.Second)
		return app.Exists("id:stage-deploy-success")
	})
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:deployment-page >> id:refresh") })
	app.WaitFor("text:Success: Your site was deployed!", wait)
}

// TestDeleteDuringPoll deletes a deployment while the list's own question from before that is still out, whose answer must not list it again.
func TestDeleteDuringPoll(t *testing.T) {
	s := late.New(cftest.Demo())
	if _, err := pages.NewClient(s.Server.Session()).Deploy(t.Context(), cftest.AccountID, "acme-docs", "main"); err != nil {
		t.Fatal(err)
	}
	preview := row(t, s.Server, 2)
	app := startLate(t, s)
	app.WaitFor(preview, wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/deployments")
	app.Advance(10 * time.Second)
	old.Given()
	app.Press(preview)
	app.WaitFor("id:message", wait)
	app.WaitFor("label:More", wait)
	app.Press("label:More")
	app.Press("id:delete-deployment")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:deployment-page", wait)
	app.WaitForGone(preview, wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old.Arrive()
	for range 20 {
		time.Sleep(5 * time.Millisecond)
		app.Settle()
		if app.Exists(preview) {
			t.Fatal("the older answer lists the deployment again")
		}
	}
}
