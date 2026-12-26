package console

import (
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
)

// Permission is one that an API token may have, by the key and the type it has in an address of Cloudflare's token form.
type Permission struct {
	Key string `json:"key"`
	// Type is "read", "edit", which includes reading, or "purge" for the cache.
	Type string `json:"type"`
}

func read(key string) Permission { return Permission{key, "read"} }
func edit(key string) Permission { return Permission{key, "edit"} }

// The permissions of a website's pages. Cloudflare's form leaves out a key it does not know without a word, so only those it documents belong in this package (https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/), and the few found by trying, which TestDocumentedKeys lists.
var (
	websitePermissions  = []Permission{edit("zone"), edit("zone_settings"), {"cache", "purge"}, edit("ssl_and_certificates"), read("analytics"), read("billing")}
	dnsPermissions      = []Permission{edit("dns")}
	emailPermissions    = []Permission{edit("email_routing_rule"), edit("email_routing_address"), read("workers_scripts")}
	rulesPermissions    = []Permission{edit("dynamic_redirect"), edit("zone_transform_rules"), edit("managed_headers"), edit("cache_settings"), edit("config_settings"), edit("origin"), edit("response_compression"), edit("page_rules")}
	firewallPermissions = []Permission{edit("zone_waf"), edit("firewall_services")}
)

// formNames are what Cloudflare's token form calls the keys (https://developers.cloudflare.com/fundamentals/api/reference/permissions/), in English as the form's documentation has them in any language.
var formNames = map[string]string{
	"access": "Access: Apps and Policies", "access_acct": "Access: Organizations, Identity Providers, and Groups", "access_audit_log": "Access: Audit Logs", "access_service_token": "Access: Service Tokens",
	"account_analytics": "Account Analytics", "account_api_tokens": "Account API Tokens", "account_settings": "Account Settings", "ai": "Workers AI", "aig": "AI Gateway", "analytics": "Analytics", "argotunnel": "Cloudflare Tunnel",
	"billing": "Billing", "cache": "Cache Purge", "cache_settings": "Cache Rules", "challenge_widgets": "Turnstile", "config_settings": "Config Rules", "d1": "D1", "dns": "DNS", "dynamic_redirect": "Single Redirect",
	"email_routing_address": "Email Routing Addresses", "email_routing_rule": "Email Routing Rules", "firewall_services": "Firewall Services", "account_logs": "Logs", "logs": "Logs", "managed_headers": "Managed Headers", "origin": "Origin Rules", "page": "Cloudflare Pages", "page_rules": "Page Rules",
	"images": "Cloudflare Images", "query_cache": "Hyperdrive", "queues": "Queues", "response_compression": "Response Compression", "ssl_and_certificates": "SSL and Certificates", "stream": "Stream", "teams": "Zero Trust", "vectorize": "Vectorize",
	"workers_kv_storage": "Workers KV Storage", "workers_r2": "Workers R2 Storage", "workers_routes": "Workers Routes", "workers_scripts": "Workers Scripts", "zone": "Zone", "zone_settings": "Zone Settings", "zone_transform_rules": "Transform Rules", "zone_waf": "Zone WAF",
}

// named are list's names in the form, each once, and the key of one of an app's own that has none here.
func named(list []Permission) []string {
	var names []string
	for _, p := range list {
		// The form has some of the account and of its websites under one name.
		if name := cmp.Or(formNames[p.Key], p.Key); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// permissionsOf are those of services without repetition: edit stands for read too. The accounts are read whatever the services are.
func permissionsOf(services []Service, readOnly bool) []Permission {
	all := []Permission{read("account_settings")}
	for _, s := range services {
		for _, p := range s.Permissions {
			if readOnly && p.Type == "edit" {
				p.Type = "read"
			}
			if readOnly && p.Type != "read" {
				continue
			}
			if i := slices.IndexFunc(all, func(known Permission) bool { return known.Key == p.Key }); i < 0 {
				all = append(all, p)
			} else if p.Type == "edit" {
				all[i] = p
			}
		}
	}
	return all
}

// TokenURL is the address of Cloudflare's form for an API token, with the app's name and the permissions of services filled in, for the user to trim. With readOnly it asks for reading alone.
func TokenURL(name string, services []Service, readOnly bool) string {
	data, err := json.Marshal(permissionsOf(services, readOnly))
	if err != nil {
		panic(err)
	}
	q := url.Values{"permissionGroupKeys": {string(data)}, "accountId": {"*"}, "zoneId": {"all"}, "name": {name}}
	return "https://dash.cloudflare.com/profile/api-tokens?" + q.Encode()
}
