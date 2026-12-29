// Package queues shows and changes Cloudflare Queues: Client for a program's own use, View for an app's screen.
package queues

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfqueues "github.com/cloudflare/cloudflare-go/v7/queues"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Cloudflare's limits, for checking before a change is refused.
const (
	// MaxDelay is the longest a queue, a consumer or a message puts a delivery off.
	MaxDelay = 24 * time.Hour
	// MinRetention and MaxRetention bound how long a queue keeps a message nobody acknowledges.
	MinRetention, MaxRetention = time.Minute, 14 * 24 * time.Hour
	// MaxBatch is the most messages a consumer is given, or Pull and Peek return, at once.
	MaxBatch = 100
	// MaxWait is the longest a Worker's batch waits to fill.
	MaxWait = time.Minute
	// MaxRetries is the most often a message is delivered again.
	MaxRetries = 100
	// MaxConcurrency is the most of a Worker's instances that consume a queue at once.
	MaxConcurrency = 250
	// MaxVisibility is the longest a pulled message can stay hidden.
	MaxVisibility = 12 * time.Hour
	// MaxMessage is the largest body of a message in bytes: Cloudflare's 128 KB, of 1000 bytes each, less the 100 or so that its own metadata on the message may take of them.
	MaxMessage = 128*1000 - 100
)

// Queue holds messages from its producers until a consumer acknowledges them.
type Queue struct {
	ID   string
	Name string
	// Jurisdiction is where its data must stay, such as "eu"; empty for anywhere.
	Jurisdiction string
	// DeliveryDelay is how long a new message waits before it is delivered.
	DeliveryDelay time.Duration
	// Retention is how long a message is kept when nobody acknowledges it.
	Retention time.Duration
	// Paused queues take messages and deliver none.
	Paused    bool
	Producers []Producer
	Consumers []Consumer
	// ProducerCount and ConsumerCount are how many there are, which may be more than Cloudflare lists.
	ProducerCount, ConsumerCount int
	Created, Modified            time.Time
}

// The types of Producer and Consumer.
const (
	TypeWorker = "worker"
	TypeBucket = "r2_bucket"
	TypePull   = "http_pull"
)

// Producer sends messages to a queue: a Worker bound to it, or an R2 bucket's event notifications.
type Producer struct {
	// Type is TypeWorker, TypeBucket or one newer than this package.
	Type string
	// Name is the Worker's or the bucket's.
	Name string
}

// Consumer takes a queue's messages: a Worker that Cloudflare calls with batches of them, or anything that pulls them over HTTP. Start a new one with NewWorker or NewPull, as 0 is a setting too.
type Consumer struct {
	ID string
	// Type is TypeWorker or TypePull.
	Type string
	// Script is the Worker's name.
	Script string
	// DeadLetterQueue names the queue that gets a message after its last retry. Without one the message is deleted.
	DeadLetterQueue string
	// BatchSize is the most messages delivered at once.
	BatchSize int
	// MaxRetries is how often a message is delivered again, RetryDelay how long after it failed. For a queue that is pulled Cloudflare compares it with Message.Attempts: see Spent.
	MaxRetries int
	RetryDelay time.Duration
	// MaxWait is how long a Worker's batch waits to fill.
	MaxWait time.Duration
	// MaxConcurrency limits the Worker's instances, 0 for as many as Cloudflare sees fit.
	MaxConcurrency int
	// Visibility is how long a pulled message is hidden from other pulls when they do not say.
	Visibility time.Duration
}

// NewWorker is a consumer calling the Worker named script, with Cloudflare's default settings.
func NewWorker(script string) Consumer {
	return Consumer{Type: TypeWorker, Script: script, BatchSize: 10, MaxRetries: 3, MaxWait: 5 * time.Second}
}

// NewPull lets the queue be pulled over HTTP, with Cloudflare's default settings.
func NewPull() Consumer {
	return Consumer{Type: TypePull, BatchSize: 10, MaxRetries: 3, Visibility: 30 * time.Second}
}

// Spent reports whether a pulled message has used up the consumer's attempts. The queue then never delivers it again: when its lease ends or Retry returns it, it goes to the dead letter queue, or is deleted when there is none.
func (c Consumer) Spent(m Message) bool { return m.Attempts >= c.MaxRetries }

// Settings is what Create and Update set of a queue; nil fields are left to Cloudflare, or as they are.
type Settings struct {
	// Name is for Update; Create takes it by itself.
	Name *string
	// DeliveryDelay and Retention go in whole seconds.
	DeliveryDelay, Retention *time.Duration
	Paused                   *bool
}

// Metrics is how much waits in a queue, which Cloudflare gives as best it knows.
type Metrics struct {
	// Messages and Bytes count what no consumer acknowledged yet, pulled messages too.
	Messages, Bytes int
	// Oldest is when the first of them was sent, zero when unknown.
	Oldest time.Time
}

// The content types of messages.
const (
	ContentText  = "text"
	ContentJSON  = "json"
	ContentBytes = "bytes"
	ContentV8    = "v8"
)

// Message is one in a queue.
type Message struct {
	ID string
	// Body is as it was sent. That of ContentV8 is a JavaScript value as V8 stores it, which only a Worker can read.
	Body []byte
	// ContentType is one of the Content constants, empty when Cloudflare does not say.
	ContentType string
	// Attempts counts the deliveries so far.
	Attempts int
	Sent     time.Time
	// Lease is what Ack and Retry take, for a message from Pull.
	Lease string
	// Ref is what DeleteMessages takes, for a message from Peek.
	Ref string
}

// Text is the message's body when it is text or JSON.
func (m Message) Text() (text string, ok bool) {
	return string(m.Body), m.ContentType != ContentV8 && utf8.Valid(m.Body) && !bytes.ContainsRune(m.Body, 0)
}

// Client reads and changes the queues of accounts.
type Client struct {
	session *session.Session
	queues  *cfqueues.QueueService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, queues: cfqueues.NewQueueService(s.Options()...)}
}

func seconds(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }

func milliseconds(n float64) time.Duration { return time.Duration(n * float64(time.Millisecond)) }

func millis(n float64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(n))
}

func queueOf(q *cfqueues.Queue) Queue {
	out := Queue{ID: q.QueueID, Name: q.QueueName, Jurisdiction: string(q.Jurisdiction),
		DeliveryDelay: seconds(q.Settings.DeliveryDelay), Retention: seconds(q.Settings.MessageRetentionPeriod), Paused: q.Settings.DeliveryPaused,
		ProducerCount: max(int(q.ProducersTotalCount), len(q.Producers)), ConsumerCount: max(int(q.ConsumersTotalCount), len(q.Consumers))}
	out.Created, _ = time.Parse(time.RFC3339, q.CreatedOn)
	out.Modified, _ = time.Parse(time.RFC3339, q.ModifiedOn)
	for _, p := range q.Producers {
		out.Producers = append(out.Producers, Producer{Type: string(p.Type), Name: cmp.Or(p.Script, p.BucketName)})
	}
	for _, c := range q.Consumers {
		out.Consumers = append(out.Consumers, consumerOf([]byte(c.JSON.RawJSON())))
	}
	return out
}

type wireConsumer struct {
	ID              string `json:"consumer_id"`
	Type            string `json:"type"`
	ScriptName      string `json:"script_name"`
	Script          string `json:"script"`
	Service         string `json:"service"`
	DeadLetterQueue string `json:"dead_letter_queue"`
	Settings        struct {
		BatchSize      float64 `json:"batch_size"`
		MaxRetries     float64 `json:"max_retries"`
		RetryDelay     float64 `json:"retry_delay"`
		MaxWait        float64 `json:"max_wait_time_ms"`
		MaxConcurrency float64 `json:"max_concurrency"`
		Visibility     float64 `json:"visibility_timeout_ms"`
	} `json:"settings"`
}

func (w *wireConsumer) consumer() Consumer {
	return Consumer{ID: w.ID, Type: w.Type, Script: cmp.Or(w.ScriptName, w.Script, w.Service), DeadLetterQueue: w.DeadLetterQueue,
		BatchSize: int(w.Settings.BatchSize), MaxRetries: int(w.Settings.MaxRetries), RetryDelay: seconds(w.Settings.RetryDelay),
		MaxWait: milliseconds(w.Settings.MaxWait), MaxConcurrency: int(w.Settings.MaxConcurrency), Visibility: milliseconds(w.Settings.Visibility)}
}

func consumerOf(raw []byte) Consumer {
	// The Worker's name has gone by more than one key, and null is no limit or an unset time.
	var w wireConsumer
	// What does not parse is left out, as the SDK does.
	_ = segjson.Unmarshal(raw, &w)
	return w.consumer()
}

func (c Consumer) body() map[string]any {
	settings := map[string]any{"batch_size": c.BatchSize, "max_retries": c.MaxRetries, "retry_delay": int(c.RetryDelay.Seconds())}
	body := map[string]any{"type": c.Type, "settings": settings}
	if c.DeadLetterQueue != "" {
		body["dead_letter_queue"] = c.DeadLetterQueue
	}
	if c.Type == TypePull {
		settings["visibility_timeout_ms"] = c.Visibility.Milliseconds()
		return body
	}
	body["script_name"] = c.Script
	settings["max_wait_time_ms"] = c.MaxWait.Milliseconds()
	// null is what has Cloudflare choose.
	settings["max_concurrency"] = nil
	if c.MaxConcurrency > 0 {
		settings["max_concurrency"] = c.MaxConcurrency
	}
	return body
}

// List returns every queue of the account, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Queue, error) {
	var list []Queue
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		var page struct {
			sdk.Status
			Result []struct {
				QueueID             string  `json:"queue_id"`
				QueueName           string  `json:"queue_name"`
				Jurisdiction        string  `json:"jurisdiction"`
				CreatedOn           string  `json:"created_on"`
				ModifiedOn          string  `json:"modified_on"`
				ProducersTotalCount float64 `json:"producers_total_count"`
				ConsumersTotalCount float64 `json:"consumers_total_count"`
				Settings            struct {
					DeliveryDelay          float64 `json:"delivery_delay"`
					DeliveryPaused         bool    `json:"delivery_paused"`
					MessageRetentionPeriod float64 `json:"message_retention_period"`
				} `json:"settings"`
				Producers []struct {
					Type       string `json:"type"`
					Script     string `json:"script"`
					BucketName string `json:"bucket_name"`
				} `json:"producers"`
				Consumers []wireConsumer `json:"consumers"`
			} `json:"result"`
			Info struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.queues.List(ctx, cfqueues.QueueListParams{AccountID: sdk.String(accountID), Page: sdk.Int(pageNum), PerPage: sdk.Int(int64(100))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Queue, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			q := &page.Result[i]
			if seen != nil {
				if _, dup := seen[q.QueueID]; dup {
					continue
				}
				seen[q.QueueID] = struct{}{}
			}
			out := Queue{ID: q.QueueID, Name: q.QueueName, Jurisdiction: q.Jurisdiction,
				DeliveryDelay: seconds(q.Settings.DeliveryDelay), Retention: seconds(q.Settings.MessageRetentionPeriod), Paused: q.Settings.DeliveryPaused,
				ProducerCount: max(int(q.ProducersTotalCount), len(q.Producers)), ConsumerCount: max(int(q.ConsumersTotalCount), len(q.Consumers))}
			out.Created, _ = time.Parse(time.RFC3339, q.CreatedOn)
			out.Modified, _ = time.Parse(time.RFC3339, q.ModifiedOn)
			for _, p := range q.Producers {
				out.Producers = append(out.Producers, Producer{Type: p.Type, Name: cmp.Or(p.Script, p.BucketName)})
			}
			for j := range q.Consumers {
				out.Consumers = append(out.Consumers, q.Consumers[j].consumer())
			}
			list = append(list, out)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Queue{}
	}
	slices.SortFunc(list, func(a, b Queue) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID)) })
	return list, nil
}

// Get returns a queue with its producers and consumers.
func (c *Client) Get(ctx context.Context, accountID, queueID string) (Queue, error) {
	q, err := c.queues.Get(ctx, queueID, cfqueues.QueueGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Queue{}, err
	}
	return queueOf(q), nil
}

// Create adds a queue. A request of its own pauses it when s says so; when that one fails, the queue is there and comes with the error.
func (c *Client) Create(ctx context.Context, accountID, name string, s Settings) (Queue, error) {
	params := cfqueues.QueueNewParams{AccountID: sdk.String(accountID), QueueName: sdk.String(name)}
	if s.DeliveryDelay != nil || s.Retention != nil {
		var settings cfqueues.QueueNewParamsSettings
		if s.DeliveryDelay != nil {
			settings.DeliveryDelay = sdk.Int(int64(s.DeliveryDelay.Seconds()))
		}
		if s.Retention != nil {
			settings.MessageRetentionPeriod = sdk.Int(int64(s.Retention.Seconds()))
		}
		params.Settings.Value, params.Settings.Present = settings, true
	}
	made, err := c.queues.New(ctx, params, session.Once())
	if err != nil {
		return Queue{}, err
	}
	if s.Paused == nil || !*s.Paused {
		return queueOf(made), nil
	}
	paused, err := c.Update(ctx, accountID, made.QueueID, Settings{Paused: s.Paused})
	if err != nil {
		return queueOf(made), err
	}
	return paused, nil
}

// Update changes what s sets of a queue. Wrangler's configuration names a Worker's queues, so a rename belongs there too.
func (c *Client) Update(ctx context.Context, accountID, queueID string, s Settings) (Queue, error) {
	var q cfqueues.QueueParam
	if s.Name != nil {
		q.QueueName = sdk.String(*s.Name)
	}
	if s.DeliveryDelay != nil || s.Retention != nil || s.Paused != nil {
		var settings cfqueues.QueueSettingsParam
		if s.DeliveryDelay != nil {
			settings.DeliveryDelay = sdk.Float(s.DeliveryDelay.Seconds())
		}
		if s.Retention != nil {
			settings.MessageRetentionPeriod = sdk.Float(s.Retention.Seconds())
		}
		if s.Paused != nil {
			settings.DeliveryPaused = sdk.Bool(*s.Paused)
		}
		q.Settings.Value, q.Settings.Present = settings, true
	}
	r, err := c.queues.Edit(ctx, queueID, cfqueues.QueueEditParams{AccountID: sdk.String(accountID), Queue: q}, session.Once())
	if err != nil {
		return Queue{}, err
	}
	return queueOf(r), nil
}

// Delete removes a queue with its messages. One that is not there counts as deleted.
func (c *Client) Delete(ctx context.Context, accountID, queueID string) error {
	_, err := c.queues.Delete(ctx, queueID, cfqueues.QueueDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Purge deletes every message of a queue for good.
func (c *Client) Purge(ctx context.Context, accountID, queueID string) error {
	_, err := c.queues.Purge.Start(ctx, queueID, cfqueues.PurgeStartParams{AccountID: sdk.String(accountID), DeleteMessagesPermanently: sdk.Bool(true)}, session.Once())
	return err
}

// Metrics returns how much waits in a queue.
func (c *Client) Metrics(ctx context.Context, accountID, queueID string) (Metrics, error) {
	m, err := c.queues.GetMetrics(ctx, queueID, cfqueues.QueueGetMetricsParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Metrics{}, err
	}
	return Metrics{Messages: int(m.BacklogCount), Bytes: int(m.BacklogBytes), Oldest: millis(m.OldestMessageTimestampMs)}, nil
}

func path(accountID, queueID string, more ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/queues/" + url.PathEscape(queueID)
	for _, m := range more {
		p += "/" + url.PathEscape(m)
	}
	return p
}

// SaveConsumer adds a consumer without an ID to a queue, and replaces the one that has it. A queue has one consumer at most. It returns the consumer as Cloudflare has it.
func (c *Client) SaveConsumer(ctx context.Context, accountID, queueID string, consumer Consumer) (Consumer, error) {
	method, at := http.MethodPost, path(accountID, queueID, "consumers")
	if consumer.ID != "" {
		method, at = http.MethodPut, path(accountID, queueID, "consumers", consumer.ID)
	}
	var saved json.RawMessage
	if err := c.session.JSON(ctx, method, at, nil, consumer.body(), &saved); err != nil {
		return Consumer{}, err
	}
	return consumerOf(saved), nil
}

// DeleteConsumer detaches a consumer from a queue, whose messages then wait. A consumer that is not there counts as detached.
func (c *Client) DeleteConsumer(ctx context.Context, accountID, queueID, consumerID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(accountID, queueID, "consumers", consumerID), nil, nil, nil))
}

// ErrJSON is a message of ContentJSON whose body is not JSON.
var ErrJSON = errors.New("queues: the body is not JSON")

// Send puts a message in a queue. Of m it reads Body and ContentType, which is ContentText when empty; delay, when set, takes the place of the queue's.
func (c *Client) Send(ctx context.Context, accountID, queueID string, m Message, delay *time.Duration) error {
	in := map[string]any{"content_type": ContentText, "body": string(m.Body)}
	switch m.ContentType {
	case "", ContentText:
	case ContentJSON:
		if !gjson.ValidBytes(m.Body) {
			return ErrJSON
		}
		in["content_type"], in["body"] = ContentJSON, json.RawMessage(m.Body)
	default:
		return errors.New("queues: Cloudflare takes text and JSON over HTTP, not " + m.ContentType)
	}
	if delay != nil {
		in["delay_seconds"] = int(delay.Seconds())
	}
	return c.session.JSON(ctx, http.MethodPost, path(accountID, queueID, "messages"), nil, in, nil)
}

type wireMessage struct {
	ID        string          `json:"id"`
	Body      json.RawMessage `json:"body"`
	Lease     string          `json:"lease_id"`
	Ref       string          `json:"ref"`
	Attempts  float64         `json:"attempts"`
	Timestamp float64         `json:"timestamp_ms"`
	Metadata  json.RawMessage `json:"metadata"`
}

func (w wireMessage) message() Message {
	// Metadata may be anything, and names the type only as an object.
	var metadata struct {
		ContentType string `json:"CF-Content-Type"`
	}
	_ = segjson.Unmarshal(w.Metadata, &metadata)
	return Message{ID: w.ID, Body: bodyOf(w.Body, metadata.ContentType), ContentType: metadata.ContentType, Attempts: int(w.Attempts), Sent: millis(w.Timestamp), Lease: w.Lease, Ref: w.Ref}
}

// bodyOf undoes the base64 that every body but text comes in. One that is not in it stays as it is.
func bodyOf(raw json.RawMessage, contentType string) []byte {
	r := gjson.ParseBytes(raw)
	if r.Type != gjson.String {
		return raw
	}
	text := r.Str
	if contentType == "" || contentType == ContentText {
		return []byte(text)
	}
	plain, err := base64.StdEncoding.DecodeString(text)
	if err != nil || contentType == ContentJSON && !gjson.ValidBytes(plain) {
		return []byte(text)
	}
	return plain
}

func messagesOf(list []wireMessage) []Message {
	out := make([]Message, len(list))
	for i, w := range list {
		out[i] = w.message()
	}
	return out
}

// Peek returns up to n of a queue's messages, MaxBatch at most, and leaves them where they are.
func (c *Client) Peek(ctx context.Context, accountID, queueID string, n int) ([]Message, error) {
	var out struct{ Messages []wireMessage }
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, queueID, "messages", "peek"), nil, map[string]any{"batch_size": n}, &out); err != nil {
		return nil, err
	}
	return messagesOf(out.Messages), nil
}

// DeleteMessages removes messages by the Ref that Peek gave them.
func (c *Client) DeleteMessages(ctx context.Context, accountID, queueID string, refs ...string) error {
	type ref struct {
		Ref string `json:"ref"`
	}
	in := struct {
		Refs []ref `json:"refs"`
	}{}
	for _, r := range refs {
		in.Refs = append(in.Refs, ref{r})
	}
	var out struct {
		Errors   []struct{ Message string }
		Warnings map[string]string
	}
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, queueID, "messages", "purge"), nil, in, &out); err != nil {
		return err
	}
	var problems []error
	for _, e := range out.Errors {
		problems = append(problems, errors.New(e.Message))
	}
	// Cloudflare warns of messages that are no longer there.
	for _, ref := range slices.Sorted(maps.Keys(out.Warnings)) {
		problems = append(problems, errors.New(out.Warnings[ref]))
	}
	return errors.Join(problems...)
}

// Pull takes up to n messages, MaxBatch at most, from a queue with a consumer of TypePull. Nobody else gets them for visibility, the consumer's own when 0; each comes back after that unless Ack takes it out before, but every pull counts as an attempt to deliver it: see Consumer.Spent. A queue whose delivery is paused refuses.
func (c *Client) Pull(ctx context.Context, accountID, queueID string, n int, visibility time.Duration) ([]Message, error) {
	in := map[string]any{"batch_size": n}
	if visibility > 0 {
		in["visibility_timeout_ms"] = visibility.Milliseconds()
	}
	var out struct{ Messages []wireMessage }
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, queueID, "messages", "pull"), nil, in, &out); err != nil {
		return nil, err
	}
	return messagesOf(out.Messages), nil
}

type lease struct {
	ID    string `json:"lease_id"`
	Delay int    `json:"delay_seconds,omitempty"`
}

// Ack takes pulled messages, by the Lease of each, out of the queue for good. It returns the leases Cloudflare did not take, most often as they ran out, each with why.
func (c *Client) Ack(ctx context.Context, accountID, queueID string, leases ...string) (refused map[string]string, err error) {
	return c.settle(ctx, accountID, queueID, "acks", 0, leases)
}

// Retry gives pulled messages, by the Lease of each, back to the queue, to be delivered again after delay unless Consumer.Spent. It returns the leases Cloudflare did not take, as Ack does.
func (c *Client) Retry(ctx context.Context, accountID, queueID string, delay time.Duration, leases ...string) (refused map[string]string, err error) {
	return c.settle(ctx, accountID, queueID, "retries", delay, leases)
}

func (c *Client) settle(ctx context.Context, accountID, queueID, how string, delay time.Duration, leases []string) (map[string]string, error) {
	in := map[string][]lease{"acks": {}, "retries": {}}
	for _, id := range leases {
		in[how] = append(in[how], lease{id, int(delay.Seconds())})
	}
	var out struct{ Warnings map[string]string }
	err := c.session.JSON(ctx, http.MethodPost, path(accountID, queueID, "messages", "ack"), nil, in, &out)
	return out.Warnings, err
}
