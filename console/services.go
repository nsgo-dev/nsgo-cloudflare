package console

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/services/account"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser"
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/home"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images"
	"github.com/nsgo-dev/nsgo-cloudflare/services/k2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing"
	"github.com/nsgo-dev/nsgo-cloudflare/services/logpush"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pipelines"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/realtime"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/services/securitycenter"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
	"github.com/nsgo-dev/nsgo-cloudflare/services/urlscanner"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc"
	"github.com/nsgo-dev/nsgo-cloudflare/services/waitingrooms"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zaraz"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Services are all this module has, in the sidebar's order. The slice is the caller's to change. own are the pages an app has for each website, which its overview opens beside the console's.
func Services(own ...zones.Page) []Service {
	return []Service{
		{ID: "home", Section: func(*core.Scope) string { return "" }, Title: locales.Home, Icon: lucide.House, Permissions: []Permission{read("account_analytics"), read("zone"), read("analytics"), read("argotunnel"), read("page")}, View: func(s *session.Session, a session.Account) core.Node {
			return home.View{Session: s, AccountID: a.ID}
		}},
		{ID: "zones", Section: locales.Domains, Title: locales.Zones, Icon: lucide.Globe, Permissions: slices.Concat(websitePermissions, dnsPermissions, emailPermissions, rulesPermissions, firewallPermissions), items: zoneItems, pages: append(zonePages(), own...), View: func(s *session.Session, a session.Account) core.Node {
			return zones.View{Session: s, AccountID: a.ID, Pages: append(zonePages(), own...)}
		}},
		{ID: "registrar", Section: locales.Domains, Title: locales.Registrar, Icon: lucide.BadgeCheck, View: func(s *session.Session, a session.Account) core.Node {
			return registrar.View{Session: s, AccountID: a.ID}
		}},
		{ID: "webanalytics", Section: locales.Domains, Title: locales.WebAnalytics, Icon: lucide.ChartColumn, Permissions: []Permission{edit("account_settings"), read("account_analytics"), read("zone")}, View: func(s *session.Session, a session.Account) core.Node {
			return webanalytics.View{Session: s, AccountID: a.ID}
		}},
		{ID: "workers", Section: locales.Compute, Title: locales.Workers, Icon: lucide.Zap, Permissions: []Permission{edit("workers_scripts"), edit("workers_routes"), read("account_analytics"), read("zone")}, items: workerItems, View: func(s *session.Session, a session.Account) core.Node {
			return workers.View{Session: s, AccountID: a.ID}
		}},
		{ID: "durableobjects", Section: locales.Compute, Title: locales.DurableObjects, Icon: lucide.Boxes, Permissions: []Permission{edit("workers_scripts"), read("account_analytics")}, View: func(s *session.Session, a session.Account) core.Node {
			return durableobjects.View{Session: s, AccountID: a.ID}
		}},
		{ID: "workflows", Section: locales.Compute, Title: locales.Workflows, Icon: lucide.Workflow, Permissions: []Permission{edit("workers_scripts"), read("account_analytics")}, View: func(s *session.Session, a session.Account) core.Node {
			return workflows.View{Session: s, AccountID: a.ID}
		}},
		{ID: "containers", Section: locales.Compute, Title: locales.Containers, Icon: lucide.Container, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Containers"}, containers.View{Session: s, AccountID: a.ID})
		}},
		{ID: "pages", Section: locales.Compute, Title: locales.Pages, Icon: lucide.PanelsTopLeft, Permissions: []Permission{edit("page")}, items: projectItems, View: func(s *session.Session, a session.Account) core.Node {
			return pages.View{Session: s, AccountID: a.ID}
		}},
		{ID: "queues", Section: locales.Compute, Title: locales.Queues, Icon: lucide.ListOrdered, Permissions: []Permission{edit("queues"), read("account_analytics")}, items: queueItems, View: func(s *session.Session, a session.Account) core.Node {
			return queues.View{Session: s, AccountID: a.ID}
		}},
		{ID: "k2", Section: locales.Compute, Title: locales.K2, Icon: lucide.Radio, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"K2 Config"}, k2.View{Session: s, AccountID: a.ID})
		}},
		{ID: "flagship", Section: locales.Compute, Title: locales.Flagship, Icon: lucide.Flag, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Flagship"}, flagship.View{Session: s, AccountID: a.ID})
		}},
		{ID: "browser", Section: locales.Compute, Title: locales.Browser, Icon: lucide.AppWindow, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Browser Rendering"}, browser.View{Session: s, AccountID: a.ID})
		}},
		{ID: "r2", Section: locales.Storage, Title: locales.R2, Icon: lucide.Archive, Permissions: []Permission{edit("workers_r2"), read("account_analytics"), read("account_api_tokens"), read("zone")}, items: bucketItems, View: func(s *session.Session, a session.Account) core.Node {
			return r2.View{Session: s, AccountID: a.ID}
		}},
		{ID: "d1", Section: locales.Storage, Title: locales.D1, Icon: lucide.Database, Permissions: []Permission{edit("d1"), read("account_analytics")}, items: databaseItems, View: func(s *session.Session, a session.Account) core.Node {
			return d1.View{Session: s, AccountID: a.ID}
		}},
		{ID: "kv", Section: locales.Storage, Title: locales.Kv, Icon: lucide.KeyRound, Permissions: []Permission{edit("workers_kv_storage"), read("account_analytics")}, items: namespaceItems, View: func(s *session.Session, a session.Account) core.Node {
			return kv.View{Session: s, AccountID: a.ID}
		}},
		{ID: "hyperdrive", Section: locales.Storage, Title: locales.Hyperdrive, Icon: lucide.DatabaseZap, Permissions: []Permission{edit("query_cache")}, View: func(s *session.Session, a session.Account) core.Node {
			return hyperdrive.View{Session: s, AccountID: a.ID}
		}},
		{ID: "vectorize", Section: locales.Storage, Title: locales.Vectorize, Icon: lucide.Radar, Permissions: []Permission{edit("vectorize")}, View: func(s *session.Session, a session.Account) core.Node {
			return vectorize.View{Session: s, AccountID: a.ID}
		}},
		{ID: "analyticsengine", Section: locales.Storage, Title: locales.AnalyticsEngine, Icon: lucide.ChartNoAxesCombined, Permissions: []Permission{read("account_analytics")}, View: func(s *session.Session, a session.Account) core.Node {
			return analyticsengine.View{Session: s, AccountID: a.ID}
		}},
		{ID: "pipelines", Section: locales.Storage, Title: locales.Pipelines, Icon: lucide.Combine, Permissions: []Permission{read("workers_r2")}, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Workers Pipelines", "Workers R2 Storage"}, pipelines.View{Session: s, AccountID: a.ID})
		}},
		{ID: "secretsstore", Section: locales.Storage, Title: locales.SecretsStore, Icon: lucide.Vault, View: func(s *session.Session, a session.Account) core.Node {
			return secretsstore.View{Session: s, AccountID: a.ID}
		}},
		{ID: "workersai", Section: locales.Ai, Title: locales.WorkersAI, Icon: lucide.Sparkles, Permissions: []Permission{edit("ai")}, View: func(s *session.Session, a session.Account) core.Node {
			return workersai.View{Session: s, AccountID: a.ID}
		}},
		{ID: "aigateway", Section: locales.Ai, Title: locales.AiGateway, Icon: lucide.Waypoints, Permissions: []Permission{edit("aig")}, View: func(s *session.Session, a session.Account) core.Node {
			return aigateway.View{Session: s, AccountID: a.ID}
		}},
		{ID: "aisearch", Section: locales.Ai, Title: locales.AiSearch, Icon: lucide.TextSearch, View: func(s *session.Session, a session.Account) core.Node {
			return aisearch.View{Session: s, AccountID: a.ID}
		}},
		{ID: "images", Section: locales.Media, Title: locales.Images, Icon: lucide.Images, Permissions: []Permission{edit("images")}, View: func(s *session.Session, a session.Account) core.Node {
			return images.View{Session: s, AccountID: a.ID}
		}},
		{ID: "stream", Section: locales.Media, Title: locales.Stream, Icon: lucide.Clapperboard, Permissions: []Permission{edit("stream")}, View: func(s *session.Session, a session.Account) core.Node {
			return stream.View{Session: s, AccountID: a.ID}
		}},
		{ID: "realtime", Section: locales.Media, Title: locales.Realtime, Icon: lucide.Video, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Realtime"}, realtime.View{Session: s, AccountID: a.ID})
		}},
		{ID: "access", Section: locales.Security, Title: locales.Access, Icon: lucide.UserLock, Permissions: []Permission{edit("access"), edit("access_acct"), edit("access_service_token"), read("access_audit_log"), read("teams")}, View: func(s *session.Session, a session.Account) core.Node {
			return access.View{Session: s, AccountID: a.ID}
		}},
		{ID: "gateway", Section: locales.Security, Title: locales.Gateway, Icon: lucide.Funnel, Permissions: []Permission{edit("teams"), read("account_analytics")}, View: func(s *session.Session, a session.Account) core.Node {
			return gateway.View{Session: s, AccountID: a.ID}
		}},
		{ID: "devices", Section: locales.Security, Title: locales.Devices, Icon: lucide.MonitorSmartphone, Permissions: []Permission{edit("teams")}, View: func(s *session.Session, a session.Account) core.Node {
			return devices.View{Session: s, AccountID: a.ID}
		}},
		{ID: "tunnels", Section: locales.Security, Title: locales.Tunnels, Icon: lucide.Cable, Permissions: []Permission{edit("argotunnel"), edit("dns"), read("zone")}, items: tunnelItems, View: func(s *session.Session, a session.Account) core.Node {
			return tunnels.View{Session: s, AccountID: a.ID}
		}},
		{ID: "vpc", Section: locales.Security, Title: locales.Vpc, Icon: lucide.EthernetPort, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"Connectivity Directory"}, vpc.View{Session: s, AccountID: a.ID})
		}},
		{ID: "turnstile", Section: locales.Security, Title: locales.Turnstile, Icon: lucide.ShieldCheck, Permissions: []Permission{edit("challenge_widgets"), read("account_analytics")}, View: func(s *session.Session, a session.Account) core.Node {
			return turnstile.View{Session: s, AccountID: a.ID}
		}},
		{ID: "lists", Section: locales.Security, Title: locales.Lists, Icon: lucide.ListChecks, View: func(s *session.Session, a session.Account) core.Node {
			return lists.View{Session: s, AccountID: a.ID}
		}},
		{ID: "securitycenter", Section: locales.Security, Title: locales.SecurityInsights, Icon: lucide.Siren, View: func(s *session.Session, a session.Account) core.Node {
			return securitycenter.View{Session: s, AccountID: a.ID}
		}},
		{ID: "urlscanner", Section: locales.Security, Title: locales.UrlScanner, Icon: lucide.ScanSearch, View: func(s *session.Session, a session.Account) core.Node {
			return kit.Needing([]string{"URL Scanner"}, urlscanner.View{Session: s, AccountID: a.ID})
		}},
		{ID: "account", Section: locales.Manage, Title: locales.AccountProfile, Icon: lucide.Settings, Permissions: []Permission{edit("account_settings")}, View: func(s *session.Session, a session.Account) core.Node {
			return account.View{Session: s, AccountID: a.ID}
		}},
		{ID: "members", Section: locales.Manage, Title: locales.Members, Icon: lucide.Users, Permissions: []Permission{edit("account_settings"), read("zone")}, View: func(s *session.Session, a session.Account) core.Node {
			return members.View{Session: s, AccountID: a.ID}
		}},
		{ID: "tokens", Section: locales.Manage, Title: locales.Tokens, Icon: lucide.KeySquare, Permissions: []Permission{read("account_api_tokens"), read("zone")}, View: func(s *session.Session, a session.Account) core.Node {
			return tokens.View{Session: s, AccountID: a.ID}
		}},
		{ID: "audit", Section: locales.Manage, Title: locales.Audit, Icon: lucide.ScrollText, Permissions: []Permission{read("account_settings")}, View: func(s *session.Session, a session.Account) core.Node {
			return audit.View{Session: s, AccountID: a.ID}
		}},
		{ID: "logpush", Section: locales.Manage, Title: locales.Logpush, Icon: lucide.FileOutput, Permissions: []Permission{edit("account_logs"), edit("logs")}, View: func(s *session.Session, a session.Account) core.Node {
			return logpush.View{Session: s, AccountID: a.ID}
		}},
		{ID: "notifications", Section: locales.Manage, Title: locales.Notifications, Icon: lucide.Bell, Permissions: []Permission{edit("account_settings"), read("zone"), read("page"), read("argotunnel"), read("access_service_token")}, View: func(s *session.Session, a session.Account) core.Node {
			return notifications.View{Session: s, AccountID: a.ID}
		}},
		{ID: "billing", Section: locales.Manage, Title: locales.Billing, Icon: lucide.CreditCard, Permissions: []Permission{read("billing")}, View: func(s *session.Session, a session.Account) core.Node {
			return billing.View{Session: s, AccountID: a.ID}
		}},
	}
}

// zonePages are a zone's: those of zones, with email beside the DNS records it writes, then what decides on requests and sends their logs elsewhere, and what Cloudflare adds to a website.
func zonePages() []zones.Page {
	pages := zones.Pages()
	if i := slices.IndexFunc(pages, func(p zones.Page) bool { return p.ID == "dns" }); i >= 0 {
		records := pages[i].View
		pages[i].View = func(s *session.Session, z zones.Zone, back func()) core.Node {
			return kit.Needing(named(dnsPermissions), records(s, z, back))
		}
	}
	pages = slices.Insert(pages, 1, zones.Page{ID: "email", Title: locales.Email, Icon: lucide.Mail, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing(named(emailPermissions), email.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}})
	return append(pages, zones.Page{ID: "rules", Title: locales.Rules, Icon: lucide.Route, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing(named(rulesPermissions), rules.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "firewall", Title: locales.Firewall, Icon: lucide.ShieldAlert, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing(named(firewallPermissions), firewall.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "loadbalancing", Title: locales.LoadBalancing, Icon: lucide.Split, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing([]string{"Load Balancers", "Load Balancing: Monitors and Pools"}, loadbalancing.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "customhostnames", Title: locales.CustomHostnames, Icon: lucide.Globe, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing(named([]Permission{edit("ssl_and_certificates")}), customhostnames.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "zaraz", Title: func(*core.Scope) string { return "Zaraz" }, Icon: lucide.Blocks, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing([]string{"Zaraz"}, zaraz.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "waitingrooms", Title: locales.WaitingRooms, Icon: lucide.Hourglass, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing([]string{"Waiting Rooms"}, waitingrooms.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, AccountID: z.AccountID, Back: back})
	}}, zones.Page{ID: "logpush", Title: locales.LogDelivery, Icon: lucide.FileOutput, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
		return kit.Needing(named([]Permission{edit("logs")}), logpush.View{Session: s, AccountID: z.AccountID, ZoneID: z.ID, ZoneName: z.Name, Back: back})
	}})
}
