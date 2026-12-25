package queues_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
)

// TestPauseDuringRefresh stops a queue's delivery while an answer from before that is on its way.
func TestPauseDuringRefresh(t *testing.T) {
	const wait = 5 * time.Second
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return queues.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	open(t, app, "orders-failed")
	delivers := func() bool { return app.Find("id:deliver").Props.Checked }
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/queues/"+find(t, queues.NewClient(s.Server.Session()), "orders-failed").ID)
	app.Press("id:refresh")
	old.Given()
	app.Press("id:deliver")
	app.WaitUntil(wait, func() bool { return !delivers() && app.Enabled("id:deliver") })
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if delivers() {
		t.Fatal("the older answer shows the queue as it was before")
	}
}
