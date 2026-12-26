package cftest

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, accessData) }

// samlKey is the public key Access signs assertions for SaaS applications with.
const samlKey = "MIIDrTCCApWgAwIBAgIUDemoDemoDemoDemoDemoDemoDemoDemwDQYJKoZIhvcNAQELBQAwPTELMAkGA1UEBhMCVVMxDjAMBgNVBAgMBVRleGFzMR4wHAYDVQQDDBVhY21lLWRlbW8uZXhhbXBsZS5jb20="

func samlEndpoint(id string) string {
	return "https://acme.cloudflareaccess.com/cdn-cgi/access/sso/saml/" + id
}

// accessData answers the account's Access applications, policies, groups, login methods, service tokens, users, login log and organization.
func accessData(s *Server) {
	type object = map[string]any
	// Its own count, so that the other services' IDs stay as they are.
	made := 0
	next := func(what string) string {
		made++
		sum := sha256.Sum256([]byte(what + strconv.Itoa(made)))
		return hex.EncodeToString(sum[:])
	}
	uuid := func() string {
		id := next("access")[:32]
		return id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-b" + id[17:20] + "-" + id[20:]
	}
	secret := func() string { return next("secret") }
	parse := func(text string) (v any) {
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			panic("cftest: " + err.Error())
		}
		return v
	}
	day := 24 * time.Hour
	now := time.Now().UTC().Truncate(time.Second)
	add := func(list *[]object, o object) object {
		o["id"] = uuid()
		if o["created_at"] == nil {
			o["created_at"] = demoTime.Add(-300 * day)
		}
		if o["updated_at"] == nil {
			o["updated_at"] = demoTime.Add(-20 * day)
		}
		*list = append(*list, o)
		return o
	}
	var providers, groups, policies, tokens, apps []object
	// held is what is on each list.
	held := map[string][]string{}
	id := func(o object) string { return o["id"].(string) }

	pin := add(&providers, object{"name": "", "type": "onetimepin", "config": object{}})
	google := add(&providers, object{"name": "Acme Google", "type": "google-apps", "config": object{"apps_domain": "example.com", "client_id": "demo.apps.example", "client_secret": "demo-secret"}})
	github := add(&providers, object{"name": "GitHub", "type": "github", "config": object{"client_id": "demo-github", "client_secret": "demo-secret"}})
	add(&providers, object{"name": "Partner SSO", "type": "oidc", "read_only": false, "config": object{"client_id": "cloudflare-access", "client_secret": "demo-secret", "auth_url": "https://id.example.net/oauth2/authorize", "token_url": "https://id.example.net/oauth2/token", "certs_url": "https://id.example.net/oauth2/jwks", "pkce_enabled": true, "email_claim_name": nil, "claims": []any{"groups", "department"}, "scopes": []any{"openid", "email", "profile"}, "prompt": "login"},
		"scim_config": object{"enabled": true, "user_deprovision": true, "seat_deprovision": false, "identity_update_behavior": "automatic", "scim_base_url": "https://acme.cloudflareaccess.com/scim", "secret": "demo-scim"}})

	for _, l := range accessLists {
		held[l.id] = l.items
	}
	encrypted := object{"id": "8f1c2a4e-6b1d-4b3f-9f0e-2f5f0c6f7a10", "name": "Disk encryption", "type": "disk_encryption", "description": "", "schedule": "5m", "expiration": "", "enabled": true, "match": parse(`[{"platform":"mac"}]`), "input": object{"requireAll": true}}
	postures := []object{encrypted, {"id": uuid(), "name": "macOS 26 or later", "type": "os_version", "description": "", "schedule": "5m", "expiration": "", "enabled": true, "match": parse(`[{"platform":"mac"}]`), "input": object{"version": "26.0.0", "operator": ">="}}}

	// The answer's is_default is a flag, where the API's schema has rules.
	engineering := add(&groups, object{"name": "Engineering", "is_default": false, "include": parse(`[{"email_domain":{"domain":"example.com"}},{"github-organization":{"name":"acme-labs","team":"platform","identity_provider_id":"` + id(github) + `"}}]`), "require": []any{}, "exclude": parse(`[{"email":{"email":"intern@example.com"}}]`)})
	office := add(&groups, object{"name": "Office network", "is_default": false, "include": parse(`[{"ip":{"ip":"203.0.113.0/24"}},{"ip":{"ip":"2001:db8:40::/48"}}]`), "require": []any{}, "exclude": []any{}})
	add(&groups, object{"name": "Contractors", "is_default": false, "include": parse(`[{"email":{"email":"ana@example.net"}},{"email":{"email":"ben@example.org"}}]`), "require": parse(`[{"login_method":{"id":"` + id(pin) + `"}}]`), "exclude": parse(`[{"email_list":{"id":"` + accessLists[0].id + `"}}]`)})

	token := func(name, duration string, left, used time.Duration, more object) object {
		o := object{"name": name, "client_id": secret()[:32] + ".access", "client_secret_version": 1, "duration": duration, "enabled": true, "expires_at": now.Add(left), "created_at": now.Add(-90 * day), "last_seen_at": now.Add(-used)}
		for k, v := range more {
			o[k] = v
		}
		if o["last_seen_at"] == nil {
			delete(o, "last_seen_at")
		}
		return add(&tokens, o)
	}
	deploy := token("ci-deploy", "8760h", 275*day+time.Hour, 6*time.Minute, object{"tags": object{"environment": "production"}})
	token("uptime-monitor", "2160h", 11*day+time.Hour, 40*time.Second, nil)
	token("legacy-sync", "8760h", -30*day, 32*day, nil)
	token("warehouse-export", "forever", 0, 3*day, object{"expires_at": nil})
	token("notebook", "8760h", 200*day, 0, object{"last_seen_at": nil, "enabled": false, "leak_reported_at": now.Add(-2 * day), "leak_reporter": "github"})

	policy := func(name, decision, include, require, exclude string, more object) object {
		o := object{"name": name, "decision": decision, "include": parse(include), "require": parse(require), "exclude": parse(exclude), "account_id": AccountID, "reusable": true, "session_duration": nil}
		for k, v := range more {
			o[k] = v
		}
		return add(&policies, o)
	}
	team := policy("Engineering", "allow", `[{"group":{"id":"`+id(engineering)+`"}}]`, `[{"login_method":{"id":"`+id(google)+`"}}]`, `[]`, nil)
	approved := policy("Contractors, approved", "allow", `[{"email":{"email":"ana@example.net"}},{"email":{"email":"ben@example.org"}}]`, `[{"device_posture":{"integration_uid":"8f1c2a4e-6b1d-4b3f-9f0e-2f5f0c6f7a10"}},{"geo":{"country_code":"DE"}},{"auth_method":{"auth_method":"mfa"}}]`, `[]`,
		object{"session_duration": "6h", "approval_required": true, "approval_groups": parse(`[{"approvals_needed":1,"email_addresses":["ops@example.com"]}]`), "purpose_justification_required": true, "purpose_justification_prompt": "What do you need this for?"})
	pipeline := policy("Deploy pipeline", "non_identity", `[{"service_token":{"token_id":"`+id(deploy)+`"}}]`, `[]`, `[]`, nil)
	health := policy("Health checks", "bypass", `[{"ip":{"ip":"192.0.2.10/32"}}]`, `[]`, `[]`, nil)
	policy("Sanctioned countries", "deny", `[{"geo":{"country_code":"KP"}},{"geo":{"country_code":"IR"}}]`, `[]`, `[{"group":{"id":"`+id(office)+`"}}]`, nil)

	links := func(list ...object) []object {
		out := []object{}
		for i, p := range list {
			out = append(out, object{"id": id(p), "precedence": i + 1})
		}
		return out
	}
	app := func(kind, name string, domain any, more object) object {
		o := object{"type": kind, "name": name, "domain": domain, "aud": secret(), "session_duration": "24h", "app_launcher_visible": true, "allowed_idps": []any{}, "auto_redirect_to_identity": false, "policies": []object{}, "tags": []any{}}
		for k, v := range more {
			o[k] = v
		}
		return add(&apps, o)
	}
	app("self_hosted", "Grafana", "grafana.example.com", object{"allowed_idps": []any{id(google)}, "auto_redirect_to_identity": true, "http_only_cookie_attribute": true, "same_site_cookie_attribute": "lax", "custom_deny_message": "Ask #infra for access.", "logo_url": nil,
		"destinations": parse(`[{"type":"public","uri":"grafana.example.com"},{"type":"public","uri":"metrics.example.com/api","overrides":[{"path_pattern":"/health","behavior":"public"}]}]`), "self_hosted_domains": []any{"grafana.example.com", "metrics.example.com/api"},
		"policies": links(health, team, approved)})
	app("self_hosted", "Admin", "admin.example.com/internal", object{"session_duration": "30m", "app_launcher_visible": false, "cors_headers": object{"allowed_origins": []any{"https://app.example.com"}, "max_age": 600},
		"destinations": parse(`[{"type":"public","uri":"admin.example.com/internal"},{"type":"private","cidr":"10.20.0.0/24","port_range":"5432","l4_protocol":"tcp"}]`), "self_hosted_domains": []any{"admin.example.com/internal"},
		"scim_config": object{"enabled": true, "idp_uid": id(google), "remote_uri": "https://admin.example.com/scim", "authentication": object{"scheme": "httpbasic", "user": "scim", "password": "demo-password"}},
		"policies": []object{{"id": uuid(), "name": "Admins", "decision": "allow", "include": parse(`[{"email":{"email":"maya@example.com"}},{"email":{"email":"leo@example.com"}}]`), "require": []any{}, "exclude": []any{}, "precedence": 1, "created_at": demoTime, "updated_at": demoTime},
			{"id": uuid(), "name": "Auditors", "decision": "allow", "include": parse(`[{"email":{"email":"sam@example.com"}}]`), "require": []any{}, "exclude": []any{}, "purpose_justification_required": true, "precedence": 2, "created_at": demoTime, "updated_at": demoTime}}})
	app("self_hosted", "Deploy hooks", nil, object{"destinations": parse(`[{"type":"public","uri":"hooks.example.com"},{"type":"worker","worker_id":"` + next("worker")[:32] + `"},{"type":"all_preview_workers"}]`), "policies": links(pipeline)})
	app("self_hosted", "Staging", "*.staging.example.com", object{"destinations": parse(`[{"type":"public","uri":"*.staging.example.com"}]`)})
	app("saas", "Notion", nil, object{"saas_app": object{"auth_type": "saml", "consumer_service_url": "https://www.notion.so/sso/saml", "sp_entity_id": "https://www.notion.so/sso/saml", "name_id_format": "email", "custom_attributes": parse(`[{"name":"department","source":{"name":"department"}}]`), "sso_endpoint": samlEndpoint("notion"), "idp_entity_id": "https://acme.cloudflareaccess.com", "public_key": samlKey}, "policies": links(team)})
	app("saas", "Outline", nil, object{"saas_app": object{"auth_type": "oidc", "client_id": secret(), "redirect_uris": []any{"https://outline.example.net/auth/oidc.callback"}, "grant_types": []any{"authorization_code_with_pkce", "refresh_tokens"}, "scopes": []any{"openid", "email", "profile"}, "app_launcher_url": "https://outline.example.net", "refresh_token_options": object{"lifetime": "30d"}}, "policies": links(team)})
	app("infrastructure", "Production SSH", nil, object{"session_duration": nil, "app_launcher_visible": false, "target_criteria": parse(`[{"port":22,"protocol":"SSH","target_attributes":{"hostname":["prod-1","prod-2"]}}]`),
		// The only type that takes no reusable policies.
		"policies": []object{{"id": uuid(), "name": "Operators", "decision": "allow", "include": parse(`[{"group":{"id":"` + id(engineering) + `"}}]`), "require": []any{}, "exclude": []any{}, "connection_rules": parse(`{"ssh":{"usernames":["root"]}}`), "precedence": 1, "created_at": demoTime, "updated_at": demoTime}}})
	app("bookmark", "Runbooks", "https://wiki.example.com/runbooks", object{"session_duration": nil, "logo_url": "https://wiki.example.com/logo.png"})
	app("app_launcher", "App Launcher", "acme.cloudflareaccess.com", object{"app_launcher_visible": false, "policies": links(team)})
	app("warp", "Warp Login App", "acme.cloudflareaccess.com/warp", object{"app_launcher_visible": false, "policies": links(team)})

	var log []object
	people := []string{"maya@example.com", "leo@example.com", "ana@example.net", "sam@example.com", "stranger@example.org", "ben@example.org", "maya@example.com"}
	for i := range 130 {
		who := people[i%len(people)]
		to := apps[i%2]
		l := object{"action": "login", "allowed": who != "stranger@example.org", "app_domain": to["domain"], "app_uid": id(to), "connection": []string{"google-apps", "onetimepin", "github"}[i%3], "created_at": now.Add(-time.Duration(i*i+3*i+2) * time.Minute),
			"ip_address": fmt.Sprintf("203.0.113.%d", 10+i%40), "ray_id": secret()[:16], "user_email": who}
		if i%11 == 10 {
			l["connection"], l["user_email"], l["app_domain"], l["app_uid"] = "", "", "hooks.example.com", id(apps[2])
		}
		log = append(log, l)
	}

	const base = "/accounts/{account}/access/"
	missing := func(kind string) Response {
		return Refuse(http.StatusNotFound, 11021, "access.api.error."+kind+"_not_found")
	}
	invalid := func(why string) Response {
		return Refuse(http.StatusBadRequest, 12130, "access.api.error.invalid_request: "+why)
	}
	with := func(status int, r Response) Response {
		r.Status = status
		return r
	}
	find := func(list []object, id any) object {
		if i := slices.IndexFunc(list, func(o object) bool { return o["id"] == id }); i >= 0 {
			return list[i]
		}
		return nil
	}
	mine := func(r *Request, list []object) []object {
		if r.PathValue("account") != AccountID {
			return []object{}
		}
		return list
	}
	body := func(r *Request) object {
		in := object{}
		r.Decode(&in)
		return in
	}
	// uses reports whether the rules of o name id.
	uses := func(o object, id string) bool {
		for _, part := range []string{"include", "require", "exclude"} {
			if text, _ := json.Marshal(o[part]); strings.Contains(string(text), id) {
				return true
			}
		}
		return false
	}
	usedBy := func(policy string) int {
		n := 0
		for _, a := range apps {
			for _, p := range a["policies"].([]object) {
				if p["id"] == policy {
					n++
				}
			}
		}
		return n
	}
	shownPolicy := func(p object) object {
		out := object{}
		for k, v := range p {
			out[k] = v
		}
		out["app_count"], out["uid"] = usedBy(id(p)), out["id"]
		return out
	}
	shownApp := func(a object) object {
		out := object{}
		for k, v := range a {
			out[k] = v
		}
		out["uid"] = out["id"]
		whole := []object{}
		for _, l := range a["policies"].([]object) {
			one := l
			if p := find(policies, l["id"]); p != nil {
				one = object{}
				for k, v := range p {
					one[k] = v
				}
				one["precedence"] = l["precedence"]
			}
			whole = append(whole, one)
		}
		out["policies"] = whole
		return out
	}
	shown := func(list []object, one func(object) object) []object {
		out := []object{}
		for _, o := range list {
			out = append(out, one(o))
		}
		return out
	}
	// remove answers a deletion.
	remove := func(kind, name string, list *[]object, refuse func(o object) *Response) {
		s.Handle("DELETE "+base+kind+"/{id}", func(r *Request) Response {
			o := find(mine(r, *list), r.PathValue("id"))
			if o == nil {
				return missing(name)
			}
			if refuse != nil {
				if no := refuse(o); no != nil {
					return *no
				}
			}
			*list = slices.DeleteFunc(*list, func(x object) bool { return x["id"] == o["id"] })
			return with(http.StatusAccepted, Result(object{"id": o["id"]}))
		})
	}
	same := func(o object) object { return o }

	// The organization. Its flags come as words now and then.
	organization := object{"name": "Acme Labs", "auth_domain": "acme.cloudflareaccess.com", "session_duration": "24h", "auto_redirect_to_identity": false, "allow_authenticate_via_warp": "false", "is_ui_read_only": false, "user_seat_expiration_inactive_time": "730h", "warp_auth_session_duration": nil,
		"login_design": object{"header_text": "Sign in to Acme Labs", "footer_text": "Trouble signing in? Ask it@example.com", "background_color": "#1f2937", "text_color": "#f9fafb", "logo_path": "https://example.com/logo.png"}, "created_at": demoTime.Add(-400 * day), "updated_at": demoTime.Add(-20 * day)}
	s.Handle("GET "+base+"organizations", func(*Request) Response { return Result(organization) })
	s.Handle("PUT "+base+"organizations", func(r *Request) Response {
		in := body(r)
		if text, given := in["session_duration"].(string); given {
			if d, err := time.ParseDuration(text); err != nil || d < 15*time.Minute || d > 730*time.Hour {
				return invalid("session_duration must be between 15m and 730h")
			}
		}
		in["auth_domain"], in["created_at"], in["updated_at"] = organization["auth_domain"], organization["created_at"], time.Now().UTC()
		clear(organization)
		for k, v := range in {
			organization[k] = v
		}
		return Result(organization)
	})

	// Login methods. An answer has a mask in place of the client secret, and a request without one leaves it as it is.
	shownProvider := func(p object) object {
		out, config := object{}, object{}
		for k, v := range p {
			out[k] = v
		}
		settings, _ := p["config"].(object)
		for k, v := range settings {
			config[k] = v
		}
		if config["client_secret"] != nil {
			config["client_secret"] = "**********"
		}
		out["config"] = config
		return out
	}
	checkProvider := func(in, was object) *Response {
		refuse := func(why string) *Response { r := invalid(why); return &r }
		if name, _ := in["name"].(string); name == "" && in["type"] != "onetimepin" {
			return refuse("name is required")
		}
		config, ok := in["config"].(object)
		if !ok {
			return refuse("config is required")
		}
		if in["type"] == "onetimepin" {
			return nil
		}
		before := object{}
		if was != nil {
			before = was["config"].(object)
		}
		server := func(c object) string {
			address, _ := c["token_url"].(string)
			u, _ := url.Parse(address)
			return u.Scheme + "://" + u.Host
		}
		secret, _ := config["client_secret"].(string)
		public, _ := config["public_client"].(bool)
		switch {
		case public && (secret != "" || config["pkce_enabled"] != true):
			return refuse("config.public_client requires pkce_enabled and no client_secret")
		case public:
			return nil
		case config["client_id"] == nil || config["client_id"] == "":
			return refuse("config.client_id is required")
		case secret == "" && was == nil:
			return refuse("config.client_secret is required")
		case secret == "" && server(config) != server(before):
			return refuse("config.client_secret is required when the origin of token_url changes")
		case secret == "":
			config["client_secret"] = before["client_secret"]
		}
		return nil
	}
	s.Handle("GET "+base+"identity_providers", func(r *Request) Response { return Page(r, shown(mine(r, providers), shownProvider)) })
	s.Handle("GET "+base+"identity_providers/{id}", func(r *Request) Response {
		if p := find(mine(r, providers), r.PathValue("id")); p != nil {
			return Result(shownProvider(p))
		}
		return missing("identity_provider")
	})
	s.Handle("POST "+base+"identity_providers", func(r *Request) Response {
		in := body(r)
		if no := checkProvider(in, nil); no != nil {
			return *no
		}
		return with(http.StatusCreated, Result(shownProvider(add(&providers, in))))
	})
	s.Handle("PUT "+base+"identity_providers/{id}", func(r *Request) Response {
		p, in := find(mine(r, providers), r.PathValue("id")), body(r)
		if p == nil {
			return missing("identity_provider")
		}
		if no := checkProvider(in, p); no != nil {
			return *no
		}
		in["id"], in["created_at"], in["updated_at"] = p["id"], p["created_at"], time.Now().UTC()
		clear(p)
		for k, v := range in {
			p[k] = v
		}
		return Result(shownProvider(p))
	})
	remove("identity_providers", "identity_provider", &providers, nil)

	// Applications. check is what the API would say of a request, nil when it takes it.
	check := func(in object, self any) *Response {
		refuse := func(r Response) *Response { return &r }
		if in["name"] == nil || in["name"] == "" {
			return refuse(invalid("name is required"))
		}
		switch in["type"] {
		case "bookmark":
			if in["domain"] == nil || in["domain"] == "" {
				return refuse(invalid("domain is required"))
			}
			list, _ := in["policies"].([]any)
			for _, l := range list {
				if p := find(policies, l.(object)["id"]); p != nil && (p["purpose_justification_required"] == true || p["approval_required"] == true) {
					return refuse(invalid("bookmark applications do not support this policy"))
				}
			}
			return nil
		case "saas":
			on, _ := in["saas_app"].(object)
			redirects, _ := on["redirect_uris"].([]any)
			switch {
			case on["auth_type"] == "oidc" && len(redirects) == 0:
				return refuse(invalid("saas_app.redirect_uris is required"))
			case on["auth_type"] != "oidc" && (on["sp_entity_id"] == nil || on["consumer_service_url"] == nil):
				return refuse(invalid("saas_app.sp_entity_id and saas_app.consumer_service_url are required"))
			}
			return nil
		}
		destinations, _ := in["destinations"].([]any)
		if len(destinations) == 0 {
			return refuse(invalid("must have at least one domain or destination"))
		}
		for _, d := range destinations {
			uri, _ := d.(object)["uri"].(string)
			if id, _ := d.(object)["worker_id"].(string); strings.HasSuffix(d.(object)["type"].(string), "worker") && len(id) != 32 {
				return refuse(invalid("worker_id is required"))
			}
			if d.(object)["type"] != "public" {
				continue
			}
			host, _, _ := strings.Cut(uri, "/")
			if host != "example.com" && !strings.HasSuffix(host, ".example.com") {
				return refuse(invalid("domain does not belong to zone"))
			}
			for _, a := range apps {
				others, _ := a["destinations"].([]any)
				if a["id"] != self && slices.ContainsFunc(others, func(o any) bool { return o.(object)["uri"] == uri }) {
					return refuse(Refuse(http.StatusConflict, 11010, "access.api.error.application_already_exists"))
				}
			}
		}
		if methods, _ := in["allowed_idps"].([]any); in["auto_redirect_to_identity"] == true && len(methods) != 1 {
			return refuse(invalid("auto_redirect_to_identity requires exactly one allowed identity provider"))
		}
		return nil
	}
	fill := func(a, in object) *Response {
		linked := []object{}
		list, given := in["policies"].([]any)
		own, _ := a["policies"].([]object)
		for _, p := range list {
			one := p.(object)
			if one["id"] == nil {
				if include, _ := one["include"].([]any); one["decision"] == nil || len(include) == 0 {
					r := invalid("include must have at least one rule")
					return &r
				}
				one["id"], one["created_at"], one["updated_at"] = uuid(), time.Now().UTC(), time.Now().UTC()
			} else if find(policies, one["id"]) == nil && find(own, p.(object)["id"]) == nil {
				r := invalid("policy not found")
				return &r
			}
			linked = append(linked, one)
		}
		if n := len(slices.DeleteFunc(slices.Clone(linked), func(p object) bool { return find(policies, p["id"]) != nil })); n > 0 && n < len(linked) {
			r := invalid("reusable and application policies cannot be mixed")
			return &r
		}
		old, created, aud := a["id"], a["created_at"], a["aud"]
		clear(a)
		for k, v := range in {
			a[k] = v
		}
		a["id"], a["created_at"], a["aud"], a["policies"], a["updated_at"] = old, created, aud, own, time.Now().UTC()
		if given {
			a["policies"] = linked
		}
		if a["type"] != "self_hosted" {
			return nil
		}
		domains := []any{}
		for _, d := range in["destinations"].([]any) {
			if d.(object)["type"] == "public" {
				domains = append(domains, d.(object)["uri"])
			}
		}
		a["self_hosted_domains"] = domains
		if _, ok := a["domain"]; !ok {
			a["domain"] = nil
		}
		return nil
	}
	s.Handle("GET "+base+"apps", func(r *Request) Response { return Page(r, shown(mine(r, apps), shownApp)) })
	s.Handle("GET "+base+"apps/{id}", func(r *Request) Response {
		if a := find(mine(r, apps), r.PathValue("id")); a != nil {
			return Result(shownApp(a))
		}
		return Refuse(http.StatusNotFound, 11021, "access.api.error.unknown_application")
	})
	s.Handle("POST "+base+"apps", func(r *Request) Response {
		in := body(r)
		if no := check(in, nil); no != nil {
			return *no
		}
		a := object{"id": uuid(), "aud": secret(), "created_at": time.Now().UTC(), "policies": []object{}}
		if no := fill(a, in); no != nil {
			return *no
		}
		apps = append(apps, a)
		answer := shownApp(a)
		if on, _ := a["saas_app"].(object); a["type"] == "saas" {
			if on["auth_type"] == "oidc" {
				on["client_id"] = secret()
				once := maps.Clone(on)
				once["client_secret"] = secret()
				answer["saas_app"] = once
			} else {
				on["sso_endpoint"], on["idp_entity_id"], on["public_key"] = samlEndpoint(id(a)), "https://acme.cloudflareaccess.com", samlKey
			}
		}
		return with(http.StatusCreated, Result(answer))
	})
	s.Handle("PUT "+base+"apps/{id}", func(r *Request) Response {
		a := find(mine(r, apps), r.PathValue("id"))
		if a == nil {
			return Refuse(http.StatusNotFound, 11021, "access.api.error.unknown_application")
		}
		in := body(r)
		if no := check(in, a["id"]); no != nil {
			return *no
		}
		if no := fill(a, in); no != nil {
			return *no
		}
		return Result(shownApp(a))
	})
	s.Handle("POST "+base+"apps/{id}/revoke_tokens", func(r *Request) Response {
		if find(mine(r, apps), r.PathValue("id")) == nil {
			return Refuse(http.StatusNotFound, 11021, "access.api.error.unknown_application")
		}
		return with(http.StatusAccepted, Result(object{}))
	})
	remove("apps", "application", &apps, nil)

	// The policies that belong to one application.
	ownPolicy := func(r *Request) (app, policy object, at int) {
		app = find(mine(r, apps), r.PathValue("app"))
		if app == nil {
			return nil, nil, 0
		}
		list := app["policies"].([]object)
		at = slices.IndexFunc(list, func(p object) bool {
			return p["id"] == r.PathValue("id") && find(policies, p["id"]) == nil
		})
		if at < 0 {
			return app, nil, 0
		}
		return app, list[at], at
	}
	s.Handle("GET "+base+"apps/{app}/policies/{id}", func(r *Request) Response {
		if _, p, _ := ownPolicy(r); p != nil {
			return Result(p)
		}
		return missing("policy")
	})
	s.Handle("PUT "+base+"apps/{app}/policies/{id}", func(r *Request) Response {
		_, p, _ := ownPolicy(r)
		if p == nil {
			return missing("policy")
		}
		in := body(r)
		if include, _ := in["include"].([]any); in["name"] == nil || in["name"] == "" || len(include) == 0 {
			return invalid("name and include are required")
		}
		in["id"], in["created_at"], in["updated_at"] = p["id"], p["created_at"], time.Now().UTC()
		clear(p)
		maps.Copy(p, in)
		return Result(p)
	})
	s.Handle("DELETE "+base+"apps/{app}/policies/{id}", func(r *Request) Response {
		a, p, at := ownPolicy(r)
		if p == nil {
			return missing("policy")
		}
		a["policies"] = slices.Delete(slices.Clone(a["policies"].([]object)), at, at+1)
		return with(http.StatusAccepted, Result(object{"id": r.PathValue("id")}))
	})
	s.Handle("PUT "+base+"apps/{app}/policies/{id}/make_reusable", func(r *Request) Response {
		a, p, at := ownPolicy(r)
		switch {
		case p == nil:
			return missing("policy")
		case a["type"] == "infrastructure":
			return invalid("infrastructure applications do not support reusable policies")
		}
		whole := maps.Clone(p)
		place := whole["precedence"]
		delete(whole, "precedence")
		whole["account_id"], whole["reusable"], whole["session_duration"], whole["updated_at"] = AccountID, true, p["session_duration"], time.Now().UTC()
		policies = append(policies, whole)
		list := slices.Clone(a["policies"].([]object))
		list[at] = object{"id": p["id"], "precedence": place}
		a["policies"] = list
		return Result(shownPolicy(whole))
	})

	// Policies and groups, which a PUT replaces whole.
	rules := func(kind, name string, list *[]object, one func(object) object, extra object) {
		check := func(in object) *Response {
			if in["name"] == nil || in["name"] == "" {
				r := invalid("name is required")
				return &r
			}
			if include, _ := in["include"].([]any); len(include) == 0 {
				r := invalid("include must have at least one rule")
				return &r
			}
			if kind == "policies" && !slices.Contains([]any{"allow", "deny", "non_identity", "bypass"}, in["decision"]) {
				r := invalid("decision must be one of allow, deny, non_identity, bypass")
				return &r
			}
			return nil
		}
		s.Handle("GET "+base+kind, func(r *Request) Response { return Page(r, shown(mine(r, *list), one)) })
		s.Handle("GET "+base+kind+"/{id}", func(r *Request) Response {
			if o := find(mine(r, *list), r.PathValue("id")); o != nil {
				return Result(one(o))
			}
			return missing(name)
		})
		s.Handle("POST "+base+kind, func(r *Request) Response {
			in := body(r)
			if no := check(in); no != nil {
				return *no
			}
			for k, v := range extra {
				in[k] = v
			}
			in["created_at"], in["updated_at"] = time.Now().UTC(), time.Now().UTC()
			return with(http.StatusCreated, Result(one(add(list, in))))
		})
		s.Handle("PUT "+base+kind+"/{id}", func(r *Request) Response {
			o, in := find(mine(r, *list), r.PathValue("id")), body(r)
			if o == nil {
				return missing(name)
			}
			if no := check(in); no != nil {
				return *no
			}
			in["id"], in["created_at"], in["updated_at"] = o["id"], o["created_at"], time.Now().UTC()
			clear(o)
			for k, v := range extra {
				o[k] = v
			}
			for k, v := range in {
				o[k] = v
			}
			return Result(one(o))
		})
	}
	rules("policies", "policy", &policies, shownPolicy, object{"account_id": AccountID, "reusable": true})
	rules("groups", "group", &groups, same, object{"is_default": false})
	remove("policies", "policy", &policies, func(o object) *Response {
		if usedBy(id(o)) == 0 {
			return nil
		}
		r := Refuse(http.StatusConflict, 12132, "access.api.error.conflict: policy is being used by at least one app")
		return &r
	})
	remove("groups", "group", &groups, func(o object) *Response {
		if !slices.ContainsFunc(append(slices.Clone(policies), groups...), func(p object) bool { return uses(p, id(o)) }) {
			return nil
		}
		r := Refuse(http.StatusBadRequest, 11022, "access.api.error.group_in_use")
		return &r
	})

	// What rules can name.
	s.Handle("GET /accounts/{account}/devices/posture", func(r *Request) Response { return Page(r, mine(r, postures)) })

	// Policy tests. matches is what the fake makes of the rules it can judge: a rule about anything else, such as a certificate, is not true of anyone.
	// sessions are those of each user that last. country and method are what the policy tests know of the user, which no answer says.
	sessions := map[string][]object{}
	var users []object
	user := func(email, name, country string, method object, last time.Duration, devices int, visited ...int) {
		u := object{"id": uuid(), "uid": uuid(), "seat_uid": uuid(), "email": email, "name": name, "country": country, "method": id(method), "access_seat": len(visited) > 0, "gateway_seat": devices > 0, "active_device_count": devices, "last_successful_login": now.Add(-last), "created_at": demoTime.Add(-200 * day), "updated_at": now.Add(-last)}
		for i, v := range visited {
			start, app := now.Add(-last-time.Duration(i)*5*time.Hour), apps[v]
			sessions[id(u)] = append(sessions[id(u)], object{"name": secret()[:32], "expiration": start.Add(24 * time.Hour).Unix(), "metadata": object{"apps": object{fmt.Sprint(app["aud"]): object{"name": app["name"], "hostname": app["domain"], "type": app["type"], "uid": app["id"]}}, "expires": start.Add(24 * time.Hour).Unix(), "iat": start.Unix(), "nonce": secret()[:16], "ttl": 86400}})
		}
		users = append(users, u)
	}
	user("maya@example.com", "Maya Okafor", "US", google, 2*time.Minute, 2, 0, 1)
	user("leo@example.com", "Leo Lindqvist", "SE", google, 6*time.Hour, 1, 0)
	user("sam@example.com", "Sam Moreau", "FR", github, 3*time.Hour, 0, 1)
	user("intern@example.com", "", "US", google, 130*day, 0)
	user("ana@example.net", "Ana Vidal", "DE", pin, 4*time.Hour, 0, 0)
	user("ben@example.org", "", "PT", pin, 19*day, 0)
	shownUser := func(u object) object {
		out := object{}
		for k, v := range u {
			if k != "country" && k != "method" {
				out[k] = v
			}
		}
		return out
	}
	s.Handle("GET "+base+"users", func(r *Request) Response { return Page(r, shown(mine(r, users), shownUser)) })
	s.Handle("GET "+base+"users/{id}/active_sessions", func(r *Request) Response {
		u := find(mine(r, users), r.PathValue("id"))
		if u == nil {
			return missing("user")
		}
		return Result(append([]object{}, sessions[id(u)]...))
	})
	s.Handle("POST "+base+"organizations/revoke_user", func(r *Request) Response {
		email := body(r)["email"]
		if email == nil || email == "" {
			return invalid("email is required")
		}
		for _, u := range mine(r, users) {
			if u["email"] == email {
				delete(sessions, id(u))
				return Result(true)
			}
		}
		return Result(false)
	})
	s.Handle("PATCH "+base+"seats", func(r *Request) Response {
		var in []object
		r.Decode(&in)
		out := []object{}
		for _, seat := range in {
			i := slices.IndexFunc(mine(r, users), func(u object) bool { return u["seat_uid"] == seat["seat_uid"] })
			if i < 0 {
				return missing("seat")
			}
			u := users[i]
			u["access_seat"], u["gateway_seat"], u["updated_at"] = seat["access_seat"], seat["gateway_seat"], time.Now().UTC()
			if u["access_seat"] == false && u["gateway_seat"] == false {
				u["active_device_count"] = 0
			}
			out = append(out, object{"seat_uid": u["seat_uid"], "access_seat": u["access_seat"], "gateway_seat": u["gateway_seat"], "created_at": u["created_at"], "updated_at": u["updated_at"]})
		}
		return Result(out)
	})
	var matches func(rules, user object) bool
	is := func(rule any, user object) bool {
		for kind, v := range rule.(object) {
			inner, _ := v.(object)
			email := user["email"].(string)
			switch kind {
			case "everyone":
				return true
			case "email":
				return inner["email"] == email
			case "email_domain":
				return strings.HasSuffix(email, "@"+fmt.Sprint(inner["domain"]))
			case "email_list":
				return slices.Contains(held[fmt.Sprint(inner["id"])], email)
			case "geo":
				return inner["country_code"] == user["country"]
			case "login_method":
				return inner["id"] == user["method"]
			case "github-organization":
				return inner["identity_provider_id"] == user["method"]
			case "device_posture", "auth_method":
				return true
			case "group":
				g := find(groups, inner["id"])
				return g != nil && matches(g, user)
			}
		}
		return false
	}
	matches = func(rules, user object) bool {
		of := func(part string) []any { list, _ := rules[part].([]any); return list }
		here := func(rule any) bool { return is(rule, user) }
		return slices.ContainsFunc(of("include"), here) && !slices.ContainsFunc(of("require"), func(rule any) bool { return !here(rule) }) && !slices.ContainsFunc(of("exclude"), here)
	}
	type trial struct {
		asked  int
		people []object
	}
	trials := map[string]*trial{}
	s.Handle("POST "+base+"policy-tests", func(r *Request) Response {
		list, _ := body(r)["policies"].([]any)
		if len(list) != 1 {
			return invalid("policies must have one policy")
		}
		tried, whole := list[0].(object)
		if !whole {
			tried = find(policies, list[0])
		}
		if tried == nil {
			return missing("policy")
		}
		if include, _ := tried["include"].([]any); len(include) == 0 || tried["name"] == nil || tried["name"] == "" || tried["decision"] == nil {
			return invalid("a policy needs a name, a decision and an include rule")
		}
		t := &trial{}
		for _, u := range mine(r, users) {
			status := "blocked"
			if tried["decision"] != "deny" && matches(tried, u) {
				status = "approved"
			}
			t.people = append(t.people, object{"id": u["id"], "email": u["email"], "name": u["name"], "status": status})
		}
		test := uuid()
		trials[test] = t
		return Result(object{"id": test, "status": "success"})
	})
	s.Handle("GET "+base+"policy-tests/{id}", func(r *Request) Response {
		t := trials[r.PathValue("id")]
		if t == nil {
			return missing("policy_test")
		}
		n := map[any]int{}
		for _, u := range t.people {
			n[u["status"]]++
		}
		out := object{"id": r.PathValue("id"), "status": "complete", "percent_users_processed": 100, "total_users": len(t.people), "users_approved": n["approved"], "users_blocked": n["blocked"], "users_errored": 0}
		if t.asked++; t.asked == 1 {
			out["status"], out["percent_users_processed"], out["users_approved"], out["users_blocked"] = "processing", 40, 0, 0
		}
		return Result(out)
	})
	s.Handle("GET "+base+"policy-tests/{id}/users", func(r *Request) Response {
		if t := trials[r.PathValue("id")]; t != nil {
			return Page(r, t.people)
		}
		return missing("policy_test")
	})

	// Service tokens.
	until := func(duration any) any {
		d, err := time.ParseDuration(fmt.Sprint(duration))
		if err != nil {
			return nil
		}
		return time.Now().UTC().Add(d)
	}
	secretly := func(t object) object {
		out := object{"client_secret": "cfast_" + secret()[:48]}
		for k, v := range t {
			out[k] = v
		}
		return out
	}
	s.Handle("GET "+base+"service_tokens", func(r *Request) Response { return Page(r, mine(r, tokens)) })
	s.Handle("POST "+base+"service_tokens", func(r *Request) Response {
		in := body(r)
		name, _ := in["name"].(string)
		if name == "" {
			return invalid("name is required")
		}
		duration, _ := in["duration"].(string)
		duration = cmp.Or(duration, "8760h")
		if _, err := time.ParseDuration(duration); err != nil && duration != "forever" {
			return invalid("duration is not one")
		}
		t := add(&tokens, object{"name": name, "client_id": secret()[:32] + ".access", "client_secret_version": 1, "duration": duration, "enabled": true, "expires_at": until(duration), "created_at": time.Now().UTC(), "updated_at": time.Now().UTC()})
		return with(http.StatusCreated, Result(secretly(t)))
	})
	s.Handle("GET "+base+"service_tokens/{id}", func(r *Request) Response {
		if t := find(mine(r, tokens), r.PathValue("id")); t != nil {
			return Result(t)
		}
		return missing("service_token")
	})
	s.Handle("PUT "+base+"service_tokens/{id}", func(r *Request) Response {
		t, in := find(mine(r, tokens), r.PathValue("id")), body(r)
		if t == nil {
			return missing("service_token")
		}
		if in["enabled"] == true && t["leak_reported_at"] != nil {
			return Refuse(http.StatusConflict, 12130, "access.api.error.invalid_request: a leaked service token must be rotated before it can be enabled")
		}
		for _, field := range []string{"duration", "enabled", "tags"} {
			if v, ok := in[field]; ok {
				t[field] = v
			}
		}
		// As documented, a request without the name clears it, and one with a duration counts it from now.
		if t["name"] = in["name"]; t["name"] == nil {
			t["name"] = ""
		}
		if _, ok := in["duration"]; ok {
			t["expires_at"] = until(t["duration"])
		}
		t["updated_at"] = time.Now().UTC()
		return Result(t)
	})
	s.Handle("POST "+base+"service_tokens/{id}/refresh", func(r *Request) Response {
		t := find(mine(r, tokens), r.PathValue("id"))
		if t == nil {
			return missing("service_token")
		}
		t["expires_at"] = until(t["duration"])
		return Result(t)
	})
	s.Handle("POST "+base+"service_tokens/{id}/rotate", func(r *Request) Response {
		t, in := find(mine(r, tokens), r.PathValue("id")), body(r)
		if t == nil {
			return missing("service_token")
		}
		if t["leak_reported_at"] != nil {
			if in["previous_client_secret_expires_at"] != nil {
				return invalid("previous_client_secret_expires_at must not be in the future for a leaked service token")
			}
			delete(t, "leak_reported_at")
			delete(t, "leak_reporter")
		}
		return Result(secretly(t))
	})
	remove("service_tokens", "service_token", &tokens, func(o object) *Response {
		if !slices.ContainsFunc(policies, func(p object) bool { return uses(p, id(o)) }) {
			return nil
		}
		r := Refuse(http.StatusBadRequest, 12139, "access.api.error.service_token_in_use: cannot delete service token because it is used by a policy, group, or app SCIM configuration. remove all references to it and try again, or rotate the service token")
		return &r
	})

	s.Handle("GET "+base+"logs/access_requests", func(r *Request) Response {
		q := r.URL.Query()
		if q.Get("per_page") == "" {
			q.Set("per_page", "25")
			r.URL.RawQuery = q.Encode()
		}
		before, err := time.Parse(time.RFC3339Nano, q.Get("until"))
		person := func(email string) bool {
			switch want := q.Get("email"); q.Get("emailOp") {
			case "contains":
				return strings.Contains(email, want)
			case "neq":
				return email != want
			default:
				return want == "" || email == want
			}
		}
		list := []object{}
		for _, l := range mine(r, log) {
			if err == nil && l["created_at"].(time.Time).After(before) || !person(l["user_email"].(string)) {
				continue
			}
			list = append(list, l)
		}
		// This list comes without a count of its pages.
		page := Page(r, list)
		var answer struct {
			Result json.RawMessage `json:"result"`
		}
		_ = json.Unmarshal(page.Body, &answer)
		return Result(answer.Result)
	})
}

// accessLists are the Zero Trust lists that Access's rules name, the first in a group. Gateway's data has them with its own.
var accessLists = []struct {
	id, kind, name string
	items          []string
}{
	{"b3c1d9f2-6e04-4a7b-9c55-0d2e8f7a4b61", "EMAIL", "Former contractors", []string{"eli@example.net", "noor@example.org"}},
	{"5a7e0c48-2f9d-4b16-8e3a-c94d1b6f7023", "EMAIL", "Security reviewers", []string{"maya@example.com", "sam@example.com"}},
	{"e80f4b7a-93c2-4d58-a1f6-7b5c2d0e9134", "IP", "Partner offices", []string{"198.51.100.0/24", "192.0.2.64/26"}},
}
