package console

import (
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
