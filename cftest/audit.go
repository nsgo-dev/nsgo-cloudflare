package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, auditData) }

// auditData is a month of an account's changes up to now, since the log is read by how long ago something was. Version 2 of the log answers; version 1 has a few entries of its own, for an account made to lack the other.
func auditData(s *Server) {
	now := time.Now().UTC().Truncate(time.Second)
	at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
	const day = 24 * time.Hour
	dana := map[string]any{"id": UserID, "type": "user", "email": "dana@example.com", "ip_address": "192.0.2.14", "context": "dash"}
	lee := map[string]any{"id": "8f3c1f0f5b8b4b1a9d1e5a7c2b6d4e90", "type": "user", "email": "lee@example.com", "ip_address": "2001:db8::4c1e", "context": "dash"}
	ci := map[string]any{"id": AccountID, "type": "account", "ip_address": "198.51.100.23", "context": "api_token", "token": map[string]any{"id": "5d0c2f1ab7e84c3d9a6f1e2b3c4d5e6f", "name": "CI deploys"}}
	system := map[string]any{"type": "system"}
	record := func(content string, ttl int, proxied bool) map[string]any {
		return map[string]any{"id": "9e107d9d372bb6826bd81d3542a419d6", "name": "www.example.com", "type": "CNAME", "content": content, "ttl": ttl, "proxied": proxied, "settings": map[string]any{"flatten_cname": false}}
	}
	answer := func(result any) map[string]any {
		return map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result}
	}
	var entries []map[string]any
	n := 0
	add := func(ago time.Duration, actor map[string]any, kind, description, result, method, uri string, resource map[string]any, zoned bool) {
		n++
		e := map[string]any{"id": fmt.Sprintf("3f1c0f6e-7a52-4b0e-9d5c-%012d", n), "account": map[string]any{"id": AccountID, "name": "Acme Labs"},
			"action": map[string]any{"type": kind, "description": description, "result": result, "time": at(ago)}, "actor": actor, "resource": resource,
			"raw": map[string]any{"cf_ray_id": fmt.Sprintf("8c1f%012x", n*7919), "method": method, "status_code": map[string]int{"success": 200, "failure": 500}[result], "uri": uri, "user_agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0 Safari/605.1.15"}}
		if actor["context"] == "api_token" {
			e["raw"].(map[string]any)["user_agent"] = "wrangler/5.12.0"
		}
		if zoned {
			e["zone"] = map[string]any{"id": ZoneID, "name": "example.com"}
		}
		entries = append(entries, e)
	}
	const accounts, zones = "/client/v4/accounts/" + AccountID, "/client/v4/zones/" + ZoneID
	www := func(content string, ttl int, proxied bool, request map[string]any) map[string]any {
		return map[string]any{"id": "9e107d9d372bb6826bd81d3542a419d6", "product": "dns", "type": "dns_records", "scope": "zones", "request": request, "response": answer(record(content, ttl, proxied))}
	}
	add(7*time.Minute, dana, "update", "Update DNS record", "success", "PATCH", zones+"/dns_records/9e107d9d372bb6826bd81d3542a419d6", www("acme-web.pages.dev", 1, true, map[string]any{"content": "acme-web.pages.dev", "ttl": 1, "proxied": true}), true)
	add(26*time.Minute, ci, "update", "Upload Worker script", "success", "PUT", accounts+"/workers/scripts/acme-api", map[string]any{"id": "acme-api", "product": "workers", "type": "scripts", "scope": "accounts", "response": answer(map[string]any{"id": "acme-api", "etag": "777f24a43bef5f69174aa69ceaf1dea67968d510a31d1vw3e49d34a0187c06c1", "startup_time_ms": 14})}, false)
	add(3*time.Hour, lee, "create", "Create API token", "success", "POST", "/client/v4/user/tokens", map[string]any{"id": "b5b1d6d2c9f94f0f8f7a9d1f4f8b1c3e", "product": "api_tokens", "type": "tokens", "scope": "user", "request": map[string]any{"name": "Contractor", "policies": []any{map[string]any{"effect": "allow"}}}}, false)
	add(5*time.Hour, dana, "delete", "Delete R2 bucket", "failure", "DELETE", accounts+"/r2/buckets/acme-archive", map[string]any{"id": "acme-archive", "product": "r2", "type": "buckets", "scope": "accounts"}, false)
	add(9*time.Hour, system, "update", "Renew edge certificate", "success", "", "", map[string]any{"id": "e6f1c9f0-6c3a-4c62-9d7b-2e6f7a5d1c11", "product": "ssl", "type": "certificate_packs", "scope": "zones"}, true)
	add(22*time.Hour, lee, "view", "Get audit logs", "success", "GET", accounts+"/logs/audit", map[string]any{"product": "logs", "type": "audit", "scope": "accounts"}, false)
	add(day+2*time.Hour, dana, "delete", "Delete DNS record", "success", "DELETE", zones+"/dns_records/1f3870be274f6c49b3e31a0c6728957f", map[string]any{"id": "1f3870be274f6c49b3e31a0c6728957f", "product": "dns", "type": "dns_records", "scope": "zones", "response": answer(map[string]any{"id": "1f3870be274f6c49b3e31a0c6728957f"})}, true)
	add(2*day, lee, "create", "Add member", "success", "POST", accounts+"/members", map[string]any{"id": "4536bcfad5faccb111b47003c79917fa", "product": "members", "type": "members", "scope": "accounts", "request": map[string]any{"email": "sam@example.com", "roles": []any{"3536bcfad5faccb999b47003c79917fb"}, "status": "pending"}}, false)
	add(6*day, dana, "update", "Update DNS record", "success", "PATCH", zones+"/dns_records/9e107d9d372bb6826bd81d3542a419d6", www("origin.example.com", 300, false, map[string]any{"ttl": 300}), true)
	add(8*day, dana, "create", "Create DNS record", "success", "POST", zones+"/dns_records", map[string]any{"id": "1f3870be274f6c49b3e31a0c6728957f", "product": "dns", "type": "dns_records", "scope": "zones", "request": map[string]any{"name": "old.example.com", "type": "A", "content": "192.0.2.80", "ttl": 3600}}, true)
	for i := range 130 {
		ago := 40*time.Hour + time.Duration(i)*5*time.Hour
		add(ago, ci, "update", "Upload Worker script", "success", "PUT", accounts+"/workers/scripts/acme-api", map[string]any{"id": "acme-api", "product": "workers", "type": "scripts", "scope": "accounts", "response": answer(map[string]any{"id": "acme-api", "etag": fmt.Sprintf("%064x", 1<<40+i*104729), "startup_time_ms": 11 + i%5})}, false)
	}
	action := func(e map[string]any) map[string]any { return e["action"].(map[string]any) }
	slices.SortStableFunc(entries, func(a, b map[string]any) int {
		return strings.Compare(action(b)["time"].(string), action(a)["time"].(string))
	})

	// within keeps the entries of the request's window, which both versions of the API want as days or times.
	within := func(r *Request, list []map[string]any, when func(map[string]any) string) []map[string]any {
		bound := func(name string) (time.Time, bool) {
			text := r.URL.Query().Get(name)
			if t, err := time.Parse(time.RFC3339, text); err == nil {
				return t, true
			}
			t, err := time.Parse(time.DateOnly, text)
			return t, err == nil
		}
		since, from := bound("since")
		before, to := bound("before")
		var found []map[string]any
		for _, e := range list {
			t, _ := time.Parse(time.RFC3339, when(e))
			if (!from || !t.Before(since)) && (!to || !t.After(before)) {
				found = append(found, e)
			}
		}
		if r.URL.Query().Get("direction") == "asc" {
			slices.Reverse(found)
		}
		return found
	}
	timeOf := func(e map[string]any) string { return action(e)["time"].(string) }
	unbounded := func(r *Request) bool {
		q := r.URL.Query()
		return q.Get("since") == "" || q.Get("before") == ""
	}
	// Version 2 gives its errors no codes.
	refuse := func(status int, message string) Response {
		return envelope(status, map[string]any{"success": false, "errors": []map[string]any{{"message": message}}})
	}
	s.Handle("GET /accounts/{account}/logs/audit", func(r *Request) Response {
		if unbounded(r) {
			return refuse(http.StatusBadRequest, "since and before are required")
		}
		q := r.URL.Query()
		one := func(value any, name string) bool {
			text, _ := value.(string)
			return (!q.Has(name) || slices.Contains(q[name], text)) && (!q.Has(name+".not") || !slices.Contains(q[name+".not"], text))
		}
		return Page(r, slices.DeleteFunc(within(r, entries, timeOf), func(e map[string]any) bool {
			actor := e["actor"].(map[string]any)
			return !one(action(e)["type"], "action_type") || !one(action(e)["result"], "action_result") || !one(actor["email"], "actor_email") || !one(actor["ip_address"], "actor_ip_address") || !one(tokenName(actor), "actor_token_name") ||
				!one(e["resource"].(map[string]any)["product"], "resource_product") || !one(e["resource"].(map[string]any)["id"], "resource_id") || !one(zoneOf(e)["id"], "zone_id") || !one(zoneOf(e)["name"], "zone_name")
		}))
	})
	s.Handle("GET /accounts/{account}/logs/audit/product_categories", func(*Request) Response {
		group := func(value, label string, products ...string) map[string]any {
			list := []map[string]string{}
			for i := 0; i < len(products); i += 2 {
				list = append(list, map[string]string{"value": products[i], "label": products[i+1]})
			}
			return map[string]any{"value": value, "label": label, "products": list}
		}
		return Result([]map[string]any{group("account", "Account", "api_tokens", "API tokens", "logs", "Logs", "members", "Members"), group("developer", "Developer platform", "r2", "R2", "workers", "Workers"), group("domains", "Domains", "dns", "DNS", "ssl", "SSL/TLS")})
	})
	s.Handle("GET /accounts/{account}/logs/audit/{entry}/history", func(r *Request) Response {
		i := slices.IndexFunc(entries, func(e map[string]any) bool { return e["id"] == r.PathValue("entry") })
		if unbounded(r) || r.URL.Query().Get("action_time") == "" {
			return refuse(http.StatusBadRequest, "action_time, since and before are required")
		} else if i < 0 {
			return envelope(http.StatusNotFound, map[string]any{"success": false, "result": nil, "errors": []map[string]any{{"message": "audit log entry not found"}}, "result_info": map[string]any{"count": 0, "history_status": "unavailable"}})
		}
		id, _ := entries[i]["resource"].(map[string]any)["id"].(string)
		uri := entries[i]["raw"].(map[string]any)["uri"]
		status := map[bool]string{true: "exact", false: "approximate"}[strings.HasSuffix(uri.(string), id) && id != ""]
		same := slices.DeleteFunc(within(r, entries, timeOf), func(e map[string]any) bool { return id == "" || e["resource"].(map[string]any)["id"] != id })
		return envelope(http.StatusOK, map[string]any{"result": append([]map[string]any{}, same...), "result_info": map[string]any{"count": len(same), "history_status": status}})
	})

	older := []map[string]any{
		{"id": "d5b0f326-1232-4452-8858-1089bd7168ef", "when": at(40 * time.Minute), "action": map[string]any{"result": true, "type": "change_setting"}, "actor": map[string]any{"id": UserID, "email": "dana@example.com", "ip": "192.0.2.14", "type": "user"}, "interface": "UI",
			"metadata": map[string]any{"name": "security_level", "type": "firewall", "value": "high", "zone_name": "example.com"}, "newValue": "high", "oldValue": "medium", "owner": map[string]any{"id": AccountID}, "resource": map[string]any{"id": ZoneID, "type": "zone"}},
		{"id": "7d8e1a40-5a7e-4b0c-8f0b-6f1f2a1f7c02", "when": at(4 * time.Hour), "action": map[string]any{"result": true, "type": "rec_set"}, "actor": map[string]any{"id": UserID, "email": "dana@example.com", "ip": "192.0.2.14", "type": "user"}, "interface": "API",
			"metadata": map[string]any{"zone_name": "example.com"}, "newValue": `{"name":"www.example.com","content":"192.0.2.20","ttl":300}`, "oldValue": `{"name":"www.example.com","content":"192.0.2.10","ttl":300}`, "owner": map[string]any{"id": AccountID}, "resource": map[string]any{"id": "9e107d9d372bb6826bd81d3542a419d6", "type": "DNS_record"}},
		{"id": "0a9f5b2c-1f7e-4a63-b2f5-0c4c8ad1be03", "when": at(3 * day), "action": map[string]any{"result": false, "type": "login"}, "actor": map[string]any{"id": lee["id"], "email": "lee@example.com", "ip": "2001:db8::4c1e", "type": "user"}, "interface": "",
			"metadata": map[string]any{}, "newValue": "", "oldValue": "", "owner": map[string]any{"id": AccountID}, "resource": map[string]any{"id": lee["id"], "type": "user"}},
	}
	s.Handle("GET /accounts/{account}/audit_logs", func(r *Request) Response {
		q := r.URL.Query()
		one := func(e map[string]any, object, name string) bool {
			return !q.Has(object+"."+name) || e[object].(map[string]any)[name] == q.Get(object+"."+name)
		}
		return Page(r, slices.DeleteFunc(within(r, older, func(e map[string]any) string { return e["when"].(string) }), func(e map[string]any) bool {
			return !one(e, "action", "type") || !one(e, "actor", "email") || !one(e, "actor", "ip") || q.Has("zone.name") && e["metadata"].(map[string]any)["zone_name"] != q.Get("zone.name")
		}))
	})
}

// zoneOf is the zone of an entry of the audit log, empty for one of the account.
func zoneOf(e map[string]any) map[string]any {
	zone, _ := e["zone"].(map[string]any)
	return zone
}

// tokenName is the name of the token an actor of the audit log used.
func tokenName(actor map[string]any) any {
	token, _ := actor["token"].(map[string]any)
	return token["name"]
}
