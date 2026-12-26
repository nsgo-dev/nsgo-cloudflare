package workers_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

const subdomainPath = "/accounts/" + account + "/workers/subdomain"

func TestChangeSubdomain(t *testing.T) {
	name := func(c *workers.Client) string {
		t.Helper()
		dev, err := c.WorkersDev(t.Context(), account, "acme-api")
		if err != nil {
			t.Fatal(err)
		}
		return dev.Subdomain
	}
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	if err := c.ChangeSubdomain(t.Context(), account, "acme-labs", "acme"); err != nil || name(c) != "acme" {
		t.Errorf("ChangeSubdomain = %v, the name is %q", err, name(c))
	}
	if n := len(sent(s, "DELETE "+subdomainPath)); n != 1 {
		t.Errorf("%d deletions", n)
	}
	if err := c.ChangeSubdomain(t.Context(), account, "acme-labs", "other"); !errors.Is(err, workers.ErrSubdomainChanged) {
		t.Errorf("a change of a name that is gone = %v", err)
	}
	// A name of another account costs nothing.
	if err := c.ChangeSubdomain(t.Context(), account, "acme", "example"); err == nil || len(sent(s, "DELETE "+subdomainPath)) != 1 || name(c) != "acme" {
		t.Errorf("a change to a taken name = %v", err)
	}

	// Should Cloudflare replace a name, nothing is deleted.
	s = cftest.Demo()
	s.Handle("PUT /accounts/{account}/workers/subdomain", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"subdomain": "acme"})
	})
	if err := workers.NewClient(s.Session()).ChangeSubdomain(t.Context(), account, "acme-labs", "acme"); err != nil || len(sent(s, "DELETE "+subdomainPath)) != 0 {
		t.Errorf("a replacement = %v", err)
	}

	// Refused after the deletion, the old name comes back.
	puts := func(refuse func(call int) bool) *faulty.Server {
		s, calls := faulty.New(cftest.Demo()), 0
		s.Fail(func(r *http.Request) bool {
			if r.Method != http.MethodPut || !strings.HasSuffix(r.URL.Path, subdomainPath) {
				return false
			}
			calls++
			return refuse(calls)
		}, faulty.Refused(http.StatusBadRequest, 10031, "Unavailable."))
		return s
	}
	c = workers.NewClient(puts(func(call int) bool { return call == 2 }).Session())
	if err := c.ChangeSubdomain(t.Context(), account, "acme-labs", "acme"); err == nil || errors.Is(err, workers.ErrSubdomainLost) || name(c) != "acme-labs" {
		t.Errorf("a refusal after the deletion = %v, the name is %q", err, name(c))
	}
	c = workers.NewClient(puts(func(call int) bool { return call > 1 }).Session())
	if err := c.ChangeSubdomain(t.Context(), account, "acme-labs", "acme"); !errors.Is(err, workers.ErrSubdomainLost) {
		t.Errorf("a refusal of both names = %v", err)
	}

	for name, valid := range map[string]bool{"acme": true, "a": true, "acme-2": true, "": false, "-acme": false, "acme-": false, "Acme": false, "ac.me": false, strings.Repeat("a", 64): false} {
		if workers.ValidSubdomain(name) != valid {
			t.Errorf("ValidSubdomain(%q) = %v", name, !valid)
		}
	}
}

func TestChangeSubdomainForm(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "acme-api", "triggers")
		app.WaitFor("id:change-subdomain", wait)
		app.Press("id:change-subdomain")
		app.WaitFor("text:/on acme-labs.workers.dev stop working/", wait)
		for _, name := range []string{"acme-labs", "-acme"} {
			app.Type("id:subdomain-name", name)
			if app.Enabled("id:subdomain-form-submit") {
				t.Errorf("%q can be sent", name)
			}
			app.Clear("id:subdomain-name")
		}
		app.Type("id:subdomain-name", "example")
		app.Press("id:subdomain-form-submit")
		app.WaitFor("text:/This subdomain is unavailable/", wait)
		app.Clear("id:subdomain-name")
		app.Type("id:subdomain-name", "acme")
		app.WaitFor("id:subdomain-form >> text:acme-api.acme.workers.dev", wait)
		app.Press("id:subdomain-form-submit")
		app.WaitForGone("id:subdomain-form", wait)
		app.WaitFor("id:dev >> text:acme-api.acme.workers.dev", wait)
	}
}

func TestLookSubdomain(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 960, "phone-": 360} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "acme-api", "triggers")
		app.WaitFor("id:change-subdomain", wait)
		app.Advance(time.Second)
		app.Screenshot(prefix + "subdomain")
		app.Press("id:change-subdomain")
		app.Type("id:subdomain-name", "acme")
		app.Advance(time.Second)
		app.Screenshot(prefix + "change-subdomain")
	}
}

// TestSubdomainLostEmpty takes an answer with an empty name for none.
func TestSubdomainLostEmpty(t *testing.T) {
	s, puts, gone := faulty.New(cftest.Demo()), 0, false
	s.Fail(func(r *http.Request) bool {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, subdomainPath) {
			puts++
			gone = puts > 1
			return gone
		}
		return false
	}, faulty.Refused(http.StatusBadRequest, 10031, "Unavailable."))
	s.Fail(func(r *http.Request) bool {
		return gone && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, subdomainPath)
	},
		faulty.Answer(http.StatusOK, "application/json", `{"success":true,"errors":[],"messages":[],"result":{"subdomain":""}}`))
	if err := workers.NewClient(s.Session()).ChangeSubdomain(t.Context(), account, "acme-labs", "acme"); !errors.Is(err, workers.ErrSubdomainLost) {
		t.Errorf("a refusal of both names = %v", err)
	}
}

// TestRenameReloadsPreviews loads the previews again, whose addresses have the name.
func TestRenameReloadsPreviews(t *testing.T) {
	s := cftest.Demo()
	app := openPreviews(t, s, 900)
	app.WaitFor("text:fix/burst-limit", wait)
	app.Press("label:Back")
	app.WaitForGone("id:previews >> text:fix/burst-limit", wait)
	app.Press("id:tab-triggers")
	app.WaitFor("id:change-subdomain", wait)
	loads := func() int { return len(sent(s, "GET /accounts/"+account+"/workers/workers/acme-api/previews")) }
	before := loads()
	app.Press("id:change-subdomain")
	app.WaitFor("id:subdomain-name", wait)
	app.Type("id:subdomain-name", "acme")
	app.Press("id:subdomain-form-submit")
	app.WaitForGone("id:subdomain-form", wait)
	app.WaitUntil(wait, func() bool { return loads() > before })
}
