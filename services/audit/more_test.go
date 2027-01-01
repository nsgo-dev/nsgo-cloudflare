package audit_test

import (
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// late holds back the answers for a cursor until release.
type late struct {
	s       *cftest.Server
	cursor  string
	arrived chan struct{}
	release chan struct{}
}

func (n late) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := n.s.RoundTrip(r)
	if r.URL.Query().Get("cursor") == n.cursor {
		n.arrived <- struct{}{}
		<-n.release
	}
	return resp, err
}

// TestRefreshWhileLoadingMore drops a page asked for before the refresh of a list by dates, whose filter stays the same: new entries have moved it.
func TestRefreshWhileLoadingMore(t *testing.T) {
	s := cftest.Demo()
	all := make([]map[string]any, 260)
	for i := range all {
		all[i] = map[string]any{"id": "e" + url.PathEscape(time.Duration(i).String()), "action": map[string]any{"type": "update", "description": "Change " + (time.Duration(i) * time.Second).String(), "result": "success", "time": time.Now().Add(-time.Duration(i) * time.Second).UTC().Format(time.RFC3339)}}
	}
	fresh := false
	s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response {
		list := all
		if fresh {
			list = append([]map[string]any{{"id": "new", "action": map[string]any{"type": "update", "description": "Brand new", "result": "success", "time": time.Now().UTC().Format(time.RFC3339)}}}, all...)
		}
		return cftest.Page(r, list)
	})
	n := late{s, "200", make(chan struct{}, 9), make(chan struct{})}
	ses := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: n}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return audit.View{Session: ses, AccountID: cftest.AccountID} },
		nsgotest.Size(900, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:Change 0s", wait)
	app.Press("id:period")
	app.WaitFor("id:dates", wait)
	app.Press("id:dates")
	app.WaitFor("id:dates-field", wait)
	app.Press("id:dates-field")
	today := time.Now().Format("label:/January 2, 2006/ >> nth=0")
	app.WaitFor(today, wait)
	app.Press(today)
	app.Press(today)
	app.WaitUntil(wait, func() bool { return len(asked(s, "/logs/audit")) == 2 })
	app.WaitUntil(wait, func() bool {
		app.Scroll("id:entry", 1000)
		return len(n.arrived) > 0
	})
	second := func() int {
		return len(slices.DeleteFunc(asked(s, "/logs/audit"), func(q url.Values) bool { return q.Get("cursor") != "100" }))
	}
	before := second()
	fresh = true
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(wait, func() bool {
		app.Scroll("id:entry", -20000)
		return app.Exists("text:Brand new")
	})
	close(n.release)
	// Only a list that begins anew asks for the second page again.
	app.WaitUntil(wait, func() bool { return second() > before })
	// The first page ended with this entry before the new one came.
	app.Scroll("id:entry", 3700)
	app.WaitFor("text:Change 1m39s", wait)
}

// TestMoreFails says why the rest of the list is missing, and gets it on demand.
func TestMoreFails(t *testing.T) {
	s := cftest.Demo()
	busy := true
	list := make([]map[string]any, 150)
	for i := range list {
		list[i] = map[string]any{"id": "e" + time.Duration(i).String(), "action": map[string]any{"type": "update", "description": "Change " + time.Duration(i).String(), "result": "success", "time": time.Now().UTC().Format(time.RFC3339)}}
	}
	s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response {
		if busy && r.URL.Query().Has("cursor") {
			return cftest.Refuse(http.StatusTooManyRequests, 971, "Rate limited")
		}
		return cftest.Page(r, list)
	})
	app := start(t, s, look{})
	app.WaitFor("text:Change 0s", wait)
	app.Scroll("id:entry", 3300)
	app.WaitFor("id:try-again", wait)
	busy = false
	app.Press("id:try-again")
	app.WaitForGone("id:try-again", wait)
	// The rows may come after the scroll, which then ends at the last one there was.
	for end := time.Now().Add(wait); !app.Exists("text:Change 149ns"); {
		if time.Now().After(end) {
			t.Fatal("the rest of the list did not come")
		}
		// At the end of the rows there is nowhere to scroll, which fails the test, so go back a little first.
		app.Scroll("id:entry", -20)
		app.Scroll("id:entry", 1900)
		app.Advance(50 * time.Millisecond)
	}
}
