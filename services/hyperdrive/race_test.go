package hyperdrive_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// late holds the first answer to a method and the end of a path back until the test lets it go. What it says is from when it was asked.
type late struct {
	*cftest.Server
	method, end string
	once        sync.Once
	asked, let  chan struct{}
}

func newLate(s *cftest.Server, method, end string) *late {
	return &late{Server: s, method: method, end: end, asked: make(chan struct{}), let: make(chan struct{})}
}

func (l *late) RoundTrip(r *http.Request) (*http.Response, error) {
	answer, err := l.Server.RoundTrip(r)
	if r.Method == l.method && strings.HasSuffix(r.URL.Path, l.end) {
		l.once.Do(func() {
			close(l.asked)
			select {
			case <-l.let:
			case <-r.Context().Done():
				answer, err = nil, r.Context().Err()
			}
		})
	}
	return answer, err
}

func (l *late) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: &http.Client{Transport: l}})
}

// TestSlowRefresh keeps what a restart answered over a refresh asked before it.
func TestSlowRefresh(t *testing.T) {
	s := cftest.Demo()
	l := newLate(s, http.MethodGet, find(t, hyperdrive.NewClient(s.Session()), "acme-billing").ID)
	app := show(t, l.session(), 900)
	app.WaitFor("text:acme-billing", wait)
	app.Press("text:acme-billing")
	app.WaitFor("id:config-page", wait)
	<-l.asked
	app.Press("id:more")
	app.WaitFor("id:restart", wait)
	app.Press("id:restart")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:restarted", wait)
	close(l.let)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if !app.Exists("id:restarted") {
		t.Fatal("the answer from before the restart replaced the one after it")
	}
}

// TestEditWaits opens the form with what the configuration itself says, never with a list that says less.
func TestEditWaits(t *testing.T) {
	s := cftest.Demo()
	id := find(t, hyperdrive.NewClient(s.Session()), "acme-catalog").ID
	s.Handle("GET "+configs, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []any{map[string]any{"id": id, "name": "acme-catalog", "origin": map[string]any{"scheme": "postgres"}, "caching": map[string]any{"disabled": false}}})
	})
	l := newLate(s, http.MethodGet, id)
	app := show(t, l.session(), 900)
	app.WaitFor("text:acme-catalog", wait)
	app.Press("text:acme-catalog")
	app.WaitFor("id:edit", wait)
	<-l.asked
	if app.Enabled("id:edit") {
		t.Fatal("the form can be opened before the configuration is read")
	}
	close(l.let)
	edit(t, app)
	if app.Exists("id:form-password") {
		t.Fatal("the form has the credentials Cloudflare keeps")
	}
}

// TestSavedWhileAsking takes the question about discarding away with the form, so that its answer cannot close the page under it.
func TestSavedWhileAsking(t *testing.T) {
	s := cftest.Demo()
	l := newLate(s, http.MethodPatch, find(t, hyperdrive.NewClient(s.Session()), "acme-orders").ID)
	app := show(t, l.session(), 900)
	open(t, app, "acme-orders")
	edit(t, app)
	retype(app, "id:form-limit", "30")
	app.Press("id:form-save")
	<-l.asked
	app.Press("label:Back")
	app.WaitFor("id:confirm", wait)
	close(l.let)
	app.WaitForGone("id:form", wait)
	app.WaitForGone("id:confirm", wait)
	app.WaitFor("id:limit >> text:30", wait)
}

// TestPasswordForAnother does not give a typed password to a database or a user somebody else set meanwhile.
func TestPasswordForAnother(t *testing.T) {
	for name, change := range map[string]func(*hyperdrive.Config){
		"host": func(c *hyperdrive.Config) { c.Origin.Host = "other.example.net" },
		"user": func(c *hyperdrive.Config) { c.User = "somebody" },
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			c := hyperdrive.NewClient(s.Session())
			app := start(t, s, 900)
			open(t, app, "acme-orders")
			edit(t, app)
			if _, err := c.Update(t.Context(), cftest.AccountID, find(t, c, "acme-orders").ID, hyperdrive.Secrets{}, func(c *hyperdrive.Config) error { change(c); return nil }); err != nil {
				t.Fatal(err)
			}
			before := patches(s)
			app.Type("id:form-password", "n3w")
			app.Press("id:form-save")
			app.WaitUntil(wait, func() bool { return app.Exists("id:form-error") || !app.Exists("id:form") })
			if patches(s) != before || !app.Exists("text:/changed elsewhere/") {
				t.Fatal("the password went to what somebody else set")
			}
		})
	}
}

func patches(s *cftest.Server) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "PATCH ") {
			n++
		}
	}
	return n
}
