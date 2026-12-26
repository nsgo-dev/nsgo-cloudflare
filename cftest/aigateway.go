package cftest

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() { services = append(services, aiGatewayData) }

// gatewayName is what the API reference says of a gateway's id.
var gatewayName = regexp.MustCompile(`^[a-z0-9_]+(?:-[a-z0-9_]+)*$`)

// gatewayLogs makes count logs, the newest first, one every few minutes before demoTime.
func gatewayLogs(s *Server, count int) []map[string]any {
	kinds := []struct {
		provider, model, path string
		in, out               int
		cost                  float64
	}{
		{"openai", "gpt-5-mini", "chat/completions", 1204, 386, 0.001073},
		{"anthropic", "claude-sonnet-4-5", "v1/messages", 8931, 1240, 0.045393},
		{"workers-ai", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", 640, 212, 0.000665},
		{"google-ai-studio", "gemini-2.5-flash", "v1beta/models/gemini-2.5-flash:generateContent", 2210, 95, 0.000901},
		{"openai", "text-embedding-3-small", "embeddings", 48, 0, 0.00000096},
	}
	logs := make([]map[string]any, count)
	for i := range logs {
		k := kinds[i*7%len(kinds)]
		l := map[string]any{"id": "01KBCD" + strings.ToUpper(s.ID()[12:]), "created_at": demoTime.Add(-time.Duration(i*i*3+i*41) * time.Second), "provider": k.provider, "model": k.model, "path": k.path, "success": true, "cached": false,
			"status_code": 200, "duration": 380 + i*977%4200, "tokens_in": k.in + i*13, "tokens_out": k.out + i*k.out%97, "cost": k.cost, "metadata": "{}", "model_type": "", "request_content_type": "application/json",
			"response_content_type": "application/json", "request_type": "", "step": 0, "custom_cost": false, "collect_log_payload": true}
		switch {
		case i%9 == 4:
			maps.Copy(l, map[string]any{"success": false, "status_code": 429, "tokens_in": nil, "tokens_out": nil, "cost": 0, "duration": 112})
		case i%6 == 3:
			maps.Copy(l, map[string]any{"cached": true, "duration": 14, "cost": 0})
		case i%11 == 7:
			l["collect_log_payload"] = false
		case i == 0:
			l["metadata"] = `{"team":"checkout","user":4821}`
		}
		logs[i] = l
	}
	return logs
}

// aiGatewayEvents are logs as Workers Logs has them, those of the last days. Cloudflare documents the fields of $metadata, but not what else such an event has: the rest is named here as in the API's own logs, which does not say that the real ones are.
func aiGatewayEvents(logs map[string][]map[string]any) []map[string]any {
	now := time.Now().Truncate(time.Second)
	var events []map[string]any
	for _, id := range slices.Sorted(maps.Keys(logs)) {
		for i, l := range logs[id] {
			level, metadata := "info", map[string]any{}
			if l["success"] == false {
				level = "error"
			}
			_ = json.Unmarshal([]byte(l["metadata"].(string)), &metadata)
			source := map[string]any{"gateway": id, "metadata": metadata, "level": level}
			for _, name := range []string{"provider", "model", "path", "success", "cached", "status_code", "duration", "tokens_in", "tokens_out", "cost"} {
				source[name] = l[name]
			}
			events = append(events, map[string]any{"dataset": "ai-gateway", "timestamp": now.Add(l["created_at"].(time.Time).Sub(demoTime)).UnixMilli(), "source": source,
				"$metadata": map[string]any{"id": fmt.Sprintf("01KCEV%s%04d", strings.ToUpper(strings.ReplaceAll(id, "-", "")), i), "level": level, "service": id, "message": fmt.Sprint("POST ", l["path"]), "account": AccountID}})
		}
	}
	return events
}

// aiGatewayUsage answers with the numbers of a gateway: load says how many requests come in a busy hour.
func aiGatewayUsage(load map[string]float64) Handler {
	kinds := []struct {
		provider, model string
		share, in, out  float64
		cost            float64
	}{
		{"openai", "gpt-5-mini", .46, 1200, 380, .0011}, {"anthropic", "claude-sonnet-4-5", .24, 8900, 1240, .0454}, {"workers-ai", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", .16, 640, 210, .0007}, {"google-ai-studio", "gemini-2.5-flash", .1, 2210, 95, .0009}, {"openai", "text-embedding-3-small", .04, 48, 0, .000001},
	}
	return func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Account, Gateway, From, To string }
		}
		r.Decode(&in)
		from, _ := time.Parse(time.RFC3339, in.Variables.From)
		to, _ := time.Parse(time.RFC3339, in.Variables.To)
		if to.Sub(from) > 32*24*time.Hour {
			return Raw("application/json", []byte(`{"data":null,"errors":[{"message":"query time range is too large","path":["viewer","accounts","0","groups"]}]}`))
		}
		if in.Variables.Account != AccountID {
			return analytics(map[string]any{"groups": []any{}, "models": []any{}})
		}
		names := []string{"cost", "cachedRequests", "erroredRequests", "tokensIn", "tokensOut"}
		models := make([]map[string]any, len(kinds))
		for i, k := range kinds {
			models[i] = map[string]any{"count": 0.0, "sum": map[string]float64{}, "dimensions": map[string]any{"provider": k.provider, "model": k.model}}
		}
		groups := groupsOver(in.Query, in.Variables.From, in.Variables.To, func(_ time.Time, n int, busy, hours float64) []map[string]any {
			count, sum := 0.0, map[string]float64{}
			for i, k := range kinds {
				requests := math.Round(load[in.Variables.Gateway] * busy * hours * k.share)
				cached, failed := math.Round(requests*.17), math.Round(requests*.01)
				// A provider was overloaded in the fifteenth hour or day.
				if k.provider == "anthropic" && n%24 == 15 {
					failed = math.Round(requests * .4)
				}
				paid := requests - cached - failed
				one := map[string]float64{"cost": paid * k.cost, "cachedRequests": cached, "erroredRequests": failed, "tokensIn": paid * k.in, "tokensOut": paid * k.out}
				total := models[i]["sum"].(map[string]float64)
				for _, name := range names {
					sum[name] += one[name]
					total[name] += one[name]
				}
				count += requests
				models[i]["count"] = models[i]["count"].(float64) + requests
			}
			if count == 0 {
				return nil
			}
			return []map[string]any{{"count": count, "sum": sum}}
		})
		models = slices.DeleteFunc(models, func(m map[string]any) bool { return m["count"] == 0.0 })
		return analytics(map[string]any{"groups": groups, "models": models})
	}
}

func aiGatewayData(s *Server) {
	s.HandleGraphQL("aiGatewayRequestsAdaptiveGroups", aiGatewayUsage(map[string]float64{"production": 420, "support-bot": 36}))
	// Gateways have their times in another form than everything else.
	at := func(t time.Time) string { return t.UTC().Format(time.DateTime) }
	gateway := func(id string, fields map[string]any) map[string]any {
		g := map[string]any{"id": id, "internal_id": s.ID(), "is_default": false, "created_at": at(demoTime.AddDate(0, -8, 0)), "modified_at": at(demoTime), "cache_invalidate_on_update": false, "cache_ttl": 0, "collect_logs": true,
			"rate_limiting_interval": 0, "rate_limiting_limit": 0, "rate_limiting_technique": "fixed", "authentication": true, "guardrails": nil, "logpush": false, "retry_max_attempts": nil, "store_id": "", "secret_name_format": "id", "secret_name_prefix": id + "_"}
		maps.Copy(g, fields)
		return g
	}
	list := []map[string]any{
		gateway("default", map[string]any{"is_default": true, "modified_at": at(demoTime.AddDate(0, -8, 0))}),
		gateway("production", map[string]any{"cache_ttl": 3600, "rate_limiting_limit": 1000, "rate_limiting_interval": 60, "rate_limiting_technique": "sliding", "retry_max_attempts": 3, "retry_delay": 500, "retry_backoff": "exponential",
			"log_management": 1_000_000, "log_management_strategy": "DELETE_OLDEST", "guardrails": map[string]any{"prompt": map[string]any{"P1": "BLOCK", "S7": "FLAG", "S9": "BLOCK"}, "response": map[string]any{"S7": "FLAG", "S9": "BLOCK"}},
			"dlp":          map[string]any{"enabled": true, "policies": []any{map[string]any{"id": "card-numbers", "enabled": true, "action": "BLOCK", "check": []string{"REQUEST"}, "profiles": []string{"c8932cc4-3312-4152-8041-f3f257122dc4"}}}},
			"spend_limits": map[string]any{"enabled": true, "rules": []any{map[string]any{"id": "daily", "enabled": true, "limit": 50, "limitType": "cost", "window": 86400, "technique": "fixed", "provider": map[string]any{"mode": "filter", "values": []string{"anthropic"}}}}},
			"otel":         []any{map[string]any{"url": "https://otel.example.com/v1/traces?key=demo-collector-key", "headers": map[string]any{"x-api-key": "demo-collector-key"}, "content_type": "protobuf"}}}),
		gateway("support-bot", map[string]any{"cache_ttl": 300, "authentication": false, "modified_at": at(demoTime.AddDate(0, -2, 0))}),
		gateway("experiments", map[string]any{"collect_logs": false, "rate_limiting_limit": 50, "rate_limiting_interval": 600, "modified_at": at(demoTime.AddDate(0, -1, 0))}),
	}
	key := func(gateway, provider, alias, preview string, used any) map[string]any {
		return map[string]any{"id": s.ID(), "gateway_id": gateway, "provider_slug": provider, "alias": alias, "default_config": alias == "default", "secret_id": s.ID(), "secret_name": gateway + "_" + provider + "_" + alias, "secret_preview": preview, "modified_at": demoTime, "last_used_at": used}
	}
	keys := map[string][]map[string]any{"production": {key("production", "openai", "default", "sk-…9fQ2", demoTime.Format(time.DateOnly)), key("production", "openai", "batch", "sk-…t7Lm", nil), key("production", "anthropic", "default", "sk-…c0Xe", demoTime.AddDate(0, 0, -1).Format(time.DateOnly))}}
	logs := map[string][]map[string]any{"production": gatewayLogs(s, 130), "support-bot": gatewayLogs(s, 12)}
	s.events["ai-gateway"] = sync.OnceValue(func() []map[string]any { return aiGatewayEvents(logs) })
	find := func(id string) int {
		return slices.IndexFunc(list, func(g map[string]any) bool { return g["id"] == id })
	}
	aiGatewayRoutes(s, func(gateway string) bool { return find(gateway) >= 0 })
	aiGatewayProviders(s)
	missing := Refuse(http.StatusNotFound, 7002, "Not Found")
	// Both writes need these, and new gateways always have authentication. What else a write has is within what the API's reference allows.
	invalid := func(body map[string]any) bool {
		for _, name := range []string{"cache_invalidate_on_update", "cache_ttl", "collect_logs", "rate_limiting_interval", "rate_limiting_limit"} {
			if _, ok := body[name]; !ok {
				return true
			}
		}
		for name, of := range map[string][2]float64{"cache_ttl": {0, math.MaxInt64}, "rate_limiting_interval": {0, math.MaxInt64}, "rate_limiting_limit": {0, math.MaxInt64}, "retry_max_attempts": {1, 5}, "retry_delay": {0, 60_000}, "log_management": {10_000, 10_000_000}} {
			if n, ok := body[name].(float64); body[name] != nil && (!ok || n < of[0] || n > of[1] || n != math.Trunc(n)) {
				return true
			}
		}
		for name, among := range map[string][]any{"rate_limiting_technique": {"fixed", "sliding"}, "retry_backoff": {"constant", "linear", "exponential"}, "log_management_strategy": {"STOP_INSERTING", "DELETE_OLDEST"}, "workers_ai_billing_mode": {"postpaid", "unified"}} {
			if body[name] != nil && !slices.Contains(among, body[name]) {
				return true
			}
		}
		if body["guardrails"] == nil {
			return false
		}
		guardrails, _ := body["guardrails"].(map[string]any)
		for _, side := range []string{"prompt", "response"} {
			guards, ok := guardrails[side].(map[string]any)
			for _, action := range guards {
				ok = ok && (action == "FLAG" || action == "BLOCK")
			}
			if !ok {
				return true
			}
		}
		return false
	}

	// Its gateways are from before Cloudflare put the logs of new accounts in Workers Logs.
	s.Handle("GET /accounts/{account}/ai-gateway/logging-state", func(*Request) Response {
		return Result(map[string]any{"platform": "legacy", "migrated_at": nil, "migration_available": true})
	})
	s.Handle("GET /accounts/{account}/ai-gateway/gateways", func(r *Request) Response { return Page(r, list) })
	s.Handle("POST /accounts/{account}/ai-gateway/gateways", func(r *Request) Response {
		body := map[string]any{}
		r.Decode(&body)
		id, _ := body["id"].(string)
		switch {
		case !gatewayName.MatchString(id) || len(id) > 64 || invalid(body):
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		case body["authentication"] == false:
			return Refuse(http.StatusBadRequest, 7001, "New gateways must have authentication enabled")
		case find(id) >= 0:
			return Refuse(http.StatusConflict, 7003, "A gateway with this ID already exists")
		}
		body["authentication"], body["created_at"], body["modified_at"] = true, at(demoTime), at(demoTime)
		list = append(list, gateway(id, body))
		return Result(list[len(list)-1])
	})
	s.Handle("GET /accounts/{account}/ai-gateway/gateways/{id}", func(r *Request) Response {
		if i := find(r.PathValue("id")); i >= 0 {
			return Result(list[i])
		}
		return missing
	})
	s.Handle("PUT /accounts/{account}/ai-gateway/gateways/{id}", func(r *Request) Response {
		i := find(r.PathValue("id"))
		if i < 0 {
			return missing
		}
		body := map[string]any{}
		r.Decode(&body)
		old := list[i]
		if invalid(body) || old["authentication"] == true && body["authentication"] == false {
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		}
		if _, ok := body["authentication"]; !ok {
			body["authentication"] = old["authentication"]
		}
		maps.Copy(body, map[string]any{"internal_id": old["internal_id"], "is_default": old["is_default"], "created_at": old["created_at"], "modified_at": at(demoTime)})
		// What a request leaves out goes back to its default.
		list[i] = gateway(r.PathValue("id"), body)
		return Result(list[i])
	})
	s.Handle("DELETE /accounts/{account}/ai-gateway/gateways/{id}", func(r *Request) Response {
		i := find(r.PathValue("id"))
		if i < 0 {
			return missing
		}
		gone := list[i]
		list = slices.Delete(list, i, i+1)
		delete(logs, r.PathValue("id"))
		delete(keys, r.PathValue("id"))
		return Result(gone)
	})

	// The gateways find the secrets of their keys by name. Those of the demo's own keys are not in the Secrets Store here.
	inKeys := func(pattern string, do func(r *Request, i int) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/ai-gateway/gateways/{id}/provider_configs"+path, func(r *Request) Response {
			if find(r.PathValue("id")) < 0 {
				return missing
			}
			i := slices.IndexFunc(keys[r.PathValue("id")], func(k map[string]any) bool { return k["id"] == r.PathValue("key") })
			if i < 0 && path != "" {
				return missing
			}
			return do(r, i)
		})
	}
	inKeys("GET ", func(r *Request, _ int) Response { return Page(r, keys[r.PathValue("id")]) })
	inKeys("POST ", func(r *Request, _ int) Response {
		var in struct {
			Provider string `json:"provider_slug"`
			Alias    string
			Default  *bool `json:"default_config"`
		}
		r.Decode(&in)
		g := list[find(r.PathValue("id"))]
		dash := "_"
		if g["secret_name_format"] == "internal_id" {
			dash = "-"
		}
		name := fmt.Sprint(g["secret_name_prefix"], in.Provider, dash, in.Alias)
		at := slices.IndexFunc(*s.secrets, func(m map[string]any) bool { return m["name"] == name })
		if in.Provider == "" || in.Alias == "" || in.Default == nil || at < 0 || slices.ContainsFunc(keys[r.PathValue("id")], func(k map[string]any) bool { return k["secret_name"] == name }) {
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		}
		k := key(r.PathValue("id"), in.Provider, in.Alias, "sk-…"+(*s.secrets)[at]["id"].(string)[28:], nil)
		k["secret_id"], k["secret_name"] = (*s.secrets)[at]["id"], name
		keys[r.PathValue("id")] = append(keys[r.PathValue("id")], k)
		return Result(k)
	})
	inKeys("PUT /{key}", func(r *Request, i int) Response {
		var in struct{ Secret string }
		r.Decode(&in)
		if in.Secret == "" {
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		}
		k := keys[r.PathValue("id")][i]
		k["secret_preview"], k["modified_at"] = "sk-…"+s.ID()[28:], time.Now().UTC()
		return Result(k)
	})
	inKeys("DELETE /{key}", func(r *Request, i int) Response {
		k := keys[r.PathValue("id")][i]
		keys[r.PathValue("id")] = slices.Delete(keys[r.PathValue("id")], i, i+1)
		*s.secrets = slices.DeleteFunc(*s.secrets, func(m map[string]any) bool { return m["name"] == k["secret_name"] })
		return Result(k)
	})

	// ratings are the feedback on logs, which no log says of itself.
	ratings := map[any]float64{}
	// kept reports whether a log passes the filters of q, and what is wrong with them. Each has one value.
	kept := func(q url.Values) (func(l map[string]any) bool, bool) {
		keys, operators, values := q["filters.key"], q["filters.operator"], q["filters.value"]
		if len(keys) != len(operators) || len(keys) != len(values) {
			return nil, false
		}
		for i := range keys {
			if !slices.Contains([]string{"provider", "model", "success", "cached", "created_at"}, keys[i]) || !slices.Contains([]string{"eq", "gt", "lt"}, operators[i]) {
				return nil, false
			}
		}
		return func(l map[string]any) bool {
			for i, name := range keys {
				order := strings.Compare(fmt.Sprint(l[name]), values[i])
				if at, ok := l[name].(time.Time); ok {
					to, _ := time.Parse(time.RFC3339, values[i])
					order = at.Compare(to)
				}
				if order != map[string]int{"eq": 0, "gt": 1, "lt": -1}[operators[i]] {
					return false
				}
			}
			return true
		}, true
	}
	s.Handle("DELETE /accounts/{account}/ai-gateway/gateways/{id}/logs", func(r *Request) Response {
		if find(r.PathValue("id")) < 0 {
			return missing
		}
		most := 10_000
		if limit := r.URL.Query().Get("limit"); limit != "" {
			most, _ = strconv.Atoi(limit)
		}
		keep, ok := kept(r.URL.Query())
		if !ok || most < 1 || most > 10_000 {
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		}
		// The oldest go first.
		all := logs[r.PathValue("id")]
		for i := len(all) - 1; i >= 0 && most > 0; i-- {
			if keep(all[i]) {
				all = slices.Delete(all, i, i+1)
				most--
			}
		}
		logs[r.PathValue("id")] = all
		return Raw("application/json", []byte(`{"success":true}`))
	})
	s.Handle("PATCH /accounts/{account}/ai-gateway/gateways/{id}/logs/{log}", func(r *Request) Response {
		if !slices.ContainsFunc(logs[r.PathValue("id")], func(l map[string]any) bool { return l["id"] == r.PathValue("log") }) {
			return missing
		}
		var in struct{ Feedback *float64 }
		r.Decode(&in)
		switch {
		case in.Feedback == nil:
			delete(ratings, r.PathValue("log"))
		case math.Abs(*in.Feedback) > 1:
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		default:
			ratings[r.PathValue("log")] = *in.Feedback
		}
		return Result(map[string]any{})
	})
	s.Handle("GET /accounts/{account}/ai-gateway/gateways/{id}/logs", func(r *Request) Response {
		if find(r.PathValue("id")) < 0 {
			return missing
		}
		q := r.URL.Query()
		filtered, ok := kept(q)
		if !ok {
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		}
		var found []map[string]any
		for _, l := range logs[r.PathValue("id")] {
			keep := filtered(l) && (q.Get("feedback") == "" || fmt.Sprint(ratings[l["id"]]) == q.Get("feedback")) && (q.Get("provider") == "" || l["provider"] == q.Get("provider")) && (q.Get("model") == "" || l["model"] == q.Get("model"))
			for _, name := range []string{"success", "cached"} {
				if q.Has(name) && strconv.FormatBool(l[name].(bool)) != q.Get(name) {
					keep = false
				}
			}
			at := l["created_at"].(time.Time)
			if until, err := time.Parse(time.RFC3339, q.Get("end_date")); err == nil && at.After(until) {
				keep = false
			}
			if since, err := time.Parse(time.RFC3339, q.Get("start_date")); err == nil && at.Before(since) {
				keep = false
			}
			if text := strings.ToLower(fmt.Sprint(l["provider"], " ", l["model"], " ", l["path"], " ", l["metadata"])); !strings.Contains(text, strings.ToLower(q.Get("search"))) {
				keep = false
			}
			if keep {
				found = append(found, l)
			}
		}
		return Page(r, found)
	})
	body := func(which string) Handler {
		return func(r *Request) Response {
			i := slices.IndexFunc(logs[r.PathValue("id")], func(l map[string]any) bool { return l["id"] == r.PathValue("log") })
			if i < 0 || logs[r.PathValue("id")][i]["collect_log_payload"] == false {
				return missing
			}
			l := logs[r.PathValue("id")][i]
			switch {
			case which == "request":
				return Raw("application/json", fmt.Appendf(nil, `{"model":%q,"messages":[{"role":"system","content":"You answer questions about orders. Be brief."},{"role":"user","content":"Where is order 1042? It should have been here on Tuesday."}],"temperature":0.2,"max_tokens":1024}`, l["model"]))
			case l["success"] == false:
				return Raw("application/json", []byte(`{"error":{"message":"Rate limit reached for requests per minute","type":"requests","code":"rate_limit_exceeded"}}`))
			}
			return Raw("application/json", fmt.Appendf(nil, `{"id":"chatcmpl-8Zq1","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"Order 1042 left the warehouse on Monday and is out for delivery today."},"finish_reason":"stop"}],"usage":{"prompt_tokens":%v,"completion_tokens":%v}}`, l["model"], l["tokens_in"], l["tokens_out"]))
		}
	}
	s.Handle("GET /accounts/{account}/ai-gateway/gateways/{id}/logs/{log}/request", body("request"))
	s.Handle("GET /accounts/{account}/ai-gateway/gateways/{id}/logs/{log}/response", body("response"))
}
