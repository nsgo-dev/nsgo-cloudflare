package queues_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestSubscriptions(t *testing.T) {
	s := cftest.Demo()
	c, ctx := queues.NewClient(s.Session()), t.Context()
	failed := find(t, c, "orders-failed").ID
	list, err := c.Subscriptions(ctx, cftest.AccountID, failed)
	if err != nil || len(list) != 2 || list[0].Name != "deploys" || list[0].Enabled || list[0].Source != (queues.EventSource{Type: queues.SourceBuilds, Name: "order-worker"}) ||
		list[1].Source != (queues.EventSource{Type: queues.SourceWorkflow, Name: "order-fulfilment"}) || !slices.Equal(list[1].Events, []string{"instance.errored", "instance.terminated"}) || list[1].Created.IsZero() || list[1].Modified.IsZero() {
		t.Fatalf("Subscriptions = %+v, %v", list, err)
	}
	// A source the SDK does not know still says what it is of.
	if list, err := c.Subscriptions(ctx, cftest.AccountID, find(t, c, "newsletter").ID); err != nil || len(list) != 2 || list[0].Source != (queues.EventSource{Type: queues.SourceEmail, Name: "example.com", ZoneID: cftest.ZoneID}) || list[1].Source != (queues.EventSource{Type: "stream"}) {
		t.Fatalf("Subscriptions = %+v, %v", list, err)
	}

	orders := find(t, c, "orders").ID
	for _, source := range []queues.EventSource{{Type: queues.SourceArtifacts}, {Type: queues.SourceRepository, Name: "web/shop"}, {Type: queues.SourceEmail, Name: "send.example.com", ZoneID: cftest.ZoneID}, {Type: queues.SourceBrowserRun}, {Type: queues.SourceBuilds, Name: "acme-api"}, {Type: queues.SourceKV}, {Type: queues.SourceModel, Name: "@cf/meta/llama-3.1-8b-instruct"},
		{Type: queues.SourceR2}, {Type: queues.SourceSlurper}, {Type: queues.SourceVectorize}, {Type: queues.SourceWorkflow, Name: "weekly-digest"}} {
		want := queues.Subscription{Name: "orders " + source.Type, Source: source, Events: queues.EventsOf(source.Type), Enabled: true}
		if len(want.Events) == 0 {
			t.Fatalf("%s has no events", source.Type)
		}
		// The website of a domain is found when the caller does not know it.
		want.Source.ZoneID = ""
		got, err := c.Subscribe(ctx, cftest.AccountID, orders, want)
		if err != nil || got.ID == "" || got.Name != want.Name || got.Source != source || !slices.Equal(got.Events, want.Events) || !got.Enabled {
			t.Fatalf("Subscribe = %+v, %v", got, err)
		}
	}
	if queues.EventsOf("stream") != nil {
		t.Fatal("a source this package does not know has events")
	}
	if list, err = c.Subscriptions(ctx, cftest.AccountID, orders); err != nil || len(list) != 11 {
		t.Fatalf("Subscriptions = %+v, %v", list, err)
	}
	if _, err := c.Subscribe(ctx, cftest.AccountID, orders, queues.Subscription{Name: "x", Source: queues.EventSource{Type: queues.SourceEmail, Name: "nowhere.example.net"}, Events: []string{"message.bounced"}}); !errors.Is(err, queues.ErrNoWebsite) {
		t.Fatalf("a domain of nobody's: %v", err)
	}
	for source, valid := range map[queues.EventSource]bool{{Type: queues.SourceArtifacts}: true, {Type: queues.SourceRepository, Name: "web/shop"}: true, {Type: queues.SourceRepository, Name: "shop"}: false, {Type: queues.SourceRepository, Name: "web/"}: false, {Type: queues.SourceRepository, Name: "a/b/c"}: false, {Type: queues.SourceEmail}: false} {
		if source.Valid() != valid {
			t.Errorf("%+v is valid: %v", source, !valid)
		}
	}
	for _, bad := range []queues.Subscription{{Name: "x", Source: queues.EventSource{Type: queues.SourceR2}}, {Name: "x", Source: queues.EventSource{Type: queues.SourceWorkflow}, Events: []string{"instance.queued"}}, {Name: "x", Source: queues.EventSource{Type: "nothing"}, Events: []string{"x"}}} {
		if _, err := c.Subscribe(ctx, cftest.AccountID, orders, bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	if err := c.Unsubscribe(ctx, cftest.AccountID, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Unsubscribe(ctx, cftest.AccountID, list[0].ID); err != nil {
		t.Fatalf("removing what is gone: %v", err)
	}
	if _, err := c.ChangeSubscription(ctx, cftest.AccountID, list[0], queues.Subscription{Name: "new"}); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("changing what is gone: %v", err)
	}
}

// TestChangeSubscription sends what changed alone, and notices what somebody else did to the same.
func TestChangeSubscription(t *testing.T) {
	s := cftest.Demo()
	c, ctx := queues.NewClient(s.Session()), t.Context()
	list, err := c.Subscriptions(ctx, cftest.AccountID, find(t, c, "orders-failed").ID)
	if err != nil {
		t.Fatal(err)
	}
	was := list[1]
	now := was
	now.Enabled, now.Events = false, []string{"instance.terminated", "instance.errored"}
	got, err := c.ChangeSubscription(ctx, cftest.AccountID, was, now)
	if err != nil || got.Enabled || got.Name != was.Name || !slices.Equal(got.Events, was.Events) {
		t.Fatalf("ChangeSubscription = %+v, %v", got, err)
	}
	// Another change, of what the first left alone.
	now = was
	now.Name, now.Events = "failures", []string{"instance.errored"}
	if got, err = c.ChangeSubscription(ctx, cftest.AccountID, was, now); err != nil || got.Enabled || got.Name != "failures" || len(got.Events) != 1 {
		t.Fatalf("ChangeSubscription = %+v, %v", got, err)
	}
	now.Events = queues.EventsOf(queues.SourceWorkflow)
	if got, err = c.ChangeSubscription(ctx, cftest.AccountID, was, now); !errors.Is(err, queues.ErrChanged) || got.Name != "failures" || len(got.Events) != 1 {
		t.Fatalf("over somebody else's events: %+v, %v", got, err)
	}
	before := len(s.Requests())
	if got, err = c.ChangeSubscription(ctx, cftest.AccountID, was, was); err != nil || got.Name != "failures" {
		t.Fatalf("ChangeSubscription = %+v, %v", got, err)
	}
	if sent := s.Requests()[before:]; len(sent) != 1 || !strings.HasPrefix(sent[0], "GET ") {
		t.Fatalf("nothing to change sent %v", sent)
	}
}

// TestManySubscriptions reads every page, and what lacks most fields.
func TestManySubscriptions(t *testing.T) {
	s := cftest.New()
	many := make([]map[string]any, 230)
	for i := range many {
		many[i] = map[string]any{"id": fmt.Sprint(i), "name": fmt.Sprintf("%03d", i), "source": nil, "events": nil}
	}
	s.Handle("GET /accounts/{account}/event_subscriptions/subscriptions", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("queue_id") != "q" {
			return cftest.Refuse(http.StatusBadRequest, 1001, "of which queue?")
		}
		return cftest.Page(r, many)
	})
	c := queues.NewClient(s.Session())
	if list, err := c.Subscriptions(t.Context(), cftest.AccountID, "q"); err != nil || len(list) != len(many) || list[229].Name != "229" {
		t.Fatalf("%d subscriptions, %v", len(list), err)
	}
	var sent map[string]any
	s.Handle("POST /accounts/{account}/event_subscriptions/subscriptions", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(nil)
	})
	if _, err := c.Subscribe(t.Context(), cftest.AccountID, "q", queues.Subscription{Name: "n", Source: queues.EventSource{Type: queues.SourceModel, Name: "@cf/m"}, Events: []string{"batch.failed"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	const want = `{"destination":{"queue_id":"q","type":"queues.queue"},"enabled":true,"events":["batch.failed"],"name":"n","source":{"model_name":"@cf/m","type":"workersAi.model"}}`
	if text, _ := json.Marshal(sent); string(text) != want {
		t.Fatalf("sent %s", text)
	}
}

// subscriptions are a queue's in the demo.
func subscriptions(t *testing.T, c *queues.Client, queue string) []queues.Subscription {
	t.Helper()
	list, err := c.Subscriptions(t.Context(), cftest.AccountID, find(t, c, queue).ID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestManageSubscription(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "orders")
	app.Press("id:subscribe")
	app.WaitFor("id:subscription-form", 5*time.Second)
	if app.Enabled("id:subscription-form-submit") {
		t.Fatal("a subscription to no event can be made")
	}
	app.Press("id:event-bucket.created")
	if !app.Enabled("id:subscription-form-submit") {
		t.Fatal("a subscription to one event cannot be made")
	}
	// Another source has other events, and needs a name.
	app.Press("id:subscription-source")
	app.Press("id:source-workflows.workflow")
	app.WaitFor("id:event-instance.errored", 5*time.Second)
	app.Press("id:event-instance.completed")
	app.Press("id:event-instance.errored")
	app.Press("id:event-instance.queued")
	app.Press("id:event-instance.queued")
	if app.Enabled("id:subscription-form-submit") {
		t.Fatal("a subscription to no workflow can be made")
	}
	app.Type("id:subscription-of", "order-fulfilment")
	app.Press("id:subscription-form-submit")
	app.WaitFor("id:subscription >> text:Workflows · order-fulfilment · instance.errored, instance.completed", 5*time.Second)
	if got := subscriptions(t, c, "orders"); len(got) != 1 || got[0].Name != "orders workflows.workflow" || !got[0].Enabled {
		t.Fatalf("made %+v", got)
	}
	app.WaitForGone("id:subscription-form", 5*time.Second)

	app.Advance(time.Second)
	app.Press("id:subscription")
	app.WaitFor("id:subscription-enabled", 5*time.Second)
	if app.Enabled("id:subscription-form-submit") || app.Exists("id:subscription-source") {
		t.Fatal("nothing changed and can be saved, or the source can be changed")
	}
	app.Press("id:subscription-enabled")
	app.Press("id:subscription-form-submit")
	app.WaitFor("id:subscription >> text:Off", 5*time.Second)
	app.WaitForGone("id:subscription-form", 5*time.Second)

	app.Advance(time.Second)
	app.Press("id:subscription")
	app.WaitFor("id:subscription-delete", 5*time.Second)
	app.Press("id:subscription-delete")
	app.WaitFor("id:confirm", 5*time.Second)
	if len(subscriptions(t, c, "orders")) != 1 {
		t.Fatal("deleted before the answer")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:subscription", 5*time.Second)
	if got := subscriptions(t, c, "orders"); len(got) != 0 {
		t.Fatalf("left %+v", got)
	}
}

// change has somebody else change a queue's subscription.
func change(t *testing.T, c *queues.Client, was queues.Subscription, how func(*queues.Subscription)) {
	t.Helper()
	now := was
	how(&now)
	if _, err := c.ChangeSubscription(t.Context(), cftest.AccountID, was, now); err != nil {
		t.Fatal(err)
	}
}

// TestSubscriptionElsewhere edits a source the form does not offer, says when somebody else changed the same, and saves over that alone when asked again.
func TestSubscriptionElsewhere(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "newsletter")
	app.WaitFor("id:subscription >> text:/^Stream · /", 5*time.Second)
	app.Press("id:subscription >> nth=1")
	app.WaitFor("id:event-video_state.ready", 5*time.Second)
	app.Press("id:event-video_state.ready")
	change(t, c, subscriptions(t, c, "newsletter")[1], func(s *queues.Subscription) {
		s.Name, s.Events = "videos of ours", []string{"video_state.ready", "video_state.errored", "caption.ready"}
	})
	app.Press("id:subscription-form-submit")
	app.WaitFor("text:/changed elsewhere meanwhile/", 5*time.Second)
	app.WaitFor("id:subscription >> text:/caption.ready/", 5*time.Second)
	if !app.Exists("id:event-caption.ready") {
		t.Fatal("the form lacks an event somebody else added")
	}
	app.Press("id:subscription-form-submit")
	app.WaitForGone("id:subscription-form", 5*time.Second)
	if got := subscriptions(t, c, "newsletter")[1]; got.Name != "videos of ours" || !slices.Equal(got.Events, []string{"video_state.errored"}) {
		t.Fatalf("saved %+v", got)
	}
}

// TestSubscriptionLate opens the form over a list that is out of date, which an answer then replaces: what somebody else changed is not taken for the user's own change.
func TestSubscriptionLate(t *testing.T) {
	s := late.New(cftest.Demo())
	c := queues.NewClient(s.Server.Session())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return queues.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	open(t, app, "newsletter")
	app.WaitFor("id:subscription >> text:bounces", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	change(t, c, subscriptions(t, c, "newsletter")[0], func(s *queues.Subscription) { s.Events = []string{"message.failed"} })
	fresh := s.Hold(http.MethodGet, "/event_subscriptions/subscriptions")
	app.Press("id:refresh")
	fresh.Given()
	app.Press("id:subscription >> nth=0")
	app.WaitFor("id:subscription-enabled", 5*time.Second)
	fresh.Arrive()
	app.WaitFor("id:subscription >> text:/message.failed/", 5*time.Second)
	if app.Enabled("id:subscription-form-submit") {
		t.Fatal("the user changed nothing and could save")
	}
	app.Press("id:subscription-enabled")
	app.Press("id:subscription-form-submit")
	app.WaitForGone("id:subscription-form", 5*time.Second)
	if got := subscriptions(t, c, "newsletter")[0]; got.Enabled || !slices.Equal(got.Events, []string{"message.failed"}) {
		t.Fatalf("saved %+v", got)
	}
}

// TestSubscribeEmail finds the website of a domain, and says so when there is none.
func TestSubscribeEmail(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "orders")
	app.Press("id:subscribe")
	app.Press("id:subscription-source")
	app.Press("id:source-artifacts.repo")
	app.WaitFor("id:event-pushed", 5*time.Second)
	app.Press("id:event-pushed")
	app.Type("id:subscription-of", "shop")
	if app.Enabled("id:subscription-form-submit") {
		t.Fatal("a repository without a namespace can be subscribed to")
	}
	app.Press("id:subscription-source")
	app.Press("id:source-email.sending")
	app.WaitFor("id:event-message.bounced", 5*time.Second)
	app.Press("id:event-message.bounced")
	app.Type("id:subscription-of", "example.net")
	app.Press("id:subscription-form-submit")
	app.WaitFor("text:None of the account’s websites has this domain.", 5*time.Second)
	app.Clear("id:subscription-of")
	app.Type("id:subscription-of", "mail.example.com")
	app.Press("id:subscription-form-submit")
	app.WaitFor("id:subscription >> text:Email sending · mail.example.com · message.bounced", 5*time.Second)
	if got := subscriptions(t, queues.NewClient(s.Session()), "orders"); len(got) != 1 || got[0].Source.ZoneID != cftest.ZoneID {
		t.Fatalf("made %+v", got)
	}
}

// TestSubscriptionsRefused keeps the queue when the token may not read its subscriptions, and says what Cloudflare says of a new one.
func TestSubscriptionsRefused(t *testing.T) {
	s := cftest.Demo()
	const at = "/accounts/{account}/event_subscriptions/subscriptions"
	deny := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s.Handle("GET "+at, deny)
	app := start(t, s, 900)
	open(t, app, "orders")
	app.WaitFor("id:subscriptions-failure >> text:/Authentication error/", 5*time.Second)
	s.Handle("GET "+at, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:subscriptions-retry")
	app.WaitForGone("id:subscriptions-failure", 5*time.Second)
	s.Handle("POST "+at, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1003, "Too many subscriptions")
	})
	app.Press("id:subscribe")
	app.WaitFor("id:event-bucket.deleted", 5*time.Second)
	app.Press("id:event-bucket.deleted")
	app.Press("id:subscription-form-submit")
	app.WaitFor("text:/Too many subscriptions/", 5*time.Second)
	if !app.Exists("id:event-bucket.deleted") {
		t.Fatal("the form is gone with what it held")
	}
}

func TestSubscriptionNarrow(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "orders-failed")
	inside := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor("id:"+id, 5*time.Second)
			if b := app.Find("id:" + id).Bounds(); b.Size.Width <= 0 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
				t.Errorf("%s is at %+v", id, b)
			}
		}
	}
	app.WaitFor("id:subscription >> nth=0", 5*time.Second)
	inside("subscriptions", "subscribe")
	app.Press("id:subscribe")
	app.Press("id:subscription-source")
	app.Press("id:source-workersBuilds.worker")
	app.Advance(time.Second)
	inside("subscription-source", "subscription-of", "event-build.canceled", "subscription-name", "subscription-form-submit")
	app.Press("id:subscription-form-cancel")
	app.Advance(time.Second)
	app.Press("id:subscription >> nth=0")
	inside("subscription-from", "event-build.failed", "subscription-enabled", "subscription-delete", "subscription-form-submit")
}

func TestLookSubscriptions(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 360} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "orders-failed")
		app.WaitFor("id:subscription >> nth=0", 5*time.Second)
		app.ScrollIntoView("id:subscribe")
		app.Advance(time.Second)
		app.Screenshot(prefix + "subscriptions")
		app.Press("id:subscribe")
		app.Press("id:subscription-source")
		app.Press("id:source-workflows.workflow")
		app.Type("id:subscription-of", "order-fulfilment")
		app.Press("id:event-instance.errored")
		app.Advance(time.Second)
		app.Screenshot(prefix + "subscribe")
		app.Press("id:subscription-form-cancel")
		app.Advance(time.Second)
		app.Press("id:subscription >> nth=1")
		app.Advance(time.Second)
		app.Screenshot(prefix + "subscription")
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return queues.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(360, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
	open(t, app, "newsletter")
	app.Press("id:subscribe")
	app.Press("id:event-bucket.created")
	app.Advance(time.Second)
	app.Screenshot("chinese-subscribe")
}
