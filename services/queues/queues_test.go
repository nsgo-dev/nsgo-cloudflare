package queues_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

// start shows the demo account's queues in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points, dark ...bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return queues.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: len(dark) > 0}))
}

// open goes to a queue's page.
func open(t *testing.T, app *nsgotest.App, queue string) {
	t.Helper()
	at := "id:queue >> text:/^" + queue + "$/"
	app.WaitFor(at, 5*time.Second)
	app.Press(at)
	app.WaitFor("id:deliver", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return !app.Exists("id:backlog >> text:…") })
	app.Advance(time.Second)
}

// browse goes on to its messages.
func browse(t *testing.T, app *nsgotest.App, queue string) {
	t.Helper()
	open(t, app, queue)
	app.Press("id:browse")
	app.WaitFor("id:messages", 5*time.Second)
	app.Advance(time.Second)
}

// find is the demo's queue with this name.
func find(t *testing.T, c *queues.Client, name string) queues.Queue {
	t.Helper()
	list, err := c.List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(q queues.Queue) bool { return q.Name == name })
	if err != nil || i < 0 {
		t.Fatalf("no queue %s: %v, %v", name, list, err)
	}
	return list[i]
}

func TestQueues(t *testing.T) {
	c, ctx := queues.NewClient(cftest.Demo().Session()), t.Context()
	delay, day, paused, name := 10*time.Second, 24*time.Hour, true, "newer"
	q, err := c.Create(ctx, cftest.AccountID, "new", queues.Settings{DeliveryDelay: &delay, Retention: &day, Paused: &paused})
	if err != nil || q.ID == "" || q.Name != "new" || q.DeliveryDelay != delay || q.Retention != day || !q.Paused || q.Created.IsZero() {
		t.Fatalf("Create = %+v, %v", q, err)
	}
	// An update leaves what it does not name.
	if q, err = c.Update(ctx, cftest.AccountID, q.ID, queues.Settings{Name: &name}); err != nil || q.Name != name || q.DeliveryDelay != delay || q.Retention != day || !q.Paused {
		t.Fatalf("Update = %+v, %v", q, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, q.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, cftest.AccountID, q.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Get after Delete: %v", err)
	}
	q = find(t, c, "image-uploads")
	if !q.Paused || q.DeliveryDelay != time.Minute || !slices.Equal(q.Producers, []queues.Producer{{Type: queues.TypeBucket, Name: "acme-media"}}) || q.ConsumerCount != 1 || q.Consumers[0].MaxConcurrency != 4 {
		t.Fatalf("image-uploads is %+v", q)
	}
	m, err := c.Metrics(ctx, cftest.AccountID, q.ID)
	if err != nil || m.Messages != 130 || m.Bytes == 0 || time.Since(m.Oldest) < 15*time.Hour {
		t.Fatalf("Metrics = %+v, %v", m, err)
	}
	if err := c.Purge(ctx, cftest.AccountID, q.ID); err != nil {
		t.Fatal(err)
	}
	if m, err = c.Metrics(ctx, cftest.AccountID, q.ID); err != nil || m.Messages != 0 || !m.Oldest.IsZero() {
		t.Fatalf("Metrics after Purge = %+v, %v", m, err)
	}
}

func TestConsumers(t *testing.T) {
	s := cftest.Demo()
	c, ctx := queues.NewClient(s.Session()), t.Context()
	q := find(t, c, "newsletter")
	made, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, queues.NewWorker("mailer"))
	want := queues.NewWorker("mailer")
	want.ID = made.ID
	if err != nil || made.ID == "" || made != want {
		t.Fatalf("SaveConsumer = %+v, %v", made, err)
	}
	made.MaxConcurrency, made.RetryDelay, made.DeadLetterQueue, made.MaxWait = 5, time.Minute, "orders-failed", 0
	if saved, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, made); err != nil || saved != made {
		t.Fatalf("SaveConsumer = %+v, %v", saved, err)
	}
	if _, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, queues.NewPull()); err == nil {
		t.Fatal("a queue took two consumers")
	}
	if err := c.DeleteConsumer(ctx, cftest.AccountID, q.ID, made.ID); err != nil {
		t.Fatal(err)
	}
	pull, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, queues.NewPull())
	if err != nil || pull.Type != queues.TypePull || pull.Visibility != 30*time.Second || pull.Script != "" {
		t.Fatalf("SaveConsumer = %+v, %v", pull, err)
	}
	if got := find(t, c, "newsletter").Consumers; !slices.Equal(got, []queues.Consumer{pull}) {
		t.Fatalf("the queue's consumers are %+v", got)
	}
}

// TestConsumerGone takes a consumer that is not there as detached: someone else was faster, or an earlier try worked and its answer was lost.
func TestConsumerGone(t *testing.T) {
	s := cftest.Demo()
	c, ctx := queues.NewClient(s.Session()), t.Context()
	q := find(t, c, "newsletter")
	s.Handle("DELETE /accounts/{account}/queues/{queue}/consumers/{consumer}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 11002, "The specified consumer does not exist.")
	})
	if err := c.DeleteConsumer(ctx, cftest.AccountID, q.ID, "gone"); err != nil {
		t.Fatalf("DeleteConsumer = %v", err)
	}
}

// TestConsumerBody checks what is sent: a concurrency left to Cloudflare is null, as leaving it out would keep a limit.
func TestConsumerBody(t *testing.T) {
	s := cftest.New()
	var sent map[string]any
	s.Handle("POST /accounts/{account}/queues/{queue}/consumers", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	if _, err := queues.NewClient(s.Session()).SaveConsumer(t.Context(), "a", "q", queues.NewWorker("w")); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(sent)
	if want := `{"script_name":"w","settings":{"batch_size":10,"max_concurrency":null,"max_retries":3,"max_wait_time_ms":5000,"retry_delay":0},"type":"worker"}`; string(got) != want {
		t.Fatalf("sent %s", got)
	}
}

func TestMessages(t *testing.T) {
	c, ctx := queues.NewClient(cftest.Demo().Session()), t.Context()
	q := find(t, c, "newsletter")
	if _, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, queues.NewPull()); err != nil {
		t.Fatal(err)
	}
	delay := time.Duration(0)
	for _, m := range []queues.Message{{Body: []byte("hello, 世界")}, {Body: []byte(`{"id":12345678901234567890}`), ContentType: queues.ContentJSON}, {Body: []byte(`"1234"`), ContentType: queues.ContentJSON}} {
		if err := c.Send(ctx, cftest.AccountID, q.ID, m, &delay); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Send(ctx, cftest.AccountID, q.ID, queues.Message{Body: []byte("{"), ContentType: queues.ContentJSON}, nil); !errors.Is(err, queues.ErrJSON) {
		t.Fatalf("Send of half an object: %v", err)
	}
	if err := c.Send(ctx, cftest.AccountID, q.ID, queues.Message{ContentType: queues.ContentBytes}, nil); err == nil {
		t.Fatal("Send took bytes")
	}
	peeked, err := c.Peek(ctx, cftest.AccountID, q.ID, 10)
	if err != nil || len(peeked) != 3 || string(peeked[0].Body) != "hello, 世界" || string(peeked[1].Body) != `{"id":12345678901234567890}` || string(peeked[2].Body) != `"1234"` || peeked[0].Ref == "" || peeked[0].Attempts != 0 {
		t.Fatalf("Peek = %+v, %v", peeked, err)
	}
	pulled, err := c.Pull(ctx, cftest.AccountID, q.ID, 2, time.Hour)
	if err != nil || len(pulled) != 2 || pulled[1].ContentType != queues.ContentJSON || pulled[0].Lease == "" || pulled[0].Attempts != 1 {
		t.Fatalf("Pull = %+v, %v", pulled, err)
	}
	if rest, err := c.Pull(ctx, cftest.AccountID, q.ID, 10, 0); err != nil || len(rest) != 1 {
		t.Fatalf("a pull while two are hidden = %+v, %v", rest, err)
	}
	if refused, err := c.Ack(ctx, cftest.AccountID, q.ID, pulled[0].Lease, "none"); err != nil || len(refused) != 1 || refused["none"] == "" {
		t.Fatalf("Ack = %v, %v", refused, err)
	}
	if refused, err := c.Retry(ctx, cftest.AccountID, q.ID, 0, pulled[1].Lease); err != nil || len(refused) != 0 {
		t.Fatalf("Retry = %v, %v", refused, err)
	}
	if err := c.DeleteMessages(ctx, cftest.AccountID, q.ID, peeked[1].Ref); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteMessages(ctx, cftest.AccountID, q.ID, peeked[1].Ref); err == nil {
		t.Fatal("deleting a message twice says nothing")
	}
	if m, err := c.Metrics(ctx, cftest.AccountID, q.ID); err != nil || m.Messages != 1 {
		t.Fatalf("left %+v, %v", m, err)
	}
}

// TestSpent pulls a message as often as its consumer lets it, after which the queue takes it no more.
func TestSpent(t *testing.T) {
	c, ctx := queues.NewClient(cftest.Demo().Session()), t.Context()
	q, dead := find(t, c, "newsletter"), find(t, c, "image-uploads")
	if err := c.Purge(ctx, cftest.AccountID, dead.ID); err != nil {
		t.Fatal(err)
	}
	consumer := queues.NewPull()
	consumer.MaxRetries, consumer.DeadLetterQueue = 2, dead.Name
	if _, err := c.SaveConsumer(ctx, cftest.AccountID, q.ID, consumer); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, cftest.AccountID, q.ID, queues.Message{Body: []byte("a")}, nil); err != nil {
		t.Fatal(err)
	}
	for _, spent := range []bool{false, true} {
		got, err := c.Pull(ctx, cftest.AccountID, q.ID, 1, time.Hour)
		if err != nil || len(got) != 1 || consumer.Spent(got[0]) != spent {
			t.Fatalf("Pull = %+v, %v, want one that is spent: %v", got, err, spent)
		}
		if refused, err := c.Retry(ctx, cftest.AccountID, q.ID, 0, got[0].Lease); err != nil || len(refused) != 0 {
			t.Fatalf("Retry = %v, %v", refused, err)
		}
	}
	if left, err := c.Peek(ctx, cftest.AccountID, q.ID, 10); err != nil || len(left) != 0 {
		t.Fatalf("a spent message is still in the queue: %+v, %v", left, err)
	}
	if moved, err := c.Peek(ctx, cftest.AccountID, dead.ID, 10); err != nil || len(moved) != 1 || string(moved[0].Body) != "a" {
		t.Fatalf("the dead letter queue has %+v, %v", moved, err)
	}
}

// TestLostAnswer purges once, and takes a deletion whose answer was lost for done when the next one finds nothing.
func TestLostAnswer(t *testing.T) {
	s, ctx, n := cftest.New(), t.Context(), 0
	c := queues.NewClient(s.Session())
	lost := cftest.Refuse(http.StatusBadGateway, 0, "Bad gateway")
	s.Handle("POST /accounts/{account}/queues/{queue}/purge", func(*cftest.Request) cftest.Response { n++; return lost })
	if err := c.Purge(ctx, "a", "q"); err == nil || n != 1 {
		t.Errorf("a purge was sent %d times: %v", n, err)
	}
	n = 0
	s.Handle("DELETE /accounts/{account}/queues/{queue}", func(*cftest.Request) cftest.Response {
		if n++; n == 1 {
			return lost
		}
		return cftest.Refuse(http.StatusNotFound, 11000, "The specified queue does not exist.")
	})
	if err := c.Delete(ctx, "a", "q"); err != nil || n != 2 {
		t.Errorf("a deletion was sent %d times: %v", n, err)
	}
}

// TestLargest sends the largest message there may be.
func TestLargest(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	id := find(t, c, "newsletter").ID
	if err := c.Send(t.Context(), cftest.AccountID, id, queues.Message{Body: bytes.Repeat([]byte("a"), queues.MaxMessage)}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(t.Context(), cftest.AccountID, id, queues.Message{Body: bytes.Repeat([]byte("a"), queues.MaxMessage+1)}, nil); err == nil {
		t.Fatal("Cloudflare took more than 128 KB")
	}
}

func TestManageQueue(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:newsletter", 5*time.Second)
	app.Press("id:create")
	if app.Enabled("id:queue-form-submit") {
		t.Fatal("a queue without a name can be created")
	}
	app.Type("id:queue-name", "orders")
	app.Press("id:queue-form-submit")
	app.WaitFor("id:queue-form-error", 5*time.Second)
	app.Type("id:queue-name", "-eu")
	app.Press("id:queue-delay")
	app.Press("id:queue-delay-30")
	app.Press("id:queue-form-submit")
	app.WaitFor("id:queue >> text:orders-eu", 5*time.Second)
	// The plan's own retention was asked for by saying nothing.
	if q := find(t, c, "orders-eu"); q.DeliveryDelay != 30*time.Second || q.Retention != 4*24*time.Hour {
		t.Fatalf("created %+v", q)
	}

	open(t, app, "orders-eu")
	app.Press("id:delay")
	app.WaitFor("id:queue-form", 5*time.Second)
	if app.Enabled("id:queue-form-submit") {
		t.Fatal("nothing changed and can be saved")
	}
	app.Clear("id:queue-name")
	app.Type("id:queue-name", "orders-us")
	app.Press("id:queue-retention")
	app.Press("id:queue-retention-604800")
	app.Press("id:queue-form-submit")
	app.WaitFor("text:orders-us", 5*time.Second)
	app.WaitFor("id:retention >> text:7 days", 5*time.Second)
	app.Press("id:deliver")
	app.WaitUntil(5*time.Second, func() bool { return find(t, c, "orders-us").Paused })
	if q := find(t, c, "orders-us"); q.DeliveryDelay != 30*time.Second || q.Retention != 7*24*time.Hour {
		t.Fatalf("pausing changed more: %+v", q)
	}

	app.Advance(time.Second)
	app.Press("id:more")
	app.Press("id:delete-queue")
	app.WaitFor("id:confirm-name", 5*time.Second)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a queue can be deleted without typing its name")
	}
	app.Type("id:confirm-name", "orders-us")
	app.Press("id:confirm-action")
	app.WaitFor("id:queue >> text:newsletter", 5*time.Second)
	app.WaitForGone("id:queue >> text:orders-us", 5*time.Second)
}

func TestManageConsumer(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "newsletter")
	app.Press("id:add-consumer")
	app.WaitFor("id:consumer-form", 5*time.Second)
	if app.Enabled("id:consumer-form-submit") {
		t.Fatal("a Worker without a name can consume")
	}
	app.Type("id:consumer-script", "mailer")
	app.Press("id:consumer-dead-letters")
	app.Press("role:option >> text:orders-failed")
	app.Press("id:consumer-wait")
	app.Press("id:consumer-wait-30")
	app.Press("id:consumer-form-submit")
	app.WaitFor("id:consumer >> text:mailer", 5*time.Second)
	want := queues.NewWorker("mailer")
	want.DeadLetterQueue, want.MaxWait = "orders-failed", 30*time.Second
	if got := find(t, c, "newsletter").Consumers; len(got) != 1 || func() bool { want.ID = got[0].ID; return got[0] != want }() {
		t.Fatalf("added %+v", got)
	}
	if app.Exists("id:add-consumer") {
		t.Fatal("a second consumer is offered")
	}
	app.Advance(time.Second)
	app.Press("id:consumer")
	app.WaitFor("id:consumer-form", 5*time.Second)
	if app.Enabled("id:consumer-form-submit") {
		t.Fatal("nothing changed and can be saved")
	}
	app.Press("id:consumer-retry-delay")
	app.Press("id:consumer-retry-delay-60")
	app.Press("id:consumer-form-submit")
	app.WaitUntil(5*time.Second, func() bool { return find(t, c, "newsletter").Consumers[0].RetryDelay == time.Minute })
	app.WaitForGone("id:consumer-form", 5*time.Second)
	app.Advance(time.Second)
	app.Press("id:consumer")
	app.Press("id:consumer-delete")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:add-consumer", 5*time.Second)

	app.Advance(time.Second)
	app.Press("id:add-consumer")
	app.Press("id:consumer-pull")
	if app.Exists("id:consumer-script") || !app.Exists("id:consumer-visibility") {
		t.Fatal("HTTP pull has a Worker's fields")
	}
	app.Press("id:consumer-form-submit")
	app.WaitFor("id:consumer >> text:HTTP pull", 5*time.Second)
}

func TestSendMessage(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "newsletter")
	app.Press("id:send")
	app.WaitFor("id:send-form", 5*time.Second)
	app.Type("id:send-body", `{"to":`)
	if app.Enabled("id:send-form-submit") || !app.Exists("id:send-problem") {
		t.Fatal("half an object can be sent")
	}
	app.Type("id:send-body", `"everyone"}`)
	app.Press("id:send-form-submit")
	app.WaitFor("id:backlog >> text:/^1 message/", 5*time.Second)
	list, err := c.Peek(t.Context(), cftest.AccountID, find(t, c, "newsletter").ID, 10)
	if err != nil || len(list) != 1 || string(list[0].Body) != `{"to":"everyone"}` || list[0].ContentType != queues.ContentJSON {
		t.Fatalf("sent %+v, %v", list, err)
	}
	app.Advance(time.Second)
	app.Press("id:more")
	app.Press("id:purge")
	app.Type("id:confirm-name", "newsletter")
	app.Press("id:confirm-action")
	app.WaitFor("id:backlog >> text:/^0 message/", 5*time.Second)
}

// TestSendDelay offers the queue's own delay as it is now, not as it was when the form was first opened.
func TestSendDelay(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "newsletter")
	app.Press("id:send")
	app.WaitFor("id:send-delay >> text:None", 5*time.Second)
	app.Press("id:send-form-cancel")
	app.WaitForGone("id:send-form", 5*time.Second)
	minute := time.Minute
	if _, err := c.Update(t.Context(), cftest.AccountID, find(t, c, "newsletter").ID, queues.Settings{DeliveryDelay: &minute}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:delay >> text:1 minute", 5*time.Second)
	app.Press("id:send")
	app.WaitFor("id:send-delay >> text:Queue’s default (1 minute)", 5*time.Second)
	app.Press("id:send-delay")
	app.WaitFor("id:send-delay-0 >> text:None", 5*time.Second)
}

func TestPeek(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	browse(t, app, "image-uploads")
	app.WaitFor("id:message", 5*time.Second)
	if app.Exists("id:tabs") {
		t.Fatal("a Worker's queue offers to pull")
	}
	if got := app.Find("id:count").Text; got != "First 100 of about 130" {
		t.Fatalf("the count says %q", got)
	}
	app.Press("text:/0130.jpg/")
	app.WaitFor("id:message-info", 5*time.Second)
	app.Press("id:message-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("text:/0130.jpg/", 5*time.Second)
	for _, r := range s.Requests() {
		if strings.Contains(r, "/pull") {
			t.Fatalf("looking at messages sent %s", r)
		}
	}
}

func TestPull(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	id := find(t, c, "orders-failed").ID
	left := func() int {
		m, err := c.Metrics(t.Context(), cftest.AccountID, id)
		if err != nil {
			t.Fatal(err)
		}
		return m.Messages
	}
	app := start(t, s, 900)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.WaitFor("id:none-pulled", 5*time.Second)
	if slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasSuffix(r, "/pull") }) {
		t.Fatal("messages are pulled without being asked for")
	}
	app.Press("id:pull")
	app.WaitFor("text:/A-20311/", 5*time.Second)
	if left() != 4 {
		t.Fatal("pulling took messages out of the queue")
	}
	app.Press("id:acknowledge >> nth=0")
	app.WaitFor("id:confirm", 5*time.Second)
	if left() != 4 {
		t.Fatal("a message was acknowledged before it was asked")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("text:/A-20311/", 5*time.Second)
	if left() != 3 {
		t.Fatalf("%d messages are left", left())
	}
	app.Advance(time.Second)
	app.Press("id:release >> nth=0")
	app.WaitForGone("text:/A-20342/", 5*time.Second)
	if n := app.Find("id:count").Text; n != "2 messages" || left() != 3 {
		t.Fatalf("holding %s of %d", n, left())
	}
	// The rest go back by themselves.
	app.Advance(31 * time.Second)
	app.WaitFor("text:Back in queue >> nth=0", 5*time.Second)
	if app.Enabled("id:acknowledge >> nth=0") || app.Enabled("id:acknowledge-all") {
		t.Fatal("a message whose lease ended can be acknowledged")
	}
}

// TestReturnSpent asks before it returns messages that the queue then deletes.
func TestReturnSpent(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	q := find(t, c, "orders-failed")
	left := func() int {
		m, err := c.Metrics(t.Context(), cftest.AccountID, q.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m.Messages
	}
	q.Consumers[0].MaxRetries = 1
	if _, err := c.SaveConsumer(t.Context(), cftest.AccountID, q.ID, q.Consumers[0]); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.WaitFor("text:/not acknowledged after 1 is deleted/", 5*time.Second)
	app.Press("id:pull")
	app.WaitFor("text:/A-20311/", 5*time.Second)
	app.Press("id:release >> nth=0")
	app.WaitFor("text:/1 message has used up its attempts. The queue deletes it/", 5*time.Second)
	if left() != 4 {
		t.Fatal("a spent message was returned before it was asked")
	}
	app.Press("id:confirm-action")
	app.WaitFor("text:1 message deleted", 5*time.Second)
	if left() != 3 {
		t.Fatalf("%d messages are left", left())
	}
	app.Advance(31 * time.Second)
	app.WaitFor("text:Out of attempts >> nth=0", 5*time.Second)
	if app.Exists("text:Back in queue") {
		t.Fatal("a message that the queue deleted is said to be back in it")
	}
}

// slow is the demo's server whose answers to a pull come once hold is closed, long after the messages were leased.
type slow struct {
	*cftest.Server
	hold chan struct{}
}

func (s slow) RoundTrip(r *http.Request) (*http.Response, error) {
	answer, err := s.Server.RoundTrip(r)
	if strings.HasSuffix(r.URL.Path, "/pull") {
		select {
		case <-s.hold:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return answer, err
}

func (s slow) start(t *testing.T) *nsgotest.App {
	t.Helper()
	shown := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}})
	return nsgotest.Start(t, func(*core.Scope) core.Node { return queues.View{Session: shown, AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// leave goes from a queue's messages back to the list of queues.
func leave(t *testing.T, app *nsgotest.App) {
	t.Helper()
	for _, next := range []string{"id:deliver", "id:queue >> text:newsletter"} {
		app.Advance(time.Second)
		app.Press("label:Back")
		app.WaitFor(next, 5*time.Second)
	}
	app.Advance(time.Second)
}

// TestKeepLeases loses no pulled message to a change of tab, and gives all of them back when the queue's page closes, those of a pull still on its way too.
func TestKeepLeases(t *testing.T) {
	s := slow{cftest.Demo(), make(chan struct{})}
	c := queues.NewClient(s.Session())
	id := find(t, c, "orders-failed").ID
	waiting := func(n int) func() bool {
		return func() bool {
			list, err := c.Peek(t.Context(), cftest.AccountID, id, 10)
			return err == nil && len(list) == n
		}
	}
	app := s.start(t)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.Press("id:pull")
	app.WaitUntil(5*time.Second, waiting(0))
	app.Press("id:tab-waiting")
	close(s.hold)
	app.Advance(time.Second)
	app.Press("id:tab-pulled")
	app.WaitFor("text:/A-20311/", 5*time.Second)
	leave(t, app)
	app.WaitUntil(5*time.Second, waiting(4))
}

// TestLeaveDuringPull gives back what a pull gets after the queue's page closed.
func TestLeaveDuringPull(t *testing.T) {
	s := slow{cftest.Demo(), make(chan struct{})}
	c := queues.NewClient(s.Session())
	id := find(t, c, "orders-failed").ID
	left := func() int {
		list, err := c.Peek(t.Context(), cftest.AccountID, id, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	app := s.start(t)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.Press("id:pull")
	app.WaitUntil(5*time.Second, func() bool { return left() == 0 })
	leave(t, app)
	close(s.hold)
	app.WaitUntil(5*time.Second, func() bool { return left() == 4 })
}

// TestPullPaused says why Cloudflare gives nothing.
func TestPullPaused(t *testing.T) {
	s := cftest.Demo()
	c := queues.NewClient(s.Session())
	paused := true
	if _, err := c.Update(t.Context(), cftest.AccountID, find(t, c, "orders-failed").ID, queues.Settings{Paused: &paused}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.Press("id:pull")
	app.WaitFor("text:/queue_delivery_paused/", 5*time.Second)
}

// TestFailure says why the queues do not load, and loads them on Retry; a queue whose backlog does not load still shows.
func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const at = "GET /accounts/{account}/queues"
	deny := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s.Handle(at, deny)
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle(at, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:no-queues", 5*time.Second)

	s = cftest.Demo()
	s.Handle(at+"/{queue}/metrics", deny)
	app = start(t, s, 900)
	app.WaitFor("text:newsletter", 5*time.Second)
	app.Press("text:newsletter")
	app.WaitFor("id:backlog-failure", 5*time.Second)
	if !app.Exists("id:retention") {
		t.Fatal("the queue does not show without its backlog")
	}
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	app.WaitFor("text:From acme-media", 5*time.Second)
	browse(t, app, "orders-failed")
	app.Press("id:tab-pulled")
	app.Press("id:pull")
	app.WaitFor("text:/A-20311/", 5*time.Second)
}

// TestPhoneConsumer shows what a consumer is beside its long summary.
func TestPhoneConsumer(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, "orders")
	if kind, whole := app.Find("id:consumer >> text:Worker").WindowFrame().Size.Width, app.Find("id:producer >> text:Worker >> nth=0").WindowFrame().Size.Width; kind < whole {
		t.Fatalf("the consumer's kind has %v of %v points", kind, whole)
	}
}

// TestPhoneForm keeps the fields side by side in one line where a label takes two.
func TestPhoneForm(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, "newsletter")
	app.Press("id:add-consumer")
	app.Press("id:consumer-pull")
	app.Advance(time.Second)
	batch, hidden := app.Find("id:consumer-batch").WindowFrame(), app.Find("id:consumer-visibility").WindowFrame()
	if low, other := batch.Origin.Y+batch.Size.Height, hidden.Origin.Y+hidden.Size.Height; low != other {
		t.Fatalf("the batch size ends at %v, the time beside it at %v", low, other)
	}
}

// TestChinese joins the parts of a consumer's summary as Chinese does.
func TestChinese(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return queues.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID}
	},
		nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
	open(t, app, "orders")
	app.WaitFor("id:consumer >> text:/重试 5 次，之后转到 orders-failed$/", 5*time.Second)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	t.Run("queue", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		app.WaitFor("text:newsletter", 5*time.Second)
		shot(app, "queues")
		app.Press("id:create")
		shot(app, "create")
		app.Press("id:queue-form-cancel")
		open(t, app, "orders")
		app.WaitFor("id:chart", 5*time.Second)
		shot(app, "queue")
		app.Press("id:consumer")
		shot(app, "consumer")
		app.Press("id:consumer-form-cancel")
		app.Advance(time.Second)
		app.Press("id:send")
		app.Type("id:send-body", `{"order":"A-20418","total":12.5}`)
		shot(app, "send")
		app.Press("id:send-form-cancel")
		app.Advance(time.Second)
		app.Press("id:more")
		app.Press("id:purge")
		shot(app, "purge")
	})
	t.Run("metrics", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, "orders")
		app.Press("id:period-month")
		app.Press("id:metric-dead")
		app.WaitFor("id:chart", 5*time.Second)
		shot(app, "queue-metrics")
	})
	t.Run("messages", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		browse(t, app, "orders-failed")
		app.WaitFor("id:message", 5*time.Second)
		shot(app, "messages")
		app.Press("text:/A-20311/")
		shot(app, "message")
		app.Press("id:message-info-close")
		app.Advance(time.Second)
		app.Press("id:tab-pulled")
		shot(app, "none-pulled")
		app.Press("id:pull")
		app.WaitFor("text:/A-20311/", 5*time.Second)
		shot(app, "pulled")
		app.Press("id:acknowledge-all")
		shot(app, "acknowledge")
	})
	t.Run("add", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, "newsletter")
		shot(app, "queue-empty")
		app.Press("id:add-consumer")
		app.Press("id:consumer-pull")
		shot(app, "add-pull")
	})
	t.Run("phone", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		app.WaitFor("text:newsletter", 5*time.Second)
		shot(app, "phone-queues")
		open(t, app, "newsletter")
		app.Press("id:add-consumer")
		app.Press("id:consumer-pull")
		shot(app, "phone-add-pull")
		app.Press("id:consumer-form-cancel")
		app.Advance(time.Second)
		app.Press("label:Back")
		app.Advance(time.Second)
		open(t, app, "orders-failed")
		shot(app, "phone-queue")
		app.Press("id:browse")
		app.WaitFor("id:messages", 5*time.Second)
		app.Press("id:tab-pulled")
		app.Press("id:pull")
		app.WaitFor("text:/A-20311/", 5*time.Second)
		shot(app, "phone-pulled")
	})
	t.Run("phone metrics", func(t *testing.T) {
		app := start(t, cftest.Demo(), 360)
		open(t, app, "orders")
		app.Press("id:metric-delivered")
		app.WaitFor("id:chart", 5*time.Second)
		shot(app, "phone-queue-metrics")
	})
	t.Run("dark", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, true)
		open(t, app, "image-uploads")
		shot(app, "dark-queue")
	})
}
