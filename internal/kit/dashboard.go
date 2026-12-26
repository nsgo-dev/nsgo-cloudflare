package kit

import (
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Place is a page of Cloudflare's dashboard, as the path to it: under an account unless it starts with "/", in the Zero Trust dashboard after "one:", with "{}" for each name or ID in it. Cloudflare promises none of these paths, so all of them are here. Its documentation has a zone's, those without a "{}", a Worker's and a Pages project's; the others are the addresses that public projects link to.
type Place string

const (
	DashHome           Place = "home"
	DashZones          Place = "domains/overview"
	DashZone           Place = "{}"
	DashDNS            Place = "{}/dns/records"
	DashDNSSettings    Place = "{}/dns/settings"
	DashHealth         Place = "{}/traffic/health-checks"
	DashWaitingRooms   Place = "{}/traffic/waiting-rooms"
	DashEmail          Place = "{}/email/routing"
	DashCaching        Place = "{}/caching/configuration"
	DashSSL            Place = "{}/ssl-tls"
	DashEdgeCerts      Place = "{}/ssl-tls/edge-certificates"
	DashHostnames      Place = "{}/ssl-tls/custom-hostnames"
	DashSecurity       Place = "{}/security/settings"
	DashSpeed          Place = "{}/speed/optimization"
	DashSpeedTests     Place = "{}/speed/test"
	DashRules          Place = "{}/rules/overview"
	DashPageRules      Place = "{}/rules/page-rules"
	DashConnector      Place = "{}/rules/cloud-connector"
	DashErrorPages     Place = "{}/error-pages"
	DashFirewall       Place = "{}/security/security-rules"
	DashWebAssets      Place = "{}/security/web-assets"
	DashWorkers        Place = "workers-and-pages"
	DashWorker         Place = "workers/services/view/{}/production"
	DashDurableObjects Place = "workers/durable-objects"
	DashNamespace      Place = "workers/durable-objects/view/{}"
	DashWorkflows      Place = "workers/workflows"
	DashContainers     Place = "workers/containers"
	DashWorkflow       Place = "workers/workflows/{}"
	DashInstance       Place = "workers/workflows/{}/instance/{}"
	DashPages          Place = "pages/view/{}"
	DashDeployment     Place = "pages/view/{}/{}"
	DashQueues         Place = "workers/queues"
	DashQueue          Place = "workers/queues/{}"
	DashBrowser        Place = "workers/browser-run"
	DashR2             Place = "r2/overview"
	DashBucket         Place = "r2/{}/buckets/{}"
	DashBucketSettings Place = "r2/{}/buckets/{}/settings"
	DashMigrations     Place = "r2/slurper"
	DashD1             Place = "workers/d1"
	DashDatabase       Place = "workers/d1/databases/{}"
	DashKV             Place = "workers/kv/namespaces"
	DashKVNamespace    Place = "workers/kv/namespaces/{}"
	DashHyperdrive     Place = "workers/hyperdrive"
	DashConfig         Place = "workers/hyperdrive/{}"
	DashVectorize      Place = "ai/vectorize"
	DashDatasets       Place = "workers/analytics-engine"
	DashPipelines      Place = "pipelines/overview"
	DashSinks          Place = "pipelines/sinks"
	DashWorkersAI      Place = "ai/workers-ai"
	DashAIGateway      Place = "ai/ai-gateway"
	DashGateway        Place = "ai/ai-gateway/gateways/{}"
	DashTunnels        Place = "tunnels"
	DashTunnel         Place = "tunnels/{}"
	DashVPC            Place = "workers/vpc"
	DashFlagship       Place = "flagship"
	DashLogpush        Place = "logs"
	DashZoneLogpush    Place = "{}/analytics/logs"
	DashTurnstile      Place = "turnstile"
	DashWidget         Place = "turnstile/widget/{}"
	DashTokens         Place = "api-tokens"
	DashMyTokens       Place = "/profile/api-tokens"
	DashAudit          Place = "audit-log"
	DashZeroTrust      Place = "one:"
	DashApps           Place = "one:access/apps"
	DashPolicies       Place = "one:access/policies"
	DashGroups         Place = "one:access/rule-groups"
	DashServiceTokens  Place = "one:access/service-auth/service-tokens"
	DashLogins         Place = "one:logs/access"
	DashBalancing      Place = "load-balancing"
	DashCrawlers       Place = "{}/ai"
	DashZaraz          Place = "tag-management/zaraz"
	DashZarazHistory   Place = "tag-management/history"
	DashConfigurations Place = "configurations"
	DashProfile        Place = "/profile"
	DashAccounts       Place = "/"
	DashMembers        Place = "members"
	DashRedirects      Place = "bulk-redirects"
	DashRegistrations  Place = "domains/registrations"
	DashRegister       Place = "registrar/register"
	DashNotifications  Place = "notifications"
	DashBilling        Place = "billing"
	DashWebAnalytics   Place = "web-analytics"
	DashInsights       Place = "security-center"
	DashInvestigate    Place = "security-center/investigate"
	DashSecretsStore   Place = "secrets-store"
	DashAISearch       Place = "ai/ai-search"
	DashImages         Place = "images/hosted"
	DashStream         Place = "stream/videos"
	DashInputs         Place = "stream/inputs"
	DashSFU            Place = "realtime/sfu"
	DashTURN           Place = "realtime/turn"
	DashFilters        Place = "one:gateway/policies"
	DashLocations      Place = "one:gateway/locations"
	DashFilterLists    Place = "one:team/lists"
	DashQueries        Place = "one:analytics/dashboards/dns-query"
	DashDevices        Place = "one:team-resources/devices"
	DashProfiles       Place = "one:team-resources/devices/device-profiles"
)

// In is the place's address for an account, with names in it, or "" while one of them is not known. Without an account the dashboard asks for one.
func (p Place) In(account string, names ...string) string {
	dash := "https://dash.cloudflare.com/"
	path, zeroTrust := strings.CutPrefix(string(p), "one:")
	if zeroTrust {
		dash = "https://one.dash.cloudflare.com/"
	}
	for _, name := range names {
		if name == "" {
			return ""
		}
		path = strings.Replace(path, "{}", url.PathEscape(name), 1)
	}
	switch {
	case strings.HasPrefix(path, "/"):
		return dash + path[1:]
	case account == "":
		return dash + "?to=/:account/" + path
	}
	return dash + url.PathEscape(account) + "/" + path
}

// LinkKey is provided by a console whose app has links to its pages, and gives the one to the page that shows.
var LinkKey = core.NewKey[func() string]("nsgo-cloudflare link", nil)

// Pin is how a console keeps the place that shows among those the user goes back to.
type Pin struct {
	// Can reports whether the place is one to keep, and On whether it is kept.
	Can, On func() bool
	Toggle  func()
}

// PinKey is provided by a console that keeps places.
var PinKey = core.NewKey[*Pin]("nsgo-cloudflare pin", nil)

// InDashboard is the item of a page's menu that opens address, which a Place gave, in the browser, after those that pin the page and copy the app's own link to it where the console has such. Without an address it is these alone, for what the dashboard has no page of.
func InDashboard(cx *core.Scope, address string) core.Node {
	pin, link := PinKey.Use(cx), LinkKey.Use(cx)
	var items core.Group
	if pin != nil {
		items = append(items, core.Show{When: pin.Can, Then: func(cx *core.Scope) core.Node {
			return ui.MenuItem{TextFunc: func() string {
				if pin.On() {
					return locales.Unpin(cx)
				}
				return locales.Pin(cx)
			}, Icon: pinIcon, TestID: "pin", OnSelect: func() { core.Untracked(cx, func() bool { pin.Toggle(); return true }) }}
		}})
	}
	if link != nil {
		items = append(items, ui.MenuItem{Text: locales.CopyLink(cx), Icon: linkIcon, TestID: "copy-link", OnSelect: func() { copyText(cx, core.Untracked(cx, link)) }})
	}
	if address != "" {
		items = append(items, ui.MenuItem{Text: locales.OpenInDashboard(cx), Icon: externalIcon, TestID: "dashboard", OnSelect: func() { cx.OpenURL(address, nil) }})
	}
	return items
}

// DashboardButton opens address, which a Place gave, beside words that send the user to the dashboard.
func DashboardButton(cx *core.Scope, address string) core.Node {
	if address == "" {
		return core.Group{}
	}
	return ui.Button{Text: locales.OpenInDashboard(cx), Icon: externalIcon, Variant: ui.ButtonSecondary, TestID: "open-dashboard", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() { cx.OpenURL(address, nil) }}
}

// DashboardMenu is More for a page that has nothing else to put in it, or only items, which come first.
func DashboardMenu(cx *core.Scope, address string, items ...core.Node) core.Node {
	menu := More(core.NewSignal(cx, false), locales.More(cx), append(items, InDashboard(cx, address))...)
	// A page under this one in the stack may have it while this one has another.
	menu.TestID = "menu"
	pin := PinKey.Use(cx)
	switch {
	case address != "" || len(items) > 0 || LinkKey.Use(cx) != nil:
		return menu
	case pin != nil:
		return core.Show{When: pin.Can, Then: func(*core.Scope) core.Node { return menu }}
	}
	return core.Group{}
}
