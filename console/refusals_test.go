package console_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// startRefused is a console of services on s, which refuses every request of theirs until rule stops.
func startRefused(t *testing.T, width core.Points, locale string, services []console.Service) (app *nsgotest.App, s *faulty.Server, rule *faulty.Rule) {
	t.Helper()
	s = faulty.New(cftest.Demo())
	rule = s.Fail(faulty.Every, faulty.Refused(http.StatusForbidden, session.CodeAuthentication, "Authentication error"))
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return console.View{Session: s.Session(option.WithMaxRetries(0)), Services: services}
	}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale})), s, rule
}

// unlisted are the permissions of the services whose token has to be given them by hand, since the form has no key for them.
var unlisted = map[string]string{
	"containers": "Containers",
	"vpc":        "Connectivity Directory",
	"flagship":   "Flagship",
	"browser":    "Browser Rendering",
	"urlscanner": "URL Scanner",
	"realtime":   "Realtime",
	"k2":         "K2 Config",
	"pipelines":  "Workers Pipelines, Workers R2 Storage",
}

// TestRefusedServices marks every service that Cloudflare refuses, with what it needs on its page, and none that was not opened. The mark goes once the service loads.
func TestRefusedServices(t *testing.T) {
	headless(t)
	for _, s := range console.Services() {
		if s.ID == "home" {
			// Its parts are of other services, and each says so where it stands.
			continue
		}
		t.Run(s.ID, func(t *testing.T) {
			t.Parallel()
			other := "queues"
			if s.ID == other {
				other = "pages"
			}
			// The first is open from the start.
			app, _, rule := startRefused(t, 1000, "en-US", append([]console.Service{s}, chosen(other)...))
			app.WaitFor("id:refused-"+s.ID, wait)
			if app.Exists("id:refused-" + other) {
				t.Errorf("%s is marked, and was not opened", other)
			}
			app.WaitFor("id:edit-token", wait)
			// These two say in their own words what they need.
			if says := app.Exists("id:needs") || app.Exists("id:locked"); says != (len(s.Permissions) > 0 || unlisted[s.ID] != "") {
				t.Errorf("it says which permissions it needs: %v", says)
			}
			if name := unlisted[s.ID]; name != "" && !app.Exists("text:Permissions used here: "+name) {
				t.Errorf("it does not say that it needs %s", name)
			}
			walk(app, "id:service-"+other)
			app.WaitFor("id:refused-"+other, wait)
			rule.Stop()
			walk(app, "id:service-"+s.ID)
			app.WaitForGone("id:refused-"+s.ID, wait)
			if !app.Exists("id:refused-" + other) {
				t.Errorf("%s is no longer marked, and was not asked again", other)
			}
		})
	}
}

// TestRefusedPart leaves a service unmarked that shows its list, whatever a page in it lacks, which that page says.
func TestRefusedPart(t *testing.T) {
	app, s, rule := startRefused(t, 1000, "en-US", chosen("zones"))
	rule.Stop()
	app.WaitUntil(wait, func() bool {
		if app.Exists("id:retry") {
			app.Press("id:retry")
			return false
		}
		return app.Exists("text:example.com")
	})
	rule = s.Fail(func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/dns_records") }, faulty.Refused(http.StatusForbidden, session.CodeAuthentication, "Authentication error"))
	walk(app, "text:example.com", "below id:page-dns")
	app.WaitFor("text:Permissions used here: DNS", wait)
	if app.Exists("id:refused-zones") {
		t.Error("the websites are marked for want of the permission for DNS")
	}
	// Any other failure is not about permissions.
	rule.Stop()
	s.Fail(func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/dns_records") }, faulty.Refused(http.StatusInternalServerError, 10001, "Internal failure"))
	app.Press("id:retry")
	app.WaitFor("text:/Internal failure/", wait)
	if app.Exists("id:needs") || app.Exists("id:edit-token") {
		t.Error("a failure of Cloudflare's leads to the token")
	}
}

// TestEditToken opens the tokens of whoever owns the one in use.
func TestEditToken(t *testing.T) {
	for owner, want := range map[string]string{"user": "/profile/api-tokens", "account": cftest.AccountID + "/api-tokens"} {
		t.Run(owner, func(t *testing.T) {
			s := faulty.New(cftest.Demo())
			refuse := faulty.Refused(http.StatusForbidden, session.CodeAuthentication, "Authentication error")
			s.Fail(faulty.At("GET", "/queues"), refuse)
			if owner == "account" {
				s.Fail(faulty.At("GET", "/user/tokens/verify"), refuse)
				s.Fail(faulty.At("GET", "/accounts/"+cftest.AccountID+"/tokens/verify"), faulty.Answer(http.StatusOK, "application/json", `{"success":true,"errors":[],"messages":[],"result":{"id":"9d2b7c41f0e84a5b8c3d6e7f1a2b3c4d","status":"active"}}`))
			}
			app := start(t, 360, console.View{Session: s.Session(option.WithMaxRetries(0)), Services: chosen("queues")})
			walk(app, "id:service-queues", "id:edit-token")
			app.WaitUntil(wait, func() bool { return len(app.OpenedURLs) == 1 })
			if got := app.OpenedURLs[0]; !strings.HasSuffix(got, want) {
				t.Errorf("it opens %s", got)
			}
			for _, id := range []string{"id:needs", "id:edit-token", "id:retry"} {
				if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
					t.Errorf("%s is outside a phone's window: %+v", id, b)
				}
			}
			// The way back shows the mark in the list.
			walk(app, "id:leave")
			app.WaitFor("label:No permission", wait)
		})
	}
}

// TestLookRefused saves how a service without its permission looks, and its mark beside the others.
func TestLookRefused(t *testing.T) {
	for _, c := range []struct {
		width  core.Points
		locale string
	}{{1000, "en-US"}, {360, "en-US"}, {1000, "zh-Hans-CN"}} {
		app, _, _ := startRefused(t, c.width, c.locale, console.Services())
		for _, id := range []string{"queues", "workers"} {
			walk(app, "id:service-"+id)
			app.WaitFor("id:needs", wait)
			app.Advance(time.Second)
			if c.width < 720 && id == "workers" {
				app.Screenshot(fmt.Sprintf("refused-page-%v", c.width))
			}
			if c.width < 720 {
				walk(app, "id:leave")
				app.Advance(time.Second)
			}
		}
		app.Screenshot(fmt.Sprintf("refused-%v-%s", c.width, c.locale))
	}
}
