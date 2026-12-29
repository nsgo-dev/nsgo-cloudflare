package console

import (
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// dashboards are the pages of Cloudflare's dashboard that the console has a place for, by the places that lead there. What is under one in the dashboard and is not here itself is part of it.
var dashboards = []struct {
	at      kit.Place
	service string
	// page is the website's.
	page string
}{
	{kit.DashHome, "home", ""}, {kit.DashZones, "zones", ""}, {kit.DashZone, "zones", ""}, {"{}/dns", "zones", "dns"}, {"{}/email", "zones", "email"}, {"{}/caching", "zones", "caching"}, {kit.DashSSL, "zones", "ssl"}, {kit.DashSecurity, "zones", "security"}, {"{}/security", "zones", "firewall"},
	{"{}/speed", "zones", "speed"}, {kit.DashHealth, "zones", "health"}, {"{}/rules", "zones", "rules"}, {kit.DashErrorPages, "zones", "rules"}, {kit.DashHostnames, "zones", "customhostnames"}, {"{}/traffic/load-balancing", "zones", "loadbalancing"}, {kit.DashCrawlers, "zones", "crawlers"}, {kit.DashSpeedTests, "zones", "speedtests"}, {kit.DashWaitingRooms, "zones", "waitingrooms"},
	{kit.DashWorkers, "workers", ""}, {"workers/services/view/{}", "workers", ""}, {kit.DashDurableObjects, "durableobjects", ""}, {kit.DashNamespace, "durableobjects", ""}, {kit.DashWorkflows, "workflows", ""}, {kit.DashWorkflow, "workflows", ""}, {kit.DashContainers, "containers", ""},
	{kit.DashPages, "pages", ""}, {kit.DashQueues, "queues", ""}, {kit.DashQueue, "queues", ""}, {kit.DashFlagship, "flagship", ""}, {kit.DashBrowser, "browser", ""}, {"r2", "r2", ""}, {kit.DashBucket, "r2", ""}, {kit.DashD1, "d1", ""}, {kit.DashDatabase, "d1", ""}, {"workers/kv", "kv", ""}, {kit.DashKVNamespace, "kv", ""},
	{kit.DashHyperdrive, "hyperdrive", ""}, {kit.DashConfig, "hyperdrive", ""}, {kit.DashVectorize, "vectorize", ""}, {kit.DashDatasets, "analyticsengine", ""}, {"pipelines", "pipelines", ""}, {kit.DashWorkersAI, "workersai", ""}, {kit.DashAIGateway, "aigateway", ""}, {kit.DashGateway, "aigateway", ""}, {kit.DashAISearch, "aisearch", ""}, {kit.DashSecretsStore, "secretsstore", ""}, {"images", "images", ""}, {"stream", "stream", ""}, {"realtime", "realtime", ""},
	{kit.DashTunnels, "tunnels", ""}, {kit.DashTunnel, "tunnels", ""}, {kit.DashVPC, "vpc", ""}, {kit.DashTurnstile, "turnstile", ""}, {kit.DashWidget, "turnstile", ""}, {"one:access", "access", ""}, {kit.DashLogins, "access", ""}, {"one:gateway", "gateway", ""}, {kit.DashFilterLists, "gateway", ""}, {kit.DashQueries, "gateway", ""}, {kit.DashDevices, "devices", ""},
	{kit.DashConfigurations, "lists", ""}, {kit.DashRedirects, "lists", ""}, {"domains/registrations", "registrar", ""}, {"registrar", "registrar", ""}, {kit.DashWebAnalytics, "webanalytics", ""}, {kit.DashInsights, "securitycenter", ""}, {kit.DashInvestigate, "urlscanner", ""},
	{kit.DashTokens, "tokens", ""}, {kit.DashMyTokens, "tokens", ""}, {kit.DashAudit, "audit", ""}, {kit.DashLogpush, "logpush", ""}, {kit.DashZoneLogpush, "zones", "logpush"}, {kit.DashMembers, "members", ""}, {kit.DashNotifications, "notifications", ""}, {kit.DashBilling, "billing", ""}, {kit.DashProfile, "account", ""},
}

// ParseDashboardURL finds the place that an address of Cloudflare's dashboard, dash.cloudflare.com or one.dash.cloudflare.com, is about, and its account, empty when the address leaves that open. ok is false for any other address, and for a page the console has nothing like.
func ParseDashboardURL(address string) (account string, place Place, ok bool) {
	trimmed := strings.TrimSpace(address)
	if !strings.HasPrefix(trimmed, "https://") {
		return "", Place{}, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" {
		return "", Place{}, false
	}
	zeroTrust := u.Host == "one.dash.cloudflare.com"
	if !zeroTrust && u.Host != "dash.cloudflare.com" {
		return "", Place{}, false
	}
	path := u.EscapedPath()
	if to := u.Query().Get("to"); strings.Trim(path, "/") == "" && to != "" {
		path = to
	}
	var parts []string
	for part := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		if part, err = url.PathUnescape(part); err != nil {
			return "", Place{}, false
		}
		parts = append(parts, part)
	}
	if parts[0] == ":account" || isID(parts[0]) {
		if isID(parts[0]) {
			account = parts[0]
		}
		parts = parts[1:]
	} else {
		// The pages of the user's own are under no account.
		parts[0] = "/" + parts[0]
	}
	most := 0
	for _, d := range dashboards {
		pattern, one := strings.CutPrefix(string(d.at), "one:")
		if one != zeroTrust {
			continue
		}
		if names, n := match(pattern, parts); n > most {
			most, ok = n, true
			place = Place{Service: d.service, Item: itemOf(d.at, names), Page: d.page}
		}
	}
	return account, place, ok
}

// isID reports whether s has the form of an account's ID.
func isID(s string) bool {
	return len(s) == 32 && strings.Trim(s, "0123456789abcdef") == ""
}

// match gives the names that stand for the "{}" of pattern in parts, and how many parts it covers, none when they begin with something else.
func match(pattern string, parts []string) (names []string, n int) {
	own := strings.HasPrefix(pattern, "/")
	want := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	if own {
		want[0] = "/" + want[0]
	}
	if len(want) > len(parts) {
		return nil, 0
	}
	for i, w := range want {
		switch {
		case w == "{}" && (i > 0 || strings.Contains(parts[0], ".")):
			// The first part is a website's domain, which has a dot, or a word.
			names = append(names, parts[i])
		case w != parts[i]:
			return nil, 0
		}
	}
	return names, len(want)
}

// itemOf is what the service's view takes for the names in an address of at.
func itemOf(at kit.Place, names []string) string {
	if at == kit.DashBucket && names[0] == "default" {
		// Which the dashboard calls the buckets without a jurisdiction.
		names = names[1:]
	}
	return strings.Join(names, "/")
}
