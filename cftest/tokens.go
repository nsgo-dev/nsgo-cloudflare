package cftest

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, tokensData) }

// UserID is the signed-in user of the demo, and OwnTokenID the API token Session signs in with, one of the user's.
const (
	UserID     = "7c5dae5552338874e5053f2534d2767a"
	OwnTokenID = "ed17574386854bf78a67040be0a770b0"
)

// tokensData answers the API tokens of the user and of the account, their permission groups, and which of them the session is.
func tokensData(s *Server) {
	const account, zone, user, bucket = "com.cloudflare.api.account", "com.cloudflare.api.account.zone", "com.cloudflare.api.user", "com.cloudflare.edge.r2.bucket"
	groups := []map[string]any{}
	id := func(name string) string {
		i := slices.IndexFunc(groups, func(g map[string]any) bool { return g["name"] == name })
		if i < 0 {
			panic("cftest: no permission group " + name)
		}
		return groups[i]["id"].(string)
	}
	group := func(scope, category string, names ...string) {
		for _, name := range names {
			groups = append(groups, map[string]any{"id": s.ID(), "name": name, "description": "", "category": category, "scopes": []string{scope}, "is_selectable": true})
		}
	}
	both := func(scope, category string, products ...string) {
		for _, p := range products {
			group(scope, category, p+" Read", p+" Write")
		}
	}
	both(account, "developer_platform", "Workers Scripts", "Workers KV Storage", "Workers R2 Storage", "D1", "Queues", "Pages", "Hyperdrive", "Vectorize", "Secrets Store")
	both(account, "ai_and_machine_learning", "Workers AI", "AI Gateway", "AI Search")
	both(account, "account_and_billing", "Account Settings", "Billing", "Account API Tokens")
	both(account, "cloudflare_one_and_zero_trust", "Cloudflare Tunnel", "Access: Apps and Policies")
	both(account, "app_security", "Turnstile Sites", "Account Firewall Access Rules", "Account Rule Lists", "Mass URL Redirects")
	group(account, "analytics_and_logs", "Account Analytics Read", "Audit Logs Read", "Workers Tail Read")
	both(account, "network_services", "Load Balancing: Monitors and Pools")
	both(zone, "dns_and_zones", "Zone", "Zone Settings", "DNS")
	both(zone, "app_security", "Firewall Services", "Page Shield", "SSL and Certificates", "Zone WAF")
	both(zone, "rules_and_configuration", "Page Rules", "Single Redirect", "Workers Routes")
	group(zone, "cache_and_performance", "Cache Purge")
	group(zone, "analytics_and_logs", "Analytics Read")
	both(zone, "network_services", "Load Balancers", "Logs")
	both(user, "account_and_billing", "API Tokens", "User Details", "Memberships")
	both(bucket, "developer_platform", "Workers R2 Storage Bucket Item")
	// What the user's role does not allow is listed all the same.
	groups[slices.IndexFunc(groups, func(g map[string]any) bool { return g["name"] == "Billing Write" })]["is_selectable"] = false

	policy := func(effect string, resources map[string]any, names ...string) map[string]any {
		given := make([]map[string]any, len(names))
		for i, name := range names {
			given[i] = map[string]any{"id": id(name), "name": name}
		}
		return map[string]any{"id": s.ID(), "effect": effect, "permission_groups": given, "resources": resources}
	}
	value := func(prefix string) string { return prefix + "_" + "c0de" + s.ID() + s.ID()[24:] }
	now := time.Now().UTC().Truncate(time.Second)
	token := func(id, name, status, prefix string, used time.Duration, policies ...map[string]any) map[string]any {
		t := map[string]any{"id": id, "name": name, "status": status, "issued_on": now.AddDate(0, -7, -3), "modified_on": now.AddDate(0, -2, 0), "last_used_on": nil, "policies": policies}
		if used > 0 {
			t["last_used_on"] = now.Add(-used)
		}
		if prefix != "" {
			v := value(prefix)
			t["token_prefix"], t["token_suffix"] = prefix, v[len(v)-4:]
		}
		return t
	}
	all := map[string]any{account + ".*": "*"}
	mine := []map[string]any{
		token(OwnTokenID, "Flaredeck", "active", "cfut", time.Minute, policy("allow", map[string]any{user + "." + UserID: "*"}, "API Tokens Write"), policy("allow", all, "Account Settings Read", "Workers Scripts Write", "D1 Write"), policy("allow", map[string]any{zone + ".*": "*"}, "Zone Read", "DNS Write")),
		token(s.ID(), "DNS automation", "active", "cfut", 3*time.Hour, policy("allow", map[string]any{zone + "." + ZoneID: "*"}, "Zone Read", "DNS Write")),
		token(s.ID(), "Backup to R2", "active", "cfut", 26*time.Hour, policy("allow", map[string]any{bucket + "." + AccountID + "_default_backups": "*"}, "Workers R2 Storage Bucket Item Write"), policy("allow", map[string]any{account + "." + AccountID: "*"}, "Workers R2 Storage Read")),
		token(s.ID(), "Old laptop", "disabled", "", 140*24*time.Hour, policy("allow", all, "Workers Scripts Write", "Account Settings Read")),
		token(s.ID(), "Contractor", "expired", "cfut", 40*24*time.Hour, policy("allow", map[string]any{account + "." + AccountID: map[string]any{zone + ".*": "*"}}, "Zone Read", "DNS Read"), policy("deny", map[string]any{zone + "." + ZoneID: "*"}, "DNS Read")),
	}
	mine[1]["condition"] = map[string]any{"request_ip": map[string]any{"in": []string{"192.0.2.0/24", "2001:db8::/32"}, "not_in": []string{"192.0.2.77/32"}}}
	mine[1]["expires_on"] = now.AddDate(0, 0, 90)
	mine[4]["expires_on"] = now.AddDate(0, 0, -12)
	theirs := []map[string]any{
		token(s.ID(), "CI deploys", "active", "cfat", 12*time.Minute, policy("allow", map[string]any{account + "." + AccountID: "*"}, "Workers Scripts Write", "Pages Write", "Workers KV Storage Write"), policy("allow", map[string]any{account + "." + AccountID: map[string]any{zone + ".*": "*"}}, "Workers Routes Write", "Cache Purge")),
		token(s.ID(), "Log shipping", "active", "cfat", 0, policy("allow", map[string]any{account + "." + AccountID: "*"}, "Audit Logs Read", "Account Analytics Read")),
		// Keys of R2's S3 API: one on two buckets, one on all of the account's, and one whose time is over.
		token(s.ID(), "Contract archive", "active", "cfat", 5*time.Hour, policy("allow", map[string]any{bucket + "." + AccountID + "_default_acme-backups": "*", bucket + "." + AccountID + "_eu_acme-customer-records": "*"}, "Workers R2 Storage Bucket Item Write")),
		token(s.ID(), "Media mirror", "active", "cfat", 0, policy("allow", map[string]any{account + "." + AccountID: map[string]any{bucket + ".*": "*"}}, "Workers R2 Storage Bucket Item Read")),
		token(s.ID(), "Migration", "expired", "cfat", 33*24*time.Hour, policy("allow", map[string]any{account + "." + AccountID: "*"}, "Workers R2 Storage Write")),
	}
	theirs[0]["creator_email_at_creation"] = "dana@example.com"
	theirs[1]["creator_email_at_creation"] = "lee@example.com"
	for _, key := range theirs[2:] {
		key["creator_email_at_creation"] = "dana@example.com"
	}
	theirs[3]["expires_on"] = now.AddDate(0, 0, 60)
	theirs[4]["expires_on"] = now.AddDate(0, 0, -30)

	// check refuses what Cloudflare would, and gives the policies the names and IDs its answers have.
	check := func(owner string, t map[string]any) *Response {
		no := func(message string) *Response { r := Refuse(http.StatusBadRequest, 1001, message); return &r }
		if name, _ := t["name"].(string); name == "" || len([]rune(name)) > 120 {
			return no("Invalid token name")
		}
		policies, _ := t["policies"].([]any)
		if len(policies) == 0 {
			return no("At least one policy is required")
		}
		var kept []map[string]any
		for _, one := range policies {
			p, _ := one.(map[string]any)
			resources, _ := p["resources"].(map[string]any)
			given, _ := p["permission_groups"].([]any)
			if effect := p["effect"]; effect != "allow" && effect != "deny" {
				return no("A policy either allows or denies")
			}
			if len(resources) == 0 || len(given) == 0 {
				return no("A policy needs resources and permission groups")
			}
			for name := range resources {
				if owner == "cfat" && strings.HasPrefix(name, user) {
					return no("An account owned token cannot act on a user")
				}
			}
			for i, one := range given {
				g, _ := one.(map[string]any)
				at := slices.IndexFunc(groups, func(k map[string]any) bool { return k["id"] == g["id"] })
				if at < 0 {
					return no(fmt.Sprintf("Permission group %v not found", g["id"]))
				}
				given[i] = map[string]any{"id": g["id"], "name": groups[at]["name"]}
			}
			kept = append(kept, map[string]any{"id": s.ID(), "effect": p["effect"], "permission_groups": given, "resources": resources})
		}
		t["policies"] = kept
		if condition, ok := t["condition"].(map[string]any); ok {
			ip, _ := condition["request_ip"].(map[string]any)
			for _, list := range ip {
				ranges, _ := list.([]any)
				for _, one := range ranges {
					if _, err := netip.ParsePrefix(fmt.Sprint(one)); err != nil {
						return no(fmt.Sprintf("Invalid CIDR %v", one))
					}
				}
			}
		}
		return nil
	}
	serve := func(at, prefix string, list *[]map[string]any) {
		reach := func(r *Request) bool { return prefix == "cfut" || r.PathValue("account") == AccountID }
		s.Handle("GET "+at, func(r *Request) Response {
			if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && (n < 5 || n > 50) {
				return Refuse(http.StatusBadRequest, 1001, "per_page must be between 5 and 50")
			}
			if !reach(r) {
				return Page(r, []map[string]any{})
			}
			return Page(r, slices.DeleteFunc(slices.Clone(*list), func(t map[string]any) bool {
				return t["status"] == "expired" && r.URL.Query().Get("include_expired") != "true"
			}))
		})
		s.Handle("POST "+at, func(r *Request) Response {
			t := map[string]any{}
			r.Decode(&t)
			if no := check(prefix, t); no != nil {
				return *no
			}
			v := value(prefix)
			created := time.Now().UTC().Truncate(time.Second)
			t["id"], t["status"], t["issued_on"], t["modified_on"], t["last_used_on"], t["token_prefix"], t["token_suffix"] = s.ID(), "active", created, created, nil, prefix, v[len(v)-4:]
			if prefix == "cfat" {
				t["creator_email_at_creation"] = "dana@example.com"
			}
			*list = append(*list, t)
			shown := map[string]any{"value": v}
			for k, f := range t {
				shown[k] = f
			}
			return Result(shown)
		})
		on := func(pattern string, do func(r *Request, i int) Response) {
			s.Handle(pattern, func(r *Request) Response {
				i := slices.IndexFunc(*list, func(t map[string]any) bool { return t["id"] == r.PathValue("token") })
				if i < 0 || !reach(r) {
					return Refuse(http.StatusNotFound, 1003, "Token not found")
				}
				return do(r, i)
			})
		}
		on("GET "+at+"/{token}", func(_ *Request, i int) Response { return Result((*list)[i]) })
		on("PUT "+at+"/{token}", func(r *Request, i int) Response {
			if (*list)[i]["status"] == "expired" {
				return Refuse(http.StatusNotFound, 1003, "Token not found")
			}
			next := map[string]any{}
			r.Decode(&next)
			if no := check(prefix, next); no != nil {
				return *no
			}
			// What the request leaves out stays.
			for _, k := range []string{"not_before", "expires_on", "condition", "id", "issued_on", "last_used_on", "token_prefix", "token_suffix", "creator_email_at_creation"} {
				if _, given := next[k]; given && !slices.Contains([]string{"id", "issued_on"}, k) {
					continue
				}
				if v, ok := (*list)[i][k]; ok {
					next[k] = v
				}
			}
			if next["status"] == nil {
				next["status"] = (*list)[i]["status"]
			}
			if until, err := time.Parse(time.RFC3339, fmt.Sprint(next["expires_on"])); err == nil && until.Before(time.Now()) {
				next["status"] = "expired"
			}
			next["modified_on"] = time.Now().UTC().Truncate(time.Second)
			(*list)[i] = next
			return Result(next)
		})
		on("DELETE "+at+"/{token}", func(r *Request, i int) Response {
			*list = slices.Delete(slices.Clone(*list), i, i+1)
			return Result(map[string]any{"id": r.PathValue("token")})
		})
		on("PUT "+at+"/{token}/value", func(_ *Request, i int) Response {
			v := value(prefix)
			(*list)[i]["token_prefix"], (*list)[i]["token_suffix"] = prefix, v[len(v)-4:]
			return Result(v)
		})
		s.Handle("GET "+at+"/permission_groups", func(r *Request) Response {
			list := slices.DeleteFunc(slices.Clone(groups), func(g map[string]any) bool {
				return prefix == "cfat" && g["scopes"].([]string)[0] == user
			})
			return envelope(http.StatusOK, map[string]any{"result": list, "result_info": map[string]any{"page": 1, "per_page": len(list), "count": len(list), "total_count": len(list)}})
		})
	}
	serve("/user/tokens", "cfut", &mine)
	serve("/accounts/{account}/tokens", "cfat", &theirs)
	s.Handle("GET /user/tokens/verify", func(*Request) Response {
		i := slices.IndexFunc(mine, func(t map[string]any) bool { return t["id"] == OwnTokenID })
		if i < 0 {
			return Refuse(http.StatusUnauthorized, 1000, "Invalid API Token")
		}
		result := map[string]any{"id": OwnTokenID, "status": mine[i]["status"]}
		if at, ok := mine[i]["expires_on"]; ok {
			result["expires_on"] = at
		}
		return envelope(http.StatusOK, map[string]any{"result": result, "messages": []map[string]any{{"code": 10000, "message": "This API Token is valid and active"}}})
	})
	s.Handle("GET /accounts/{account}/tokens/verify", func(*Request) Response {
		return Refuse(http.StatusUnauthorized, 1000, "Invalid API Token")
	})
}
