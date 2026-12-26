package cftest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, queuesData) }

// queueMessage is a message in the fake, hidden while a pull's lease on it lasts.
type queueMessage struct {
	id, kind, lease string
	body            []byte
	sent, hidden    time.Time
	attempts        int
}

type queueState struct {
	id, name         string
	delay, retention float64
	paused           bool
	producers        []map[string]any
	consumers        []map[string]any
	messages         []*queueMessage
	created          time.Time
	// load is how many messages go through it in a busy hour.
	load float64
}

// spent reports whether m was pulled as often as the queue's consumer lets it, after which it is not delivered again.
func (q *queueState) spent(m *queueMessage) bool {
	if len(q.consumers) == 0 {
		return false
	}
	settings, _ := q.consumers[0]["settings"].(map[string]any)
	most := 3
	switch n := settings["max_retries"].(type) {
	case int:
		most = n
	case float64:
		most = int(n)
	}
	return m.attempts >= most
}

// eventSources are the types of source Cloudflare takes in a subscription to events, with the fields that say which of them it is. There are more by now, with events of their own.
var eventSources = map[string][]string{"artifacts": nil, "artifacts.repo": {"namespace", "repo_name"}, "browserRun": nil, "email.sending": {"zone_id", "domain"}, "images": nil, "kv": nil, "r2": nil, "superSlurper": nil, "vectorize": nil,
	"workersAi.model": {"model_name"}, "workersBuilds.worker": {"worker_name"}, "workers.script": {"script_tag"}, "workflows.workflow": {"workflow_name"}}

// subscriptionsData answers the subscriptions of the account's queues to events, those in list to start with. exists reports whether the account in r has a queue.
func subscriptionsData(s *Server, list []map[string]any, exists func(r *Request, queue string) bool) {
	accounts := map[string][]map[string]any{AccountID: list}
	// How Cloudflare words these is not known.
	bad := func(what string) Response { return Refuse(http.StatusBadRequest, 1001, "Invalid "+what) }
	missing := Refuse(http.StatusNotFound, 1002, "Subscription not found")
	const base = "/accounts/{account}/event_subscriptions/subscriptions"
	s.Handle("GET "+base, func(r *Request) Response {
		found := []map[string]any{}
		for _, one := range accounts[r.PathValue("account")] {
			if to := one["destination"].(map[string]any)["queue_id"]; r.URL.Query().Get("queue_id") == "" || to == r.URL.Query().Get("queue_id") {
				found = append(found, one)
			}
		}
		return Page(r, found)
	})
	s.Handle("POST "+base, func(r *Request) Response {
		var b struct {
			Name        string         `json:"name"`
			Enabled     *bool          `json:"enabled"`
			Source      map[string]any `json:"source"`
			Events      []string       `json:"events"`
			Destination map[string]any `json:"destination"`
		}
		r.Decode(&b)
		kind, _ := b.Source["type"].(string)
		keys, known := eventSources[kind]
		queue, _ := b.Destination["queue_id"].(string)
		switch {
		case b.Name == "":
			return bad("name")
		case !known || slices.ContainsFunc(keys, func(key string) bool { return b.Source[key] == nil || b.Source[key] == "" }):
			return bad("source")
		case len(b.Events) == 0:
			return bad("events")
		case b.Destination["type"] != "queues.queue" || !exists(r, queue):
			return bad("destination")
		}
		now := time.Now().UTC()
		one := map[string]any{"id": s.ID(), "name": b.Name, "enabled": b.Enabled == nil || *b.Enabled, "source": b.Source, "events": b.Events, "destination": b.Destination, "created_at": now, "modified_at": now}
		accounts[r.PathValue("account")] = append(accounts[r.PathValue("account")], one)
		return Result(one)
	})
	of := func(h func(r *Request, one map[string]any) Response) func(r *Request) Response {
		return func(r *Request) Response {
			for _, one := range accounts[r.PathValue("account")] {
				if one["id"] == r.PathValue("subscription") {
					return h(r, one)
				}
			}
			return missing
		}
	}
	s.Handle("GET "+base+"/{subscription}", of(func(_ *Request, one map[string]any) Response { return Result(one) }))
	s.Handle("PATCH "+base+"/{subscription}", of(func(r *Request, one map[string]any) Response {
		var b struct {
			Name    *string   `json:"name"`
			Enabled *bool     `json:"enabled"`
			Events  *[]string `json:"events"`
		}
		r.Decode(&b)
		if b.Name != nil && *b.Name == "" {
			return bad("name")
		}
		if b.Events != nil && len(*b.Events) == 0 {
			return bad("events")
		}
		if b.Name != nil {
			one["name"] = *b.Name
		}
		if b.Enabled != nil {
			one["enabled"] = *b.Enabled
		}
		if b.Events != nil {
			one["events"] = *b.Events
		}
		one["modified_at"] = time.Now().UTC()
		return Result(one)
	}))
	s.Handle("DELETE "+base+"/{subscription}", of(func(r *Request, one map[string]any) Response {
		account := r.PathValue("account")
		accounts[account] = slices.DeleteFunc(accounts[account], func(other map[string]any) bool { return other["id"] == one["id"] })
		return Result(one)
	}))
}

// queuesData answers Queues. The first account has queues to start with.
func queuesData(s *Server) {
	accounts := map[string][]*queueState{}
	add := func(account, name string) *queueState {
		q := &queueState{id: s.ID(), name: name, retention: 345600, created: demoTime}
		accounts[account] = append(accounts[account], q)
		return q
	}
	s.queue = func(account, of string) (string, string) {
		for _, q := range accounts[account] {
			if q.id == of || q.name == of {
				return q.id, q.name
			}
		}
		return "", ""
	}
	send := func(q *queueState, kind, body string, ago time.Duration) {
		q.messages = append(q.messages, &queueMessage{id: s.ID(), kind: kind, body: []byte(body), sent: time.Now().Add(-ago)})
	}
	consumer := func(q *queueState, c map[string]any) {
		c["consumer_id"], c["queue_name"], c["created_on"] = s.ID(), q.name, demoTime
		q.consumers = append(q.consumers, c)
	}
	worker := func(name string) map[string]any { return map[string]any{"type": "worker", "script": name} }

	orders := add(AccountID, "orders")
	orders.load = 420
	orders.producers = []map[string]any{worker("checkout-api"), worker("admin")}
	consumer(orders, map[string]any{"type": "worker", "script_name": "order-worker", "dead_letter_queue": "orders-failed",
		"settings": map[string]any{"batch_size": 25, "max_retries": 5, "retry_delay": 30, "max_wait_time_ms": 10000, "max_concurrency": nil}})
	send(orders, "json", `{"order":"A-20417","total":84.5,"items":3}`, 3*time.Second)

	failed := add(AccountID, "orders-failed")
	failed.retention = 1209600
	consumer(failed, map[string]any{"type": "http_pull", "dead_letter_queue": "", "settings": map[string]any{"batch_size": 10, "max_retries": 3, "retry_delay": 0, "visibility_timeout_ms": 30000}})
	send(failed, "json", `{"order":"A-20311","total":129,"items":[{"sku":"AC-1042","quantity":2},{"sku":"AC-2210","quantity":1}],"customer":{"name":"Ines Moreau","country":"FR"},"error":"card_declined"}`, 26*time.Hour)
	send(failed, "json", `{"order":"A-20342","total":18.9,"error":"address_incomplete"}`, 9*time.Hour)
	send(failed, "text", "retry after 2026-12-24T18:00:00Z: payment provider timed out", 5*time.Hour)
	send(failed, "bytes", "\x08\x96\x01\x12\x07A-20398", 40*time.Minute)

	uploads := add(AccountID, "image-uploads")
	uploads.producers = []map[string]any{{"type": "r2_bucket", "bucket_name": "acme-media"}}
	uploads.paused, uploads.delay, uploads.load = true, 60, 9
	consumer(uploads, map[string]any{"type": "worker", "script_name": "thumbnailer", "dead_letter_queue": "", "settings": map[string]any{"batch_size": 10, "max_retries": 3, "retry_delay": 0, "max_wait_time_ms": 5000, "max_concurrency": 4}})
	for i := range 130 {
		send(uploads, "json", fmt.Sprintf(`{"action":"PutObject","bucket":"acme-media","object":{"key":"products/%04d.jpg","size":%d}}`, 130-i, 180000+i*977), time.Duration(130-i)*7*time.Minute)
	}

	newsletter := add(AccountID, "newsletter")

	subscription := func(q *queueState, name string, enabled bool, source map[string]any, events ...string) map[string]any {
		return map[string]any{"id": s.ID(), "name": name, "enabled": enabled, "source": source, "events": events, "destination": map[string]any{"type": "queues.queue", "queue_id": q.id}, "created_at": demoTime, "modified_at": demoTime}
	}
	subscriptionsData(s, []map[string]any{
		subscription(failed, "fulfilment failures", true, map[string]any{"type": "workflows.workflow", "workflow_name": "order-fulfilment"}, "instance.errored", "instance.terminated"),
		subscription(failed, "deploys", false, map[string]any{"type": "workersBuilds.worker", "worker_name": "order-worker"}, "build.failed"),
		subscription(newsletter, "bounces", true, map[string]any{"type": "email.sending", "domain": "example.com", "zone_id": ZoneID}, "message.bounced", "message.complained"),
		subscription(newsletter, "videos", true, map[string]any{"type": "stream"}, "video_state.ready", "video_state.errored"),
	}, func(r *Request, queue string) bool {
		return slices.ContainsFunc(accounts[r.PathValue("account")], func(q *queueState) bool { return q.id == queue })
	})

	describe := func(q *queueState) map[string]any {
		return map[string]any{"queue_id": q.id, "queue_name": q.name, "created_on": q.created, "modified_on": q.created,
			"producers": q.producers, "producers_total_count": len(q.producers), "consumers": q.consumers, "consumers_total_count": len(q.consumers),
			"settings": map[string]any{"delivery_delay": q.delay, "delivery_paused": q.paused, "message_retention_period": q.retention}}
	}
	metrics := func(q *queueState) map[string]any {
		size, oldest := 0, int64(0)
		for _, m := range q.messages {
			size += len(m.body)
			if at := m.sent.UnixMilli(); oldest == 0 || at < oldest {
				oldest = at
			}
		}
		return map[string]any{"backlog_bytes": size, "backlog_count": len(q.messages), "oldest_message_timestamp_ms": oldest}
	}
	type body struct {
		Name     string `json:"queue_name"`
		Settings struct {
			Delay     *float64 `json:"delivery_delay"`
			Retention *float64 `json:"message_retention_period"`
			Paused    *bool    `json:"delivery_paused"`
		} `json:"settings"`
	}
	change := func(q *queueState, b body) {
		if b.Name != "" {
			q.name = b.Name
		}
		if b.Settings.Delay != nil {
			q.delay = *b.Settings.Delay
		}
		if b.Settings.Retention != nil {
			q.retention = *b.Settings.Retention
		}
		if b.Settings.Paused != nil {
			q.paused = *b.Settings.Paused
		}
	}
	named := func(r *Request, name any) *queueState {
		for _, q := range accounts[r.PathValue("account")] {
			if q.name == name {
				return q
			}
		}
		return nil
	}
	taken := Refuse(http.StatusConflict, 11009, "Queue name already taken. Please use another name and try again.")
	// expire takes the messages whose lease ended after their last attempt out of the account's queues, into the dead letter queue where there is one.
	expire := func(r *Request) {
		for _, q := range accounts[r.PathValue("account")] {
			q.messages = slices.DeleteFunc(q.messages, func(m *queueMessage) bool {
				if m.lease == "" || m.hidden.After(time.Now()) {
					return false
				}
				m.lease = ""
				if !q.spent(m) {
					return false
				}
				if to := named(r, q.consumers[0]["dead_letter_queue"]); to != nil && to != q {
					to.messages = append(to.messages, &queueMessage{id: s.ID(), kind: m.kind, body: m.body, sent: time.Now()})
				}
				return true
			})
		}
	}
	in := func(h func(r *Request, q *queueState) Response) Handler {
		return func(r *Request) Response {
			expire(r)
			for _, q := range accounts[r.PathValue("account")] {
				if q.id == r.PathValue("queue") {
					return h(r, q)
				}
			}
			return Refuse(http.StatusNotFound, 11000, "The specified queue does not exist.")
		}
	}
	numbers := func(each func(q *queueState, at time.Time, i int, busy, hours float64) []map[string]any) Handler {
		return func(r *Request) Response {
			var in struct {
				Query     string
				Variables struct{ Account, Queue, From, To string }
			}
			r.Decode(&in)
			i := slices.IndexFunc(accounts[in.Variables.Account], func(q *queueState) bool { return q.id == in.Variables.Queue })
			return overTime(in.Query, in.Variables.From, in.Variables.To, func(at time.Time, n int, busy, hours float64) []map[string]any {
				if i < 0 {
					return nil
				}
				return each(accounts[in.Variables.Account][i], at, n, busy, hours)
			})
		}
	}
	// A provider was down in the fifteenth hour or day.
	trouble := func(i int) bool { return i%24 == 15 }
	s.HandleGraphQL("queueBacklogAdaptiveGroups", numbers(func(q *queueState, at time.Time, i int, busy, hours float64) []map[string]any {
		waiting := q.load * busy / 50
		if q.paused {
			waiting = 0
		}
		if trouble(i) {
			waiting *= 9
		}
		for _, m := range q.messages {
			if m.sent.Before(at.Add(time.Duration(hours) * time.Hour)) {
				waiting++
			}
		}
		if waiting == 0 {
			return nil
		}
		return []map[string]any{{"avg": map[string]any{"messages": waiting, "bytes": waiting * 310}}}
	}))
	// delivers reports whether q's consumer had messages at a time: a paused queue's had none since the oldest that waits.
	delivers := func(q *queueState, at time.Time) bool {
		return q.load > 0 && (!q.paused || len(q.messages) == 0 || at.Before(q.messages[0].sent))
	}
	s.HandleGraphQL("queueConsumerMetricsAdaptiveGroups", numbers(func(q *queueState, at time.Time, i int, busy, _ float64) []map[string]any {
		if !delivers(q, at) {
			return nil
		}
		running := 1 + q.load*busy/200
		if trouble(i) {
			running *= 2.5
		}
		return []map[string]any{{"avg": map[string]any{"concurrency": running}}}
	}))
	s.HandleGraphQL("queueMessageOperationsAdaptiveGroups", numbers(func(q *queueState, at time.Time, i int, busy, hours float64) []map[string]any {
		if !delivers(q, at) {
			return nil
		}
		group := func(outcome string, count, retries float64) map[string]any {
			return map[string]any{"count": math.Round(count), "avg": map[string]any{"retryCount": retries}, "dimensions": map[string]any{"outcome": outcome}}
		}
		all, retries := q.load*busy*hours, 0.04+0.03*busy
		groups := []map[string]any{}
		if trouble(i) {
			retries, all = 1.6, all*0.95
			outcome := "fail"
			if to, _ := q.consumers[0]["dead_letter_queue"].(string); to != "" {
				outcome = "dlq"
			}
			groups = append(groups, group(outcome, max(all*0.05, 1), 5))
		}
		return append(groups, group("success", all, retries))
	}))

	const base = "/accounts/{account}/queues"
	s.Handle("GET "+base, func(r *Request) Response {
		list := []map[string]any{}
		for _, q := range accounts[r.PathValue("account")] {
			list = append(list, describe(q))
		}
		return Page(r, list)
	})
	s.Handle("POST "+base, func(r *Request) Response {
		var b body
		r.Decode(&b)
		if named(r, b.Name) != nil {
			return taken
		}
		q := add(r.PathValue("account"), b.Name)
		change(q, b)
		return Result(describe(q))
	})
	s.Handle("GET "+base+"/{queue}", in(func(_ *Request, q *queueState) Response { return Result(describe(q)) }))
	s.Handle("PATCH "+base+"/{queue}", in(func(r *Request, q *queueState) Response {
		var b body
		r.Decode(&b)
		if other := named(r, b.Name); other != nil && other != q {
			return taken
		}
		change(q, b)
		return Result(describe(q))
	}))
	s.Handle("DELETE "+base+"/{queue}", in(func(r *Request, q *queueState) Response {
		accounts[r.PathValue("account")] = slices.DeleteFunc(accounts[r.PathValue("account")], func(other *queueState) bool { return other == q })
		return Result(nil)
	}))
	s.Handle("GET "+base+"/{queue}/metrics", in(func(_ *Request, q *queueState) Response { return Result(metrics(q)) }))
	s.Handle("POST "+base+"/{queue}/purge", in(func(r *Request, q *queueState) Response {
		var b struct {
			Sure bool `json:"delete_messages_permanently"`
		}
		r.Decode(&b)
		if !b.Sure {
			return Refuse(http.StatusBadRequest, 11003, "delete_messages_permanently must be true")
		}
		q.messages = nil
		return Result(describe(q))
	}))

	save := func(r *Request, q *queueState, c map[string]any) Response {
		clear(c)
		r.Decode(&c)
		if to, _ := c["dead_letter_queue"].(string); to != "" && named(r, to) == nil {
			return Refuse(http.StatusNotFound, 11000, "The specified dead letter queue does not exist.")
		}
		return Response{}
	}
	s.Handle("POST "+base+"/{queue}/consumers", in(func(r *Request, q *queueState) Response {
		if len(q.consumers) > 0 {
			return Refuse(http.StatusBadRequest, 11004, "Queue already has a consumer.")
		}
		c := map[string]any{}
		if refused := save(r, q, c); refused.Status != 0 {
			return refused
		}
		consumer(q, c)
		return Result(c)
	}))
	s.Handle("PUT "+base+"/{queue}/consumers/{consumer}", in(func(r *Request, q *queueState) Response {
		for i, old := range q.consumers {
			if old["consumer_id"] != r.PathValue("consumer") {
				continue
			}
			c := map[string]any{}
			if refused := save(r, q, c); refused.Status != 0 {
				return refused
			}
			c["consumer_id"], c["queue_name"], c["created_on"] = old["consumer_id"], q.name, old["created_on"]
			q.consumers[i] = c
			return Result(c)
		}
		return Refuse(http.StatusNotFound, 11002, "The specified consumer does not exist.")
	}))
	s.Handle("DELETE "+base+"/{queue}/consumers/{consumer}", in(func(r *Request, q *queueState) Response {
		n := len(q.consumers)
		if q.consumers = slices.DeleteFunc(q.consumers, func(c map[string]any) bool { return c["consumer_id"] == r.PathValue("consumer") }); len(q.consumers) == n {
			return Refuse(http.StatusNotFound, 11002, "The specified consumer does not exist.")
		}
		return Result(nil)
	}))

	s.Handle("POST "+base+"/{queue}/messages", in(func(r *Request, q *queueState) Response {
		var m struct {
			Body json.RawMessage `json:"body"`
			Type string          `json:"content_type"`
		}
		r.Decode(&m)
		var text string
		if m.Type != "json" && json.Unmarshal(m.Body, &text) != nil {
			return Refuse(http.StatusBadRequest, 11010, "body must be a string for content_type text")
		}
		if m.Type == "json" {
			text = string(m.Body)
		}
		// A KB is 1000 bytes, and what the queue notes about the message counts too.
		if len(text)+100 > 128*1000 {
			return Refuse(http.StatusRequestEntityTooLarge, 11011, "Message is larger than 128 KB.")
		}
		send(q, m.Type, text, 0)
		return Result(map[string]any{"metadata": map[string]any{"metrics": metrics(q)}})
	}))
	write := func(m *queueMessage) map[string]any {
		text := string(m.body)
		if m.kind != "text" {
			text = base64.StdEncoding.EncodeToString(m.body)
		}
		return map[string]any{"id": m.id, "body": text, "attempts": m.attempts, "timestamp_ms": m.sent.UnixMilli(), "metadata": map[string]any{"CF-Content-Type": m.kind, "CF-sourceMessageSource": "http"}}
	}
	take := func(r *Request, q *queueState, each func(m *queueMessage, visibility time.Duration) map[string]any) []map[string]any {
		in := struct {
			Batch      int     `json:"batch_size"`
			Visibility float64 `json:"visibility_timeout_ms"`
		}{5, 30000}
		r.Decode(&in)
		list := []map[string]any{}
		for _, m := range q.messages {
			if len(list) < in.Batch && !m.hidden.After(time.Now()) {
				list = append(list, each(m, time.Duration(in.Visibility)*time.Millisecond))
			}
		}
		return list
	}
	s.Handle("POST "+base+"/{queue}/messages/peek", in(func(r *Request, q *queueState) Response {
		return Result(map[string]any{"messages": take(r, q, func(m *queueMessage, _ time.Duration) map[string]any {
			out := write(m)
			out["ref"] = "ref-" + m.id
			return out
		})})
	}))
	s.Handle("POST "+base+"/{queue}/messages/pull", in(func(r *Request, q *queueState) Response {
		if !slices.ContainsFunc(q.consumers, func(c map[string]any) bool { return c["type"] == "http_pull" }) {
			return Refuse(http.StatusMethodNotAllowed, 10405, "Queue is not enabled for HTTP pull.")
		}
		if q.paused {
			return Refuse(http.StatusConflict, 11012, "queue_delivery_paused")
		}
		messages := take(r, q, func(m *queueMessage, visibility time.Duration) map[string]any {
			m.attempts++
			m.lease, m.hidden = "lease-"+s.ID(), time.Now().Add(visibility)
			out := write(m)
			out["lease_id"] = m.lease
			return out
		})
		return Result(map[string]any{"messages": messages, "message_backlog_count": len(q.messages), "metadata": map[string]any{"metrics": metrics(q)}})
	}))
	s.Handle("POST "+base+"/{queue}/messages/ack", in(func(r *Request, q *queueState) Response {
		type lease struct {
			ID string `json:"lease_id"`
		}
		var in struct{ Acks, Retries []lease }
		r.Decode(&in)
		warnings, acked, retried := map[string]string{}, 0, 0
		held := func(l lease) int {
			i := slices.IndexFunc(q.messages, func(m *queueMessage) bool { return m.lease == l.ID && m.hidden.After(time.Now()) })
			if i < 0 {
				warnings[l.ID] = "The lease has expired."
			}
			return i
		}
		for _, l := range in.Acks {
			if i := held(l); i >= 0 {
				q.messages, acked = slices.Delete(q.messages, i, i+1), acked+1
			}
		}
		for _, l := range in.Retries {
			if i := held(l); i >= 0 {
				q.messages[i].hidden, retried = time.Time{}, retried+1
			}
		}
		expire(r)
		return Result(map[string]any{"ackCount": acked, "retryCount": retried, "warnings": warnings})
	}))
	s.Handle("POST "+base+"/{queue}/messages/purge", in(func(r *Request, q *queueState) Response {
		var in struct{ Refs []struct{ Ref string } }
		r.Decode(&in)
		warnings := map[string]string{}
		for _, ref := range in.Refs {
			n := len(q.messages)
			q.messages = slices.DeleteFunc(q.messages, func(m *queueMessage) bool { return m.id == strings.TrimPrefix(ref.Ref, "ref-") })
			if len(q.messages) == n {
				warnings[ref.Ref] = "The message is no longer in the queue."
			}
		}
		return Result(map[string]any{"errors": []any{}, "warnings": warnings})
	}))
}
