package cftest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

func init() { services = append(services, aiSearchData) }

// searchInstance is an AI Search instance with what it holds.
type searchInstance struct {
	fields   map[string]any
	items    []map[string]any
	jobs     []map[string]any
	passages []searchPassage
	// looks counts how often a sync that goes on was asked for; it ends at the third.
	looks  int
	synced time.Time
}

// searchPassage is a piece of an item's text.
type searchPassage struct{ key, text string }

// aiSearchData answers AI Search: a documentation website, a support bucket and uploaded files in the default namespace, and a customer's instance in another.
func aiSearchData(s *Server) {
	const root = "/accounts/{account}/ai-search"
	ago := func(d time.Duration) time.Time { return demoTime.Add(-d) }
	const day = 24 * time.Hour
	namespaces := []map[string]any{
		{"name": "default", "description": nil, "created_at": ago(210 * day)},
		{"name": "customers", "description": "One instance for each customer", "created_at": ago(60 * day)},
	}
	tokens := []map[string]any{{"id": s.uuid(), "name": "AI Search Service API Token", "cf_api_id": s.ID(), "enabled": true, "legacy": false, "created_at": ago(200 * day), "modified_at": ago(200 * day)}}
	var instances []*searchInstance

	add := func(namespace, id string, kind, source any, params map[string]any, created time.Time) *searchInstance {
		x := &searchInstance{fields: map[string]any{"id": id, "namespace": namespace, "type": kind, "source": source, "source_params": params, "status": "ready", "enable": true, "paused": false, "created_at": created, "modified_at": created,
			"embedding_model": "@cf/qwen/qwen3-embedding-0.6b", "ai_search_model": "@cf/zai-org/glm-4.7-flash", "sync_interval": 86400, "max_num_results": 10, "score_threshold": 0.4, "token_id": nil}}
		if kind == "r2" {
			x.fields["token_id"] = tokens[0]["id"]
		}
		instances = append(instances, x)
		return x
	}
	item := func(x *searchInstance, key, status, problem string, size, chunks int, at time.Time) {
		i := map[string]any{"id": s.ID(), "key": key, "status": status, "checksum": s.ID(), "chunks_count": chunks, "file_size": size, "created_at": x.fields["created_at"], "last_seen_at": at, "metadata": map[string]any{}, "namespace": x.fields["namespace"], "next_action": nil,
			"source_id": fmt.Sprintf("%v:%v", x.fields["type"], x.fields["source"])}
		if x.fields["type"] == nil {
			i["source_id"] = "builtin"
		}
		if problem != "" {
			i["error"], i["chunks_count"] = problem, nil
		}
		x.items = append(x.items, i)
	}
	job := func(x *searchInstance, source string, started time.Time, took time.Duration, reason string) {
		x.jobs = append(x.jobs, map[string]any{"id": s.uuid(), "source": source, "started_at": started, "last_seen_at": started.Add(took), "ended_at": started.Add(took), "end_reason": reason})
	}

	docs := add("default", "acme-docs", "web-crawler", "https://docs.example.com", map[string]any{"web_crawler": map[string]any{"parse_type": "sitemap"}}, ago(180*day))
	item(docs, "https://docs.example.com/account/sign-in", "error", "blocked_by_turnstile", 0, 0, ago(5*time.Hour))
	item(docs, "https://docs.example.com/status/history", "error", "http_5xx", 0, 0, ago(5*time.Hour))
	item(docs, "https://docs.example.com/changelog", "outdated", "", 48_213, 21, ago(5*time.Hour))
	for i, page := range []string{"", "returns", "returns/refunds", "shipping", "shipping/abroad", "orders", "orders/cancel", "payments", "payments/invoices", "gift-cards", "warranty", "sizes"} {
		item(docs, strings.TrimSuffix("https://docs.example.com/"+page, "/"), "completed", "", 9_800+i*1_731, 4+i%5, ago(5*time.Hour))
	}
	for i := range 45 {
		item(docs, fmt.Sprintf("https://docs.example.com/products/%03d", i+101), "completed", "", 4_096+i*97, 2+i%3, ago(5*time.Hour))
	}
	for i := range 6 {
		job(docs, "schedule", ago(5*time.Hour+time.Duration(i)*day), time.Duration(140+i*9)*time.Second, "completed")
	}
	docs.jobs[2]["source"] = "user"
	docs.passages = []searchPassage{
		{"https://docs.example.com/returns", "Returns are free for 30 days after delivery. Print the label from your order's page, close the parcel with the original tape, and drop it at any pickup point.\n\nItems made to order cannot be returned."},
		{"https://docs.example.com/returns/refunds", "A refund for returns goes to the card that paid within 5 working days after the parcel reaches our warehouse. Gift cards are refunded as a new gift card."},
		{"https://docs.example.com/shipping", "Orders placed before 14:00 ship the same day. Delivery takes 1 to 3 working days, and shipping is free from 50 EUR."},
		{"https://docs.example.com/warranty", "Every product has a warranty of two years. Write to support with the order's number and a picture of the fault."},
	}

	support := add("default", "support-assistant", "r2", "acme-assets", map[string]any{"prefix": "support/"}, ago(48*day))
	item(support, "support/returns-policy.pdf", "completed", "", 412_880, 18, ago(26*time.Hour))
	item(support, "support/price-list-2026.xlsx", "completed", "", 88_340, 9, ago(26*time.Hour))
	item(support, "support/catalogue-print.pdf", "error", "over_size", 58_720_256, 0, ago(26*time.Hour))
	item(support, "support/contract-template.pdf", "error", "file_is_password_locked", 210_044, 0, ago(26*time.Hour))
	item(support, "support/opening-hours.md", "completed", "", 1_204, 1, ago(26*time.Hour))
	job(support, "schedule", ago(26*time.Hour), 42*time.Second, "completed")
	support.fields["paused"], support.fields["ai_search_model"] = true, "@cf/openai/gpt-oss-120b"
	support.passages = []searchPassage{{"support/returns-policy.pdf", "Customers can return unused goods within 30 days. Returns after that need a manager's approval."}}

	handbook := add("default", "staff-handbook", nil, nil, nil, ago(20*day))
	item(handbook, "holidays.md", "completed", "", 5_120, 3, ago(20*day))
	item(handbook, "expenses.docx", "completed", "", 31_744, 6, ago(19*day))
	handbook.fields["ai_search_model"] = nil

	northwind := add("customers", "northwind", "r2", "acme-customer-records", map[string]any{"r2_jurisdiction": "eu", "prefix": "northwind/"}, ago(33*day))
	item(northwind, "northwind/agreement.pdf", "completed", "", 204_800, 12, ago(9*time.Hour))
	job(northwind, "schedule", ago(9*time.Hour), 11*time.Second, "completed")

	known := func(r *Request) bool {
		return r.PathValue("account") == AccountID && slices.ContainsFunc(namespaces, func(n map[string]any) bool { return n["name"] == r.PathValue("namespace") })
	}
	noNamespace := func() Response { return Refuse(http.StatusNotFound, 7063, "namespace_not_found") }
	on := func(pattern string, do func(r *Request, x *searchInstance) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" "+root+"/namespaces/{namespace}/instances/{instance}"+path, func(r *Request) Response {
			if !known(r) {
				return noNamespace()
			}
			i := slices.IndexFunc(instances, func(x *searchInstance) bool {
				return x.fields["namespace"] == r.PathValue("namespace") && x.fields["id"] == r.PathValue("instance")
			})
			if i < 0 {
				return Refuse(http.StatusNotFound, 7002, "ai_search_not_found")
			}
			return do(r, instances[i])
		})
	}
	s.Handle("GET "+root+"/namespaces", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, namespaces[:1])
		}
		return Page(r, namespaces)
	})
	s.Handle("GET "+root+"/tokens", func(r *Request) Response { return Page(r, tokens) })
	s.Handle("GET "+root+"/namespaces/{namespace}/instances", func(r *Request) Response {
		if r.PathValue("account") == AccountID && !known(r) {
			return noNamespace()
		}
		list := []map[string]any{}
		for _, x := range instances {
			if r.PathValue("account") == AccountID && x.fields["namespace"] == r.PathValue("namespace") {
				list = append(list, x.fields)
			}
		}
		return Page(r, list)
	})
	start := func(x *searchInstance, source string) map[string]any {
		now := time.Now().UTC()
		x.looks, x.synced = 0, now
		j := map[string]any{"id": s.uuid(), "source": source, "started_at": now, "last_seen_at": now}
		x.jobs = append([]map[string]any{j}, x.jobs...)
		return j
	}
	s.Handle("POST "+root+"/namespaces/{namespace}/instances", func(r *Request) Response {
		var in struct {
			ID, Type, Source string
			Params           map[string]any `json:"source_params"`
		}
		r.Decode(&in)
		if !known(r) {
			return noNamespace()
		}
		if !regexp.MustCompile(`^[a-z0-9_]+(-[a-z0-9_]+)*$`).MatchString(in.ID) || len(in.ID) > 64 {
			return Refuse(http.StatusBadRequest, 7001, "id: Invalid string")
		}
		if slices.ContainsFunc(instances, func(x *searchInstance) bool {
			return x.fields["namespace"] == r.PathValue("namespace") && x.fields["id"] == in.ID
		}) {
			return Refuse(http.StatusBadRequest, 7022, "ai_search_with_this_name_already_exist")
		}
		if len(instances) >= 100 {
			return Refuse(http.StatusForbidden, 7013, "max_instances_reached")
		}
		found := []string{"index.md", "about.md", "help/contact.md"}
		var kind, source any
		switch in.Type {
		case "r2":
			if len(tokens) == 0 {
				return Refuse(http.StatusBadRequest, 7012, "ai_search_instance_invalid_token")
			}
			if !slices.Contains([]string{"acme-assets", "acme-backups", "acme-customer-records", "acme-lakehouse"}, in.Source) {
				return Refuse(http.StatusBadRequest, 7111, "source_is_not_a_valid_url_or_existing_r2_bucket")
			}
			kind, source = in.Type, in.Source
		case "web-crawler":
			u, err := url.Parse(in.Source)
			if err != nil || u.Host == "" {
				return Refuse(http.StatusBadRequest, 7024, "invalid_domain")
			}
			crawler, _ := in.Params["web_crawler"].(map[string]any)
			switch host := u.Hostname(); {
			case host != "example.com" && !strings.HasSuffix(host, ".example.com") && host != "acme-shop.example":
				return Refuse(http.StatusBadRequest, 7023, "domain_not_owned_by_user")
			case host == "acme-shop.example" && crawler["parse_type"] != "discover":
				return Refuse(http.StatusBadRequest, 7028, "missing_sitemap")
			}
			kind, source = in.Type, in.Source
			for i, page := range []string{"", "/about", "/help/contact"} {
				found[i] = strings.TrimSuffix(in.Source, "/") + page
			}
		}
		x := add(r.PathValue("namespace"), in.ID, kind, source, in.Params, time.Now().UTC())
		if kind != nil {
			for i, key := range found {
				item(x, key, "queued", "", 2_048+i*300, 0, time.Now().UTC())
			}
			start(x, "user")
			x.synced = time.Time{}
		}
		return Result(x.fields)
	})
	on("GET ", func(_ *Request, x *searchInstance) Response { return Result(x.fields) })
	on("DELETE ", func(_ *Request, x *searchInstance) Response {
		instances = slices.DeleteFunc(instances, func(o *searchInstance) bool { return o == x })
		return Result(x.fields)
	})
	on("GET /stats", func(_ *Request, x *searchInstance) Response {
		counts := map[string]any{"queued": 0, "running": 0, "completed": 0, "error": 0, "skipped": 0, "outdated": 0, "degraded": false, "last_activity": demoTime}
		for _, i := range x.items {
			status := i["status"].(string)
			counts[status] = counts[status].(int) + 1
		}
		return Result(counts)
	})
	on("GET /items", func(r *Request, x *searchInstance) Response {
		q := r.URL.Query()
		return Page(r, slices.DeleteFunc(slices.Clone(x.items), func(i map[string]any) bool {
			return q.Get("status") != "" && i["status"] != q.Get("status") || !strings.Contains(strings.ToLower(i["key"].(string)), strings.ToLower(q.Get("search")))
		}))
	})
	onItem := func(pattern string, do func(r *Request, x *searchInstance, i map[string]any) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		on(method+" /items/{item}"+path, func(r *Request, x *searchInstance) Response {
			i := slices.IndexFunc(x.items, func(i map[string]any) bool { return i["id"] == r.PathValue("item") })
			if i < 0 {
				return Refuse(http.StatusNotFound, 7041, "item_not_found")
			}
			return do(r, x, x.items[i])
		})
	}
	onItem("PATCH ", func(_ *Request, _ *searchInstance, i map[string]any) Response {
		i["status"], i["next_action"] = "queued", "INDEX"
		delete(i, "error")
		return Result(i)
	})
	onItem("GET /logs", func(_ *Request, _ *searchInstance, i map[string]any) Response {
		at := i["last_seen_at"].(time.Time)
		entry := func(action string, problem, message any, after time.Duration) map[string]any {
			return map[string]any{"action": action, "errorType": problem, "message": message, "fileKey": i["key"], "chunkCount": i["chunks_count"], "processingTimeMs": 640, "timestamp": at.Add(after)}
		}
		last := entry("INDEX", nil, "File indexed", 2*time.Second)
		if problem, failed := i["error"]; failed {
			says := map[any]string{"http_5xx": "The server answered 503 Service Unavailable", "blocked_by_turnstile": "The page asked for a Turnstile challenge", "over_size": "The file has 56 MB, more than AI Search indexes", "file_is_password_locked": "The file needs a password"}[problem]
			last = entry("INDEX", problem, says, 2*time.Second)
		} else if i["status"] == "queued" {
			last = entry("INDEX", nil, "File queued", 0)
		}
		return envelope(http.StatusOK, map[string]any{"result": []any{last, entry("INDEX", nil, "Processing started", 0)}, "result_info": map[string]any{"count": 2, "per_page": 100, "cursor": nil, "truncated": false}})
	})
	look := func(x *searchInstance) {
		if len(x.jobs) > 0 && x.jobs[0]["ended_at"] == nil {
			if x.looks++; x.looks == 3 {
				x.jobs[0]["ended_at"], x.jobs[0]["end_reason"] = time.Now().UTC(), "completed"
				for _, i := range x.items {
					if i["status"] == "queued" || i["status"] == "outdated" {
						i["status"], i["next_action"], i["chunks_count"], i["last_seen_at"] = "completed", nil, 4, time.Now().UTC()
					}
				}
			}
		}
	}
	on("GET /jobs", func(r *Request, x *searchInstance) Response {
		look(x)
		return Page(r, x.jobs)
	})
	on("GET /jobs/{job}", func(r *Request, x *searchInstance) Response {
		look(x)
		i := slices.IndexFunc(x.jobs, func(j map[string]any) bool { return j["id"] == r.PathValue("job") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 7021, "job_not_found")
		}
		return Result(x.jobs[i])
	})
	on("POST /jobs", func(_ *Request, x *searchInstance) Response {
		if time.Since(x.synced) < 30*time.Second {
			return Refuse(http.StatusTooManyRequests, 7020, "sync_in_cooldown")
		}
		return Result(start(x, "user"))
	})
	on("POST /search", func(r *Request, x *searchInstance) Response {
		var in struct{ Query string }
		r.Decode(&in)
		if in.Query == "" {
			return Refuse(http.StatusBadRequest, 7039, "missing_user_query")
		}
		return Result(map[string]any{"chunks": x.find(in.Query), "query_kind": "text", "search_query": in.Query})
	})
	on("POST /chat/completions", func(r *Request, x *searchInstance) Response {
		var in struct {
			Messages []struct{ Role, Content string }
			Stream   bool
		}
		r.Decode(&in)
		if len(in.Messages) == 0 {
			return Refuse(http.StatusBadRequest, 7038, "missing_user_query")
		}
		return x.answer(in.Messages[len(in.Messages)-1].Content, in.Stream)
	})
}

// find returns the passages that share a longer word with query, best first.
func (x *searchInstance) find(query string) []map[string]any {
	found := []map[string]any{}
	words := func(text string) []string {
		return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) })
	}
	for n, p := range x.passages {
		score, has := 0.0, words(p.text)
		for _, word := range words(query) {
			if len(word) > 3 && slices.Contains(has, word) {
				score = max(score, 0.5) + 0.12
			}
		}
		if score > 0 {
			score = min(score, 0.97) - float64(n)*0.03
			found = append(found, map[string]any{"id": fmt.Sprintf("chunk-%03d", n+1), "type": "text", "score": score, "text": p.text, "item": map[string]any{"key": p.key, "timestamp": demoTime.UnixMilli()}, "scoring_details": map[string]any{"vector_score": score}})
		}
	}
	slices.SortStableFunc(found, func(a, b map[string]any) int { return cmp.Compare(b["score"].(float64), a["score"].(float64)) })
	return found
}

// answer is a chat's, as one object or streamed as Cloudflare does: the chunks, then the text piece by piece.
func (x *searchInstance) answer(question string, stream bool) Response {
	chunks := x.find(question)
	text := "I could not find anything about this in the indexed content."
	if len(chunks) > 0 {
		text = "**In short:** " + strings.ReplaceAll(chunks[0]["text"].(string), "\n\n", " ")
	}
	model, _ := x.fields["ai_search_model"].(string)
	model = cmp.Or(model, "@cf/zai-org/glm-4.7-flash")
	if !stream {
		body, _ := json.Marshal(map[string]any{"id": "id-1", "model": model, "object": "chat.completion", "chunks": chunks, "choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": text}}}})
		return Raw("application/json", body)
	}
	var b bytes.Buffer
	first, _ := json.Marshal(chunks)
	fmt.Fprintf(&b, "event: chunks\ndata: %s\n\n", first)
	for _, w := range strings.SplitAfter(text, " ") {
		data, _ := json.Marshal(map[string]any{"id": "id-1", "model": model, "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": w}}}})
		fmt.Fprintf(&b, "data: %s\n\n", data)
	}
	b.WriteString("data: [DONE]\n\n")
	return Raw("text/event-stream", b.Bytes())
}
