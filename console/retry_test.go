package console_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/services/account"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser"
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/realtime"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// answering returns a session whose every request gets status, and the count of them.
func answering(t *testing.T, status int) (*session.Session, *atomic.Int32) {
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":1,"message":"no"}],"messages":[],"result":null}`)
	}))
	t.Cleanup(server.Close)
	return session.New(session.Credentials{Token: "test"}, session.Config{BaseURL: server.URL}), &asked
}

// TestOnce has no service send a creation again whose answer may have been lost: it would make a second one, or be refused for what the first one made.
func TestOnce(t *testing.T) {
	s, asked := answering(t, http.StatusBadGateway)
	ctx := context.Background()
	for name, create := range map[string]func() error{
		"zone": func() error { _, err := zones.NewClient(s).Create(ctx, "a", "example.com"); return err },
		"certificate": func() error {
			_, _, err := zones.NewClient(s).CreateOriginCertificate(ctx, []string{"example.com"}, zones.KeyECDSA, 90)
			return err
		},
		"health": func() error {
			_, err := zones.NewClient(s).CreateHealthCheck(ctx, "z", zones.HealthCheck{Name: "web", Address: "192.0.2.1", Type: zones.CheckTCP})
			return err
		},
		"speed test": func() error {
			_, err := zones.NewClient(s).TestSpeed(ctx, "z", "example.com", "us-central1")
			return err
		},
		"repeated speed test": func() error {
			_, err := zones.NewClient(s).RepeatSpeedTest(ctx, "z", "example.com", "us-central1", zones.SpeedDaily)
			return err
		},
		"client certificate": func() error {
			_, _, err := zones.NewClient(s).CreateClientCertificate(ctx, "z", "kiosk", zones.KeyECDSA, 90)
			return err
		},
		"monitor": func() error {
			_, err := loadbalancing.NewClient(s).CreateMonitor(ctx, "a", loadbalancing.Monitor{Type: loadbalancing.CheckTCP, Port: 22})
			return err
		},
		"pool": func() error {
			_, err := loadbalancing.NewClient(s).CreatePool(ctx, "a", loadbalancing.Pool{Name: "shop"})
			return err
		},
		"load balancer": func() error {
			_, err := loadbalancing.NewClient(s).CreateBalancer(ctx, "z", loadbalancing.Balancer{Name: "shop.example.com"})
			return err
		},
		"custom hostname": func() error {
			_, err := customhostnames.NewClient(s).Create(ctx, "z", customhostnames.Add{Name: "shop.brand.example", Method: customhostnames.ByHTTP})
			return err
		},
		"activation": func() error { return zones.NewClient(s).CheckActivation(ctx, "z") },
		"record": func() error {
			_, err := dns.NewClient(s).Create(ctx, "z", dns.Record{Type: "A", Name: "www", Content: "192.0.2.1"})
			return err
		},
		"batch": func() error {
			return dns.NewClient(s).Batch(ctx, "z", []string{"r"}, nil)
		},
		"access rule": func() error {
			return firewall.NewClient(s).AddAccess(ctx, "z", firewall.AccessRule{Mode: "block", Target: "ip", Value: "192.0.2.1"})
		},
		"waiting room": func() error {
			_, err := waitingrooms.NewClient(s).Create(ctx, "z", waitingrooms.Room{Name: "launch"})
			return err
		},
		"tunnel": func() error { _, err := tunnels.NewClient(s).Create(ctx, "a", "office"); return err },
		"VPC service": func() error {
			_, err := vpc.NewClient(s).Create(ctx, "a", vpc.Service{Name: "db", Kind: vpc.TCP})
			return err
		},
		"private route": func() error {
			_, err := tunnels.NewClient(s).AddPrivateRoute(ctx, "a", "t", tunnels.PrivateRoute{Network: "10.0.0.0/8"})
			return err
		},
		"private hostname": func() error {
			_, err := tunnels.NewClient(s).AddPrivateRoute(ctx, "a", "t", tunnels.PrivateRoute{Hostname: "nas.example.net"})
			return err
		},
		"virtual network": func() error {
			_, err := tunnels.NewClient(s).AddVirtualNetwork(ctx, "a", tunnels.VirtualNetwork{Name: "branch"})
			return err
		},
		"Logpush job": func() error {
			_, err := logpush.NewClient(s).Create(ctx, logpush.Owner{AccountID: "a"}, "", logpush.WorkersTraces, []string{"Event"}, logpush.Endpoint{URL: "https://logs.example.com"})
			return err
		},
		"widget": func() error {
			_, err := turnstile.NewClient(s).Create(ctx, "a", turnstile.Widget{Name: "form"})
			return err
		},
		"list": func() error {
			_, err := lists.NewClient(s).Create(ctx, "a", lists.List{Name: "blocked", Kind: lists.IPs})
			return err
		},
		"items": func() error {
			return lists.NewClient(s).Add(ctx, "a", "l", lists.IPs, []lists.Item{{Value: "192.0.2.1"}})
		},
		"queue": func() error { _, err := queues.NewClient(s).Create(ctx, "a", "jobs", queues.Settings{}); return err },
		"K2 stream": func() error {
			_, err := k2.NewClient(s).Create(ctx, "a", "orders", k2.Settings{Retention: k2.DefaultRetention, Workers: true})
			return err
		},
		"flag app": func() error { _, err := flagship.NewClient(s).CreateApp(ctx, "a", "shop"); return err },
		"flag": func() error {
			_, err := flagship.NewClient(s).CreateFlag(ctx, "a", "p", flagship.Flag{Key: "f"})
			return err
		},
		"namespace": func() error { _, err := kv.NewClient(s).CreateNamespace(ctx, "a", "cache"); return err },
		"database":  func() error { _, err := d1.NewClient(s).Create(ctx, "a", "shop", d1.Location{}); return err },
		"bucket": func() error {
			_, err := r2.NewClient(s).CreateBucket(ctx, "a", r2.NewBucket{Name: "files"})
			return err
		},
		"destination": func() error {
			return workers.NewClient(s).AddDestination(ctx, "a", "axiom", workers.TelemetryLogs, "https://otel.example.com", nil)
		},
		"dispatch namespace": func() error {
			_, err := workers.NewClient(s).CreateDispatchNamespace(ctx, "a", "shops", false)
			return err
		},
		"mail rule": func() error {
			_, err := email.NewClient(s).CreateRule(ctx, "z", email.Rule{})
			return err
		},
		"mail address": func() error { _, err := email.NewClient(s).AddAddress(ctx, "a", "dana@example.com"); return err },
		"application":  func() error { _, err := access.NewClient(s).CreateApp(ctx, "a", access.App{}); return err },
		"policy":       func() error { _, err := access.NewClient(s).CreatePolicy(ctx, "a", access.Policy{}); return err },
		"group":        func() error { _, err := access.NewClient(s).CreateGroup(ctx, "a", access.Group{}); return err },
		"DNS policy":   func() error { _, err := gateway.NewClient(s).AddPolicy(ctx, "a", gateway.Policy{}); return err },
		"entries":      func() error { return gateway.NewClient(s).AddItems(ctx, "a", "l", nil) },
		"DNS location": func() error { _, err := gateway.NewClient(s).AddLocation(ctx, "a", gateway.Location{}); return err },
		"service token": func() error {
			_, err := access.NewClient(s).CreateToken(ctx, "a", "ci", "8760h")
			return err
		},
		"service token's secret": func() error { _, err := access.NewClient(s).RotateToken(ctx, "a", "t", 0); return err },
		"instance":               func() error { _, err := workflows.NewClient(s).Start(ctx, "a", "w", "", ""); return err },
		"event":                  func() error { return workflows.NewClient(s).SendEvent(ctx, "a", "w", "i", "paid", "{}") },
		"configuration": func() error {
			_, err := hyperdrive.NewClient(s).Create(ctx, "a", hyperdrive.Config{}, hyperdrive.Secrets{})
			return err
		},
		"index": func() error {
			_, err := vectorize.NewClient(s).Create(ctx, "a", vectorize.Index{Name: "docs", Dimensions: 768, Metric: "cosine"})
			return err
		},
		"notification": func() error {
			_, err := notifications.NewClient(s).Create(ctx, "a", notifications.Policy{})
			return err
		},
		"test notification": func() error { return notifications.NewClient(s).Test(ctx, "a", "p") },
		"webhook": func() error {
			_, err := notifications.NewClient(s).AddWebhook(ctx, "a", "ops", "https://example.com", "")
			return err
		},
		"token": func() error { _, _, err := tokens.NewClient(s).Create(ctx, tokens.User, tokens.Token{}); return err },
		"limit": func() error {
			return billing.NewClient(s).CreateLimit(ctx, "a", billing.Limit{Name: "cap", Product: billing.Workers, Amount: billing.Money{Nanos: 5e9}})
		},
		// Sent again it would meet the version it made itself.
		"limit's change": func() error {
			return billing.NewClient(s).UpdateLimit(ctx, "a", billing.Limit{ID: "l", Name: "cap", Product: billing.Workers, Amount: billing.Money{Nanos: 5e9}})
		},
		"budget": func() error { return billing.NewClient(s).CreateBudget(ctx, "a", billing.Budget{Name: "all"}) },
		"roll":   func() error { _, err := tokens.NewClient(s).Roll(ctx, tokens.User, "t"); return err },
		"site": func() error {
			_, err := webanalytics.NewClient(s).Create(ctx, "a", webanalytics.NewSite{Host: "example.com"})
			return err
		},
		"site's rule": func() error {
			_, err := webanalytics.NewClient(s).CreateRule(ctx, "a", "r", webanalytics.Rule{Host: "example.com"})
			return err
		},
		"dynamic route": func() error {
			_, err := aigateway.NewClient(s, "a").CreateRoute(ctx, "g", "night", []byte("[]"))
			return err
		},
		"custom provider": func() error {
			_, err := aigateway.NewClient(s, "a").AddCustomProvider(ctx, "Office", "office", "https://ai.example.net")
			return err
		},
		"search instance": func() error {
			_, err := aisearch.NewClient(s).Create(ctx, "a", aisearch.Instance{Ref: aisearch.Ref{Namespace: "default", ID: "docs"}})
			return err
		},
		"search sync": func() error {
			_, err := aisearch.NewClient(s).Sync(ctx, "a", aisearch.Ref{Namespace: "default", ID: "docs"})
			return err
		},
		"store": func() error { _, err := secretsstore.NewClient(s).CreateStore(ctx, "a", "main"); return err },
		"secret": func() error {
			_, err := secretsstore.NewClient(s).Create(ctx, "a", "s", secretsstore.Secret{Name: "KEY"}, "v")
			return err
		},
		"secret's copy": func() error {
			_, err := secretsstore.NewClient(s).Duplicate(ctx, "a", "s", "k", secretsstore.Secret{Name: "COPY"})
			return err
		},
		"secret's value": func() error { _, err := secretsstore.NewClient(s).Rotate(ctx, "a", "s", "k", "v"); return err },
		"image": func() error {
			_, err := images.NewClient(s).Upload(ctx, "a", images.Upload{Address: "https://example.com/cat.jpg"})
			return err
		},
		"image's change": func() error { _, err := images.NewClient(s).Edit(ctx, "a", "i", images.Change{}); return err },
		"variant":        func() error { return images.NewClient(s).CreateVariant(ctx, "a", images.Variant{ID: "small"}) },
		"scan": func() error {
			_, err := urlscanner.NewClient(s).Scan(ctx, "a", urlscanner.Request{Address: "https://example.com"})
			return err
		},
		"screenshot": func() error {
			_, err := browser.NewClient(s).Run(ctx, "a", browser.Screenshot, browser.Request{Address: "https://example.com"})
			return err
		},
		"crawl": func() error {
			_, err := browser.NewClient(s).StartCrawl(ctx, "a", browser.CrawlRequest{Address: "https://example.com"})
			return err
		},
		"video": func() error {
			_, err := stream.NewClient(s).Upload(ctx, "a", stream.Upload{File: strings.NewReader("x"), Size: 1, Name: "a.mp4"})
			return err
		},
		"fetched video": func() error {
			_, err := stream.NewClient(s).Fetch(ctx, "a", stream.Fetch{Address: "https://example.com/a.mp4"})
			return err
		},
		"live input":       func() error { _, err := stream.NewClient(s).CreateInput(ctx, "a", stream.Input{Name: "i"}); return err },
		"live input's key": func() error { _, err := stream.NewClient(s).RotateKeys(ctx, "a", "i"); return err },
		"SFU app":          func() error { _, err := realtime.NewClient(s).CreateApp(ctx, "a", "x"); return err },
		"TURN key":         func() error { _, err := realtime.NewClient(s).CreateTURNKey(ctx, "a", "x"); return err },
		"captions":         func() error { return stream.NewClient(s).Generate(ctx, "a", "v", "en") },
		"download":         func() error { return stream.NewClient(s).CreateDownload(ctx, "a", "v", stream.SoundOnly) },
	} {
		asked.Store(0)
		if err := create(); err == nil {
			t.Errorf("%s: no error", name)
		}
		if n := asked.Load(); n != 1 {
			t.Errorf("%s: sent %d times", name, n)
		}
	}
}

// TestGone has a deletion that finds nothing succeed: the SDK sends one again whose answer was lost.
func TestGone(t *testing.T) {
	s, _ := answering(t, http.StatusNotFound)
	ctx := context.Background()
	for name, remove := range map[string]func() error{
		"zone":          func() error { return zones.NewClient(s).Delete(ctx, "z") },
		"health":        func() error { return zones.NewClient(s).DeleteHealthCheck(ctx, "z", "h") },
		"certificate":   func() error { return zones.NewClient(s).RevokeOriginCertificate(ctx, "c") },
		"own cert":      func() error { return zones.NewClient(s).DeleteCustomCertificate(ctx, "z", "c") },
		"speed test":    func() error { return zones.NewClient(s).StopSpeedTest(ctx, "z", "example.com", "us-central1") },
		"balancer":      func() error { return loadbalancing.NewClient(s).DeleteBalancer(ctx, "z", "b") },
		"pool":          func() error { return loadbalancing.NewClient(s).DeletePool(ctx, "a", "p") },
		"monitor":       func() error { return loadbalancing.NewClient(s).DeleteMonitor(ctx, "a", "m") },
		"hostname":      func() error { return customhostnames.NewClient(s).Delete(ctx, "z", "h") },
		"fallback":      func() error { return customhostnames.NewClient(s).DeleteFallback(ctx, "z") },
		"record":        func() error { return dns.NewClient(s).Delete(ctx, "z", "r") },
		"access rule":   func() error { return firewall.NewClient(s).DeleteAccess(ctx, "z", "r") },
		"waiting room":  func() error { return waitingrooms.NewClient(s).Delete(ctx, "z", "r") },
		"tunnel":        func() error { return tunnels.NewClient(s).Delete(ctx, "a", "t") },
		"VPC service":   func() error { return vpc.NewClient(s).Delete(ctx, "a", "s") },
		"Logpush job":   func() error { return logpush.NewClient(s).Delete(ctx, logpush.Owner{AccountID: "a"}, 1) },
		"widget":        func() error { return turnstile.NewClient(s).Delete(ctx, "a", "w") },
		"list":          func() error { return lists.NewClient(s).Delete(ctx, "a", "l") },
		"items":         func() error { return lists.NewClient(s).Remove(ctx, "a", "l", []string{"i"}) },
		"queue":         func() error { return queues.NewClient(s).Delete(ctx, "a", "q") },
		"K2 stream":     func() error { return k2.NewClient(s).Delete(ctx, "a", "s") },
		"flag app":      func() error { return flagship.NewClient(s).DeleteApp(ctx, "a", "p") },
		"flag":          func() error { return flagship.NewClient(s).DeleteFlag(ctx, "a", "p", "f") },
		"namespace":     func() error { return kv.NewClient(s).DeleteNamespace(ctx, "a", "n") },
		"key":           func() error { return kv.NewClient(s).Delete(ctx, "a", "n", "k") },
		"database":      func() error { return d1.NewClient(s).Delete(ctx, "a", "d") },
		"project":       func() error { return pages.NewClient(s).DeleteProject(ctx, "a", "p") },
		"worker":        func() error { return workers.NewClient(s).Delete(ctx, "a", "w", false) },
		"preview":       func() error { return workers.NewClient(s).DeletePreview(ctx, "a", "w", "p") },
		"mail rule":     func() error { return email.NewClient(s).DeleteRule(ctx, "z", "r") },
		"mail address":  func() error { return email.NewClient(s).DeleteAddress(ctx, "a", "d") },
		"application":   func() error { return access.NewClient(s).DeleteApp(ctx, "a", "p") },
		"policy":        func() error { return access.NewClient(s).DeletePolicy(ctx, "a", "p") },
		"group":         func() error { return access.NewClient(s).DeleteGroup(ctx, "a", "g") },
		"service token": func() error { return access.NewClient(s).DeleteToken(ctx, "a", "t") },
		"DNS policy":    func() error { return gateway.NewClient(s).DeletePolicy(ctx, "a", "p") },
		"DNS location":  func() error { return gateway.NewClient(s).DeleteLocation(ctx, "a", "l") },
		"device":        func() error { return devices.NewClient(s).DeleteDevice(ctx, "a", "d") },
		"profile":       func() error { return devices.NewClient(s).DeleteProfile(ctx, "a", "p") },
		"workflow":      func() error { return workflows.NewClient(s).Delete(ctx, "a", "w") },
		"configuration": func() error { return hyperdrive.NewClient(s).Delete(ctx, "a", "c") },
		"search":        func() error { return aisearch.NewClient(s).Delete(ctx, "a", aisearch.Ref{Namespace: "n", ID: "i"}) },
		"index":         func() error { return vectorize.NewClient(s).Delete(ctx, "a", "i") },
		"store":         func() error { return secretsstore.NewClient(s).DeleteStore(ctx, "a", "s") },
		"secret":        func() error { return secretsstore.NewClient(s).Delete(ctx, "a", "s", "k") },
		"image":         func() error { return images.NewClient(s).Delete(ctx, "a", "i") },
		"variant":       func() error { return images.NewClient(s).DeleteVariant(ctx, "a", "v") },
		"browser":       func() error { return browser.NewClient(s).CloseSession(ctx, "a", "s") },
		"video":         func() error { return stream.NewClient(s).Delete(ctx, "a", "v") },
		"captions":      func() error { return stream.NewClient(s).DeleteCaptions(ctx, "a", "v", "en") },
		"download":      func() error { return stream.NewClient(s).DeleteDownload(ctx, "a", "v", stream.SoundOnly) },
		"live input":    func() error { return stream.NewClient(s).DeleteInput(ctx, "a", "i") },
		"SFU app":       func() error { return realtime.NewClient(s).DeleteApp(ctx, "a", "i") },
		"TURN key":      func() error { return realtime.NewClient(s).DeleteTURNKey(ctx, "a", "i") },
		"page rule":     func() error { return rules.NewClient(s).DeletePageRule(ctx, "z", "r") },
		"member":        func() error { return members.NewClient(s).Remove(ctx, "a", "m") },
		"membership":    func() error { return account.NewClient(s).Leave(ctx, "m") },
		"notification":  func() error { return notifications.NewClient(s).Delete(ctx, "a", "p") },
		"webhook":       func() error { return notifications.NewClient(s).DeleteWebhook(ctx, "a", "w") },
		"PagerDuty":     func() error { return notifications.NewClient(s).DisconnectPagerDuty(ctx, "a") },
		"limit":         func() error { return billing.NewClient(s).DeleteLimit(ctx, "a", billing.Limit{ID: "l"}) },
		"budget":        func() error { return billing.NewClient(s).DeleteBudget(ctx, "a", "b") },
		"site":          func() error { return webanalytics.NewClient(s).Delete(ctx, "a", "s") },
		"site's rule":   func() error { return webanalytics.NewClient(s).DeleteRule(ctx, "a", "r", "u") },
		"token":         func() error { return tokens.NewClient(s).Delete(ctx, tokens.User, "t") },
		"private route": func() error {
			return tunnels.NewClient(s).DeletePrivateRoute(ctx, "a", tunnels.PrivateRoute{ID: "r", Network: "10.0.0.0/8"})
		},
		"destination":        func() error { return workers.NewClient(s).DeleteDestination(ctx, "a", "axiom") },
		"dispatch namespace": func() error { return workers.NewClient(s).DeleteDispatchNamespace(ctx, "a", "shops") },
		"dispatched script":  func() error { return workers.NewClient(s).DeleteDispatchScript(ctx, "a", "shops", "w") },
		"virtual network":    func() error { return tunnels.NewClient(s).DeleteVirtualNetwork(ctx, "a", "n") },
		"dynamic route":      func() error { return aigateway.NewClient(s, "a").DeleteRoute(ctx, "g", "r") },
		"custom provider":    func() error { return aigateway.NewClient(s, "a").DeleteCustomProvider(ctx, "p") },
	} {
		if err := remove(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
