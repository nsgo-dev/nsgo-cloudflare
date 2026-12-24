package console

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/nsgo-dev/nsgo-cloudflare/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
	"github.com/nsgo-dev/nsgo-cloudflare/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/turnstile"
	"github.com/nsgo-dev/nsgo-cloudflare/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/zones"
)

// Services are all this module has, in the sidebar's order. The slice is the caller's to change.
func Services() []Service {
	return []Service{
		{ID: "zones", Section: locales.Domains, Title: locales.Zones, Icon: lucide.Globe, View: func(s *session.Session, a session.Account) core.Node {
			return zones.View{Session: s, AccountID: a.ID, Pages: append(zones.Pages(), zones.Page{ID: "firewall", Title: locales.Firewall, Icon: lucide.ShieldAlert, View: func(s *session.Session, z zones.Zone, back func()) core.Node {
				return firewall.View{Session: s, ZoneID: z.ID, ZoneName: z.Name, Back: back}
			}})}
		}},
		{ID: "workers", Section: locales.Compute, Title: locales.Workers, Icon: lucide.Zap, View: func(s *session.Session, a session.Account) core.Node {
			return workers.View{Session: s, AccountID: a.ID}
		}},
		{ID: "pages", Section: locales.Compute, Title: locales.Pages, Icon: lucide.PanelsTopLeft, View: func(s *session.Session, a session.Account) core.Node {
			return pages.View{Session: s, AccountID: a.ID}
		}},
		{ID: "queues", Section: locales.Compute, Title: locales.Queues, Icon: lucide.ListOrdered, View: func(s *session.Session, a session.Account) core.Node {
			return queues.View{Session: s, AccountID: a.ID}
		}},
		{ID: "r2", Section: locales.Storage, Title: locales.R2, Icon: lucide.Archive, View: func(s *session.Session, a session.Account) core.Node {
			return r2.View{Session: s, AccountID: a.ID}
		}},
		{ID: "d1", Section: locales.Storage, Title: locales.D1, Icon: lucide.Database, View: func(s *session.Session, a session.Account) core.Node {
			return d1.View{Session: s, AccountID: a.ID}
		}},
		{ID: "kv", Section: locales.Storage, Title: locales.Kv, Icon: lucide.KeyRound, View: func(s *session.Session, a session.Account) core.Node {
			return kv.View{Session: s, AccountID: a.ID}
		}},
		{ID: "workersai", Section: locales.Ai, Title: locales.WorkersAI, Icon: lucide.Sparkles, View: func(s *session.Session, a session.Account) core.Node {
			return workersai.View{Session: s, AccountID: a.ID}
		}},
		{ID: "aigateway", Section: locales.Ai, Title: locales.AiGateway, Icon: lucide.Waypoints, View: func(s *session.Session, a session.Account) core.Node {
			return aigateway.View{Session: s, AccountID: a.ID}
		}},
		{ID: "tunnels", Section: locales.Security, Title: locales.Tunnels, Icon: lucide.Cable, View: func(s *session.Session, a session.Account) core.Node {
			return tunnels.View{Session: s, AccountID: a.ID}
		}},
		{ID: "turnstile", Section: locales.Security, Title: locales.Turnstile, Icon: lucide.ShieldCheck, View: func(s *session.Session, a session.Account) core.Node {
			return turnstile.View{Session: s, AccountID: a.ID}
		}},
	}
}
