package console_test

import (
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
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

// alone are the views of an account's services as an app shows one by itself, by the services' IDs.
var alone = map[string]func(s *session.Session, item string, back func()) core.Node{
	"home": func(s *session.Session, _ string, back func()) core.Node {
		return home.View{Session: s, AccountID: cftest.AccountID, Back: back}
	},
	"zones": func(s *session.Session, item string, back func()) core.Node {
		return zones.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"registrar": func(s *session.Session, item string, back func()) core.Node {
		return registrar.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"webanalytics": func(s *session.Session, item string, back func()) core.Node {
		return webanalytics.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"workers": func(s *session.Session, item string, back func()) core.Node {
		return workers.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"durableobjects": func(s *session.Session, item string, back func()) core.Node {
		return durableobjects.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"workflows": func(s *session.Session, item string, back func()) core.Node {
		return workflows.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"containers": func(s *session.Session, item string, back func()) core.Node {
		return containers.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"pages": func(s *session.Session, item string, back func()) core.Node {
		return pages.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"queues": func(s *session.Session, item string, back func()) core.Node {
		return queues.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"k2": func(s *session.Session, item string, back func()) core.Node {
		return k2.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"flagship": func(s *session.Session, item string, back func()) core.Node {
		return flagship.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"browser": func(s *session.Session, item string, back func()) core.Node {
		return browser.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"r2": func(s *session.Session, item string, back func()) core.Node {
		return r2.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"d1": func(s *session.Session, item string, back func()) core.Node {
		return d1.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"kv": func(s *session.Session, item string, back func()) core.Node {
		return kv.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"hyperdrive": func(s *session.Session, item string, back func()) core.Node {
		return hyperdrive.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"vectorize": func(s *session.Session, item string, back func()) core.Node {
		return vectorize.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"analyticsengine": func(s *session.Session, item string, back func()) core.Node {
		return analyticsengine.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"pipelines": func(s *session.Session, item string, back func()) core.Node {
		return pipelines.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"secretsstore": func(s *session.Session, item string, back func()) core.Node {
		return secretsstore.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"workersai": func(s *session.Session, item string, back func()) core.Node {
		return workersai.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"aigateway": func(s *session.Session, item string, back func()) core.Node {
		return aigateway.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"aisearch": func(s *session.Session, item string, back func()) core.Node {
		return aisearch.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"images": func(s *session.Session, item string, back func()) core.Node {
		return images.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"stream": func(s *session.Session, item string, back func()) core.Node {
		return stream.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"realtime": func(s *session.Session, item string, back func()) core.Node {
		return realtime.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"access": func(s *session.Session, item string, back func()) core.Node {
		return access.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"gateway": func(s *session.Session, item string, back func()) core.Node {
		return gateway.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"devices": func(s *session.Session, item string, back func()) core.Node {
		return devices.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"tunnels": func(s *session.Session, item string, back func()) core.Node {
		return tunnels.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"vpc": func(s *session.Session, item string, back func()) core.Node {
		return vpc.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"turnstile": func(s *session.Session, item string, back func()) core.Node {
		return turnstile.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"lists": func(s *session.Session, item string, back func()) core.Node {
		return lists.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"securitycenter": func(s *session.Session, item string, back func()) core.Node {
		return securitycenter.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"urlscanner": func(s *session.Session, item string, back func()) core.Node {
		return urlscanner.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"account": func(s *session.Session, item string, back func()) core.Node {
		return account.View{Session: s, AccountID: cftest.AccountID, Back: back}
	},
	"members": func(s *session.Session, item string, back func()) core.Node {
		return members.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"tokens": func(s *session.Session, item string, back func()) core.Node {
		return tokens.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"audit": func(s *session.Session, item string, back func()) core.Node {
		return audit.View{Session: s, AccountID: cftest.AccountID, Back: back}
	},
	"logpush": func(s *session.Session, item string, back func()) core.Node {
		return logpush.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"notifications": func(s *session.Session, item string, back func()) core.Node {
		return notifications.View{Session: s, AccountID: cftest.AccountID, Item: item, Back: back}
	},
	"billing": func(s *session.Session, item string, back func()) core.Node {
		return billing.View{Session: s, AccountID: cftest.AccountID, Back: back}
	},
}

// ofZone are the views of a website.
var ofZone = map[string]func(s *session.Session, back func()) core.Node{
	"dns": func(s *session.Session, back func()) core.Node {
		return dns.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"email": func(s *session.Session, back func()) core.Node {
		return email.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"rules": func(s *session.Session, back func()) core.Node {
		return rules.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"firewall": func(s *session.Session, back func()) core.Node {
		return firewall.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"website": func(s *session.Session, back func()) core.Node {
		return zones.ZoneView{Session: s, ZoneID: cftest.ZoneID, Back: back}
	},
	"caching": func(s *session.Session, back func()) core.Node {
		return zones.Caching{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"ssl": func(s *session.Session, back func()) core.Node {
		return zones.SSL{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"security": func(s *session.Session, back func()) core.Node {
		return zones.Security{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"speed": func(s *session.Session, back func()) core.Node {
		return zones.Speed{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"health": func(s *session.Session, back func()) core.Node {
		return zones.HealthChecks{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", Back: back}
	},
	"crawlers": func(s *session.Session, back func()) core.Node {
		return zones.Crawlers{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"speedtests": func(s *session.Session, back func()) core.Node {
		return zones.SpeedTests{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"loadbalancing": func(s *session.Session, back func()) core.Node {
		return loadbalancing.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"zaraz": func(s *session.Session, back func()) core.Node {
		return zaraz.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"waitingrooms": func(s *session.Session, back func()) core.Node {
		return waitingrooms.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"logpush": func(s *session.Session, back func()) core.Node {
		return logpush.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
	"customhostnames": func(s *session.Session, back func()) core.Node {
		return customhostnames.View{Session: s, ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID, Back: back}
	},
}

// TestViewsAlone has the first page of every view lead out by its Back, and show no way out without one.
func TestViewsAlone(t *testing.T) {
	headless(t)
	for _, s := range console.Services() {
		if alone[s.ID] == nil {
			t.Errorf("nothing shows %s by itself", s.ID)
		}
	}
	first := map[string]func(*session.Session, func()) core.Node{}
	for id, view := range alone {
		first[id] = func(s *session.Session, back func()) core.Node { return view(s, "", back) }
	}
	for _, views := range []map[string]func(*session.Session, func()) core.Node{first, ofZone} {
		for name, view := range views {
			for _, width := range []core.Points{1000, 360} {
				t.Run(name+"/"+strconv.Itoa(int(width)), func(t *testing.T) {
					t.Parallel()
					show := func(back func()) *nsgotest.App {
						app := nsgotest.Start(t, func(*core.Scope) core.Node { return view(cftest.Demo().Session(), back) }, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
						app.WaitFor("id:refresh", wait)
						app.WaitForGone("id:loading", wait)
						return app
					}
					out := 0
					app := show(func() { out++ })
					if label := app.Find("id:leave").Props.Label; label != "Back" {
						t.Errorf("the way out is called %q", label)
					}
					app.Press("id:leave")
					if out != 1 {
						t.Errorf("it led out %d times", out)
					}
					if show(nil).Exists("id:leave") {
						t.Error("it shows a way out that leads nowhere")
					}
				})
			}
		}
	}
}
