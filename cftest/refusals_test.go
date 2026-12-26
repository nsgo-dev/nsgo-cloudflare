package cftest_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestRules sends what the API's reference and the limits pages rule out, each beside the same request within the rules: a fake that took it would hide from every test that a form lets it through.
func TestRules(t *testing.T) {
	type object = map[string]any
	const account = "accounts/" + cftest.AccountID
	long := func(n int) string { return strings.Repeat("x", n) }
	with := func(o object, key string, value any) object {
		out := object{key: value}
		for k, v := range o {
			if k != key {
				out[k] = v
			}
		}
		return out
	}
	list := func(of ...any) object { return object{"rules": of} }
	rule := object{"id": "a", "enabled": true, "conditions": object{"prefix": ""}}
	after := func(age any) object { return object{"condition": object{"type": "Age", "maxAge": age}} }
	widget := object{"name": "w", "mode": "managed", "domains": []string{"example.com"}, "clearance_level": "no_clearance"}
	gateway := object{"id": "one", "cache_invalidate_on_update": false, "cache_ttl": 0, "collect_logs": true, "rate_limiting_interval": 0, "rate_limiting_limit": 0}
	origin := object{"scheme": "postgres", "host": "db.example.com", "port": 5432, "database": "d", "user": "u", "password": "p"}
	config := object{"name": "h", "origin": origin}
	var roles []struct{ ID string }
	if err := cftest.Demo().Session().JSON(t.Context(), http.MethodGet, account+"/iam/permission_groups", nil, nil, &roles); err != nil {
		t.Fatal(err)
	}
	invitation := object{"email": "ana@example.net", "roles": []string{roles[0].ID}}
	limit := object{"name": "p", "product_id": "workers", "action": "notification", "notification_email": "ops@example.com", "threshold_cents": 100, "enabled": true}
	budget := func(dollars ...string) object {
		return object{"name": "b", "alert_type": "billing_budget_alert", "enabled": true, "filters": object{"total_spend_dollars": dollars}, "mechanisms": object{"email": []object{{"id": "ops@example.com"}}}}
	}
	gatewayPolicy := object{"name": "p", "action": "block", "enabled": true, "filters": []string{"dns"}, "traffic": `any(dns.domains[*] == "example.org")`}
	place := object{"name": "l", "networks": []object{{"network": "198.51.100.200/32"}}, "endpoints": object{"doh": object{"enabled": true}, "ipv4": object{"enabled": true}}}
	const (
		buckets      = account + "/r2/buckets"
		bucket       = buckets + "/acme-assets"
		bots         = "zones/" + cftest.ZoneID + "/bot_management"
		kv           = account + "/storage/kv/namespaces"
		widgets      = account + "/challenges/widgets"
		filters      = account + "/rules/lists"
		tunnels      = account + "/cfd_tunnel"
		gateways     = account + "/ai-gateway/gateways"
		configs      = account + "/hyperdrive/configs"
		people       = account + "/members"
		notices      = account + "/alerting/v3/policies"
		limits       = account + "/billing/spend-policies"
		gatewayRules = account + "/gateway/rules"
		places       = account + "/gateway/locations"
		entries      = account + "/gateway/lists"
		index        = account + "/vectorize/v2/indexes/product-images/metadata_index/create"
	)
	var shown []struct{ ID string }
	if err := cftest.Demo().Session().JSON(t.Context(), http.MethodGet, tunnels, nil, nil, &shown); err != nil || len(shown) == 0 {
		t.Fatalf("the demo's tunnels: %v, %v", shown, err)
	}
	tunnel := shown[0].ID // each demo has the same ones
	for name, one := range map[string]struct {
		method, path string
		bad, good    any
	}{
		"R2 bucket name":              {http.MethodPost, buckets, object{"name": "My_Bucket"}, object{"name": "my-bucket"}},
		"R2 location hint":            {http.MethodPost, buckets, object{"name": "my-bucket", "locationHint": "mars"}, object{"name": "my-bucket", "locationHint": "oc"}},
		"R2 storage class":            {http.MethodPost, buckets, object{"name": "my-bucket", "storageClass": "Frozen"}, object{"name": "my-bucket", "storageClass": "InfrequentAccess"}},
		"R2 domain without its zone":  {http.MethodPost, bucket + "/domains/custom", object{"domain": "files.example.com", "enabled": true}, object{"domain": "files.example.com", "enabled": true, "zoneId": cftest.ZoneID}},
		"R2 CORS without origins":     {http.MethodPut, bucket + "/cors", list(object{"allowed": object{"methods": []string{"GET"}}}), list(object{"allowed": object{"methods": []string{"GET"}, "origins": []string{"*"}}})},
		"R2 CORS method":              {http.MethodPut, bucket + "/cors", list(object{"allowed": object{"methods": []string{"PATCH"}, "origins": []string{"*"}}}), list(object{"allowed": object{"methods": []string{"HEAD"}, "origins": []string{"*"}}})},
		"R2 rule without conditions":  {http.MethodPut, bucket + "/lifecycle", list(object{"id": "a", "enabled": true}), list(rule)},
		"R2 rules with one id":        {http.MethodPut, bucket + "/lifecycle", list(rule, rule), list(rule, with(rule, "id", "b"))},
		"R2 rule's age":               {http.MethodPut, bucket + "/lifecycle", list(with(rule, "deleteObjectsTransition", after("30d"))), list(with(rule, "deleteObjectsTransition", after(86400)))},
		"R2 rule's class":             {http.MethodPut, bucket + "/lifecycle", list(with(rule, "storageClassTransitions", []any{with(after(1), "storageClass", "Standard")})), list(with(rule, "storageClassTransitions", []any{with(after(1), "storageClass", "InfrequentAccess")}))},
		"KV title":                    {http.MethodPost, kv, object{"title": long(513)}, object{"title": long(512)}},
		"KV without a title":          {http.MethodPost, kv, object{}, object{"title": "a"}},
		"notification's filters":      {http.MethodPost, notices, object{"name": "n", "alert_type": "http_alert_origin_error"}, object{"name": "n", "alert_type": "http_alert_origin_error", "filters": object{"zones": []string{cftest.ZoneID}}}},
		"Registrar check of nothing":  {http.MethodPost, account + "/registrar/domain-check", object{"domains": []string{}}, object{"domains": []string{"example.com"}}},
		"Registrar check of too many": {http.MethodPost, account + "/registrar/domain-check", object{"domains": slices.Repeat([]string{"example.com"}, 21)}, object{"domains": slices.Repeat([]string{"example.com"}, 20)}},
		"Registrar taken domain":      {http.MethodPost, account + "/registrar/registrations", object{"domain_name": "example.com"}, object{"domain_name": "acme-shop.com"}},
		"Registrar extension":         {http.MethodPost, account + "/registrar/registrations", object{"domain_name": "acme-shop.lol"}, object{"domain_name": "acme-shop.net"}},
		"Registrar term":              {http.MethodPost, account + "/registrar/registrations", object{"domain_name": "acme-shop.ai", "years": 1}, object{"domain_name": "acme-shop.ai", "years": 2}},
		"Bot action":                  {http.MethodPut, bots, object{"sbfm_verified_bots": "managed_challenge"}, object{"sbfm_verified_bots": "block"}},
		"Bot setting of a plan":       {http.MethodPut, bots, object{"sbfm_likely_automated": "block"}, object{"sbfm_definitely_automated": "block"}},
		"Turnstile name":              {http.MethodPost, widgets, with(widget, "name", long(255)), with(widget, "name", long(254))},
		"Turnstile mode":              {http.MethodPost, widgets, with(widget, "mode", "visible"), with(widget, "mode", "invisible")},
		"Turnstile clearance":         {http.MethodPost, widgets, with(widget, "clearance_level", "all"), with(widget, "clearance_level", "interactive")},
		"Turnstile domains":           {http.MethodPost, widgets, with(widget, "domains", slices.Repeat([]string{"example.com"}, 11)), with(widget, "domains", []string{"example.com", "2001:db8::1"})},
		"list name":                   {http.MethodPost, filters, object{"name": "my-list", "kind": "ip"}, object{"name": "my_list", "kind": "ip"}},
		"list kind":                   {http.MethodPost, filters, object{"name": "a", "kind": "country"}, object{"name": "a", "kind": "asn"}},
		"list description":            {http.MethodPost, filters, object{"name": "a", "kind": "ip", "description": long(501)}, object{"name": "a", "kind": "ip", "description": long(500)}},
		"tunnel without a name":       {http.MethodPost, tunnels, object{"config_src": "cloudflare"}, object{"name": "t"}},
		"tunnel secret":               {http.MethodPost, tunnels, object{"name": "t", "tunnel_secret": "c2hvcnQ="}, object{"name": "t", "tunnel_secret": "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="}},
		"route to a host":             {http.MethodPost, account + "/zerotrust/routes/hostname", object{"hostname": "10.0.0.1", "tunnel_id": tunnel}, object{"hostname": "nas.example.net", "tunnel_id": tunnel}},
		"route's network":             {http.MethodPost, account + "/teamnet/routes", object{"network": "10.0.0.1/8", "tunnel_id": tunnel}, object{"network": "10.0.0.0/8", "tunnel_id": tunnel}},
		"virtual network's name":      {http.MethodPost, account + "/teamnet/virtual_networks", object{"name": "default"}, object{"name": "other"}},
		"gateway retries":             {http.MethodPost, gateways, with(gateway, "retry_max_attempts", 6), with(gateway, "retry_max_attempts", 5)},
		"gateway kept logs":           {http.MethodPost, gateways, with(gateway, "log_management", 9999), with(gateway, "log_management", 10000)},
		"gateway technique":           {http.MethodPost, gateways, with(gateway, "rate_limiting_technique", "leaky"), with(gateway, "rate_limiting_technique", "sliding")},
		"instances of a container":    {http.MethodPatch, account + "/containers/applications/" + cftest.ContainerID, object{"max_instances": -1}, object{"max_instances": 20}},
		"registry's password":         {http.MethodPost, account + "/containers/registries/registry.cloudflare.com/credentials", object{"permissions": []string{"pull"}}, object{"permissions": []string{"pull"}, "expiration_minutes": 5}},
		"Hyperdrive scheme":           {http.MethodPost, configs, with(config, "origin", with(origin, "scheme", "oracle")), with(config, "origin", with(origin, "scheme", "postgresql"))},
		"Hyperdrive user":             {http.MethodPost, configs, with(config, "origin", with(origin, "user", long(64))), with(config, "origin", with(origin, "user", long(63)))},
		"Hyperdrive database":         {http.MethodPost, configs, with(config, "origin", with(origin, "database", long(64))), with(config, "origin", with(origin, "database", long(63)))},
		"Hyperdrive stale":            {http.MethodPost, configs, with(config, "caching", object{"max_age": 60, "stale_while_revalidate": -1}), with(config, "caching", object{"max_age": 60, "stale_while_revalidate": 0})},
		"spend policy's name":         {http.MethodPost, limits, with(limit, "name", " "), with(limit, "name", long(200))},
		"spend policy's product":      {http.MethodPost, limits, with(limit, "product_id", "r2"), with(limit, "product_id", "durable_objects")},
		"spend policy's threshold":    {http.MethodPost, limits, with(limit, "threshold_cents", 0), with(limit, "threshold_cents", 1)},
		"spend policy's email":        {http.MethodPost, limits, with(limit, "notification_email", ""), limit},
		"spend policy's bare email":   {http.MethodPost, limits, with(limit, "notification_email", "Ops <ops@example.com>"), limit},
		"second limit that stops":     {http.MethodPost, limits, with(limit, "action", "usage_block"), with(with(limit, "action", "usage_block"), "enabled", false)},
		"budget of nothing":           {http.MethodPost, notices, budget("0"), budget("0.01")},
		"budget of two amounts":       {http.MethodPost, notices, budget("1", "2"), budget("1")},
		"Gateway policy's action":     {http.MethodPost, gatewayRules, with(gatewayPolicy, "action", "isolate"), with(gatewayPolicy, "action", "allow")},
		"Gateway policy's expression": {http.MethodPost, gatewayRules, with(gatewayPolicy, "traffic", `any(dns.domains[*] == "example.org)`), gatewayPolicy},
		"Gateway policy's order":      {http.MethodPost, gatewayRules, with(gatewayPolicy, "precedence", 1000), with(gatewayPolicy, "precedence", 1001)},
		"Gateway location's network":  {http.MethodPost, places, with(place, "networks", []object{}), place},
		"Gateway list's entry":        {http.MethodPost, entries, object{"name": "l", "type": "IP", "items": []object{{"value": "example.org"}}}, object{"name": "l", "type": "IP", "items": []object{{"value": "192.0.2.0/24"}}}},
		"Vectorize filtered property": {http.MethodPost, index, object{"propertyName": "$size", "indexType": "string"}, object{"propertyName": "size", "indexType": "string"}},
		"invitation's address":        {http.MethodPost, people, with(invitation, "email", long(80)+"@example.com"), invitation},
		"invitation of a member":      {http.MethodPost, people, with(invitation, "email", "lee@example.com"), invitation},
		"invitation without roles":    {http.MethodPost, people, object{"email": "ana@example.net"}, invitation},
		"invitation's role":           {http.MethodPost, people, with(invitation, "roles", []string{"none"}), invitation},
		"account's name":              {http.MethodPut, account, object{"name": long(66)}, object{"name": long(65)}},
		"account's abuse contact":     {http.MethodPut, account, object{"name": "a", "settings": object{"abuse_contact_email": "abuse"}}, object{"name": "a", "settings": object{"abuse_contact_email": ""}}},
		"profile's phone":             {http.MethodPatch, "user", object{"telephone": long(21)}, object{"telephone": long(20)}},
	} {
		if err := cftest.Demo().Session().JSON(t.Context(), one.method, one.path, nil, one.bad, nil); session.Message(err) == "" {
			t.Errorf("%s: taken", name)
		}
		if err := cftest.Demo().Session().JSON(t.Context(), one.method, one.path, nil, one.good, nil); err != nil {
			t.Errorf("%s: within the rules, yet %v", name, err)
		}
	}
}
