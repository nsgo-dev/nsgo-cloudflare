package console_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// Long, as several hundred of these run at once.
	wait = 20 * time.Second
	zone = "id:zone-" + cftest.ZoneID
)

// startService starts the view of the service with that ID alone on s, whose requests are sent once.
func startService(t *testing.T, s *faulty.Server, id string) *nsgotest.App {
	t.Helper()
	return startView(t, s.Session(option.WithMaxRetries(0)), id)
}

// startView starts the view of the service with that ID alone.
func startView(t *testing.T, s *session.Session, id string) *nsgotest.App {
	t.Helper()
	for _, service := range console.Services() {
		if service.ID == id {
			return nsgotest.Start(t, func(*core.Scope) core.Node {
				return service.View(s, session.Account{ID: cftest.AccountID, Name: "Acme Labs"})
			}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
		}
	}
	t.Fatalf("no service %q", id)
	return nil
}

// walk presses each selector of steps once it is there and can be pressed, and types what follows an arrow. What starts with below is scrolled to first, what starts with see is only waited for, and what starts with gone is waited for to go.
func walk(app *nsgotest.App, steps ...string) {
	for _, step := range steps {
		if selector, gone := strings.CutPrefix(step, "gone "); gone {
			app.WaitForGone(selector, wait)
			continue
		}
		if seen, ok := strings.CutPrefix(step, "see "); ok {
			app.WaitFor(seen, wait)
			continue
		}
		step, below := strings.CutPrefix(step, "below ")
		selector, text, typing := strings.Cut(step, " <- ")
		app.WaitFor(selector, wait)
		if typing {
			app.Type(selector, text)
			continue
		}
		app.WaitUntil(wait, func() bool { return len(app.Query(selector)) == 1 && app.Enabled(selector) })
		if below {
			app.ScrollIntoView(selector)
		}
		app.Press(selector)
	}
}

// headless leaves a test of every page's requests, names or links to the runs without a window: what a page makes of an answer is the same on every platform, and a window for each of a hundred cases takes longer than a run may.
func headless(t *testing.T) {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("covered without a window")
	}
}

// TestLostCreation makes a thing whose answer is lost: the form says that something went wrong and keeps what was typed, and once it is given up the list has the thing, or the user would make another.
func TestLostCreation(t *testing.T) {
	headless(t)
	for _, c := range []struct {
		service, name string
		steps         []string
		submit, field string
		leave         []string
		made          string
	}{
		{"zones", "website", []string{"id:add", "id:zone-name <- fresh.example"}, "id:zone-form-submit", "id:zone-name", []string{"id:zone-form-cancel"}, "text:fresh.example"},
		{"zones", "DNS record", []string{zone, "id:page-dns", "id:add", "id:record-name <- api", "id:record-content <- 192.0.2.77"}, "id:record-form-submit", "id:record-content", []string{"id:record-form-cancel"}, "text:192.0.2.77"},
		{"zones", "health check", []string{zone, "id:page-health", "id:add", "id:check-name <- spare-origin", "id:check-address <- 192.0.2.5"}, "id:check-form-submit", "id:check-name", []string{"id:check-form-cancel", "id:confirm-action"}, "text:spare-origin"},
		{"zones", "speed test", []string{zone, "id:page-speedtests", "id:add", "id:speed-address <- example.com/pricing"}, "id:speed-form-submit", "id:speed-address", []string{"id:speed-form-cancel"}, "text:example.com/pricing"},
		{"zones", "monitor", []string{zone, "id:page-loadbalancing", "id:tab-monitors", "id:add", "id:monitor-note <- Shop answers"}, "id:monitor-form-submit", "id:monitor-note", []string{"id:monitor-form-cancel", "id:confirm-action"}, "text:Shop answers"},
		{"zones", "pool", []string{zone, "id:page-loadbalancing", "id:tab-pools", "id:add", "id:pool-name <- shop", "id:server-address <- 192.0.2.80"}, "id:pool-form-submit", "id:pool-name", []string{"id:pool-form-cancel", "id:confirm-action"}, "text:shop"},
		{"zones", "custom hostname", []string{zone, "id:page-customhostnames", "id:add", "id:hostname-name <- shop.brand.example"}, "id:hostname-form-submit", "id:hostname-name", []string{"id:hostname-form-cancel", "id:confirm-action"}, "text:shop.brand.example"},
		{"zones", "client certificate", []string{zone, "id:page-ssl", "below id:create-client", "id:client-name <- kiosk"}, "id:client-form-submit", "id:client-name", []string{"id:client-form-cancel"}, "text:kiosk"},
		{"zones", "email address", []string{zone, "id:page-email", "id:tab-destinations", "id:add", "id:address-email <- ops@example.net"}, "id:address-form-submit", "id:address-email", []string{"id:address-form-cancel"}, "text:ops@example.net"},
		{"zones", "firewall rule", []string{zone, "id:page-firewall", "id:add", "id:form-name <- Old browsers", "id:expression <- ssl"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action"}, "text:Old browsers"},
		{"zones", "managed rule exception", []string{zone, "id:page-firewall", "text:Managed rules", "id:add", "id:form-name <- Partner", "id:expression <- ssl", "id:except-what", "role:option >> text:All managed rules"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action"}, "text:Partner"},
		{"zones", "IP access rule", []string{zone, "id:page-firewall", "text:IP access", "id:add", "id:access-value <- 192.0.2.0/24"}, "id:access-form-submit", "id:access-value", []string{"id:access-form-cancel"}, "text:192.0.2.0/24"},
		{"zones", "waiting room", []string{zone, "id:page-waitingrooms", "id:add", "id:room-name <- launch"}, "id:room-form-submit", "id:room-name", []string{"id:room-form-cancel", "id:confirm-action"}, "text:launch"},
		{"zones", "redirect", []string{zone, "id:page-rules", "id:add", "id:form-name <- First", "id:expression <- ssl", "id:form-target <- https://example.com/new"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action"}, "text:First"},
		{"zones", "snippet", []string{zone, "id:page-rules", "id:tab-snippets", "id:add", "id:snippet-name <- hello"}, "id:form-save", "id:snippet-name", []string{"label:Back", "id:confirm-action"}, "text:hello"},
		{"zones", "Cloud Connector rule", []string{zone, "id:page-rules", "id:tab-connector", "id:add", "id:connector-name <- Videos", "id:connector-expression <- ssl", "id:connector-host <- videos.example.com"}, "id:connector-form-submit", "id:connector-name", []string{"id:connector-form-cancel", "id:confirm-action"}, "text:Videos"},
		{"pages", "project", []string{"id:create", "id:create-name <- acme-help"}, "id:create-form-submit", "id:create-name", []string{"id:create-form-cancel"}, "id:project-acme-help"},
		{"webanalytics", "site", []string{"id:add", "id:elsewhere", "id:site-host <- www.example.net"}, "id:site-form-submit", "id:site-host", []string{"id:site-form-cancel"}, "text:www.example.net"},
		{"webanalytics", "rule", []string{"text:example.com", "below id:add-rule", "id:rule-host <- .fresh"}, "id:rule-form-submit", "id:rule-host", []string{"id:rule-form-cancel"}, "text:example.com.fresh"},
		{"pages", "domain", []string{"id:project-acme-docs", "text:Domains", "id:add-domain", "id:domain-name <- help.example.com"}, "id:domain-form-submit", "id:domain-name", []string{"id:domain-form-cancel"}, "text:help.example.com"},
		{"pages", "variable", []string{"id:project-acme-docs", "text:Variables", "id:add-variable", "id:variable-name <- GO_VERSION", "id:variable-value <- 1.27"}, "id:variable-form-submit", "id:variable-value", []string{"id:variable-form-cancel"}, "text:GO_VERSION"},
		{"pages", "binding", []string{"id:project-acme-docs", "text:Functions", "id:add-binding", "id:binding-kind", "id:kind-analytics_engine_datasets", "id:binding-name <- EVENTS", "id:binding-target <- docs_events"}, "id:binding-form-submit", "id:binding-target", []string{"id:binding-form-cancel"}, "text:EVENTS"},
		{"workers", "binding", []string{"id:script-acme-api", "id:add-binding", "id:binding-name <- API_HOST", "id:binding-text <- api.example.com"}, "id:binding-form-submit", "id:binding-text", []string{"id:binding-form-cancel"}, "id:binding-API_HOST"},
		{"workers", "destination", []string{"id:more", "id:destinations", "id:add-destination", "id:destination-name <- axiom-logs", "id:destination-url <- https://otel.example.com/v1/logs"}, "id:destination-form-submit", "id:destination-name", []string{"id:destination-form-cancel"}, "id:destination-axiom-logs"},
		{"workers", "dispatch namespace", []string{"id:more", "id:dispatch-namespaces", "id:add-namespace", "id:namespace-name <- shops"}, "id:namespace-form-submit", "id:namespace-name", []string{"id:namespace-form-cancel"}, "id:namespace-shops"},
		{"queues", "queue", []string{"id:create", "id:queue-name <- jobs"}, "id:queue-form-submit", "id:queue-name", []string{"id:queue-form-cancel"}, "text:jobs"},
		{"k2", "stream", []string{"id:add", "id:stream-name <- clicks"}, "id:stream-form-submit", "id:stream-name", []string{"id:stream-form-cancel", "id:confirm-action"}, "text:clicks"},
		{"flagship", "app", []string{"id:add", "id:app-name <- tools"}, "id:app-form-submit", "id:app-name", []string{"id:app-form-cancel"}, "text:tools"},
		{"flagship", "flag", []string{"id:app-" + cftest.FlagshipAppID, "id:add-flag", "id:flag-key <- dark-mode"}, "id:flag-form-submit", "id:flag-key", []string{"id:flag-form-cancel", "id:confirm-action"}, "text:dark-mode"},
		{"r2", "domain", []string{"id:bucket-acme-assets", "id:settings", "id:add-domain", "id:domain-name <- files.example.com"}, "id:domain-form-submit", "id:domain-name", []string{"id:domain-form-cancel"}, "text:files.example.com"},
		{"r2", "access key", []string{"id:more", "id:access-keys", "id:add-key", "id:key-name <- Night shift", "id:key-all", "id:key-all-on"}, "id:key-form-submit", "id:key-name", []string{"id:key-form-cancel"}, "text:Night shift"},
		{"aigateway", "gateway", []string{"id:add", "id:gateway-name <- checkout"}, "id:gateway-form-submit", "id:gateway-name", []string{"id:gateway-form-cancel"}, "id:gateway-checkout"},
		{"aigateway", "dynamic route", []string{"id:gateway-production", "id:tab-routes", "id:add-route", "id:route-name <- night", "id:provider-1", "role:option >> text:/^OpenAI$/", "id:name-1 <- gpt-5-mini"}, "id:route-save", "id:route-name", []string{"label:Back", "id:confirm-action"}, "id:route-night"},
		{"aigateway", "custom provider", []string{"id:more", "id:custom-providers", "id:add-provider", "id:provider-name <- Office", "id:provider-slug <- office", "id:provider-address <- https://ai.example.net"}, "id:provider-form-submit", "id:provider-name", []string{"id:provider-form-cancel"}, "id:custom-office"},
		{"tunnels", "tunnel", []string{"id:add", "id:create-name <- warehouse"}, "id:create-form-submit", "id:create-name", []string{"id:create-form-cancel"}, "text:warehouse"},
		{"tunnels", "hostname", []string{"text:office-gateway", "id:add-hostname", "id:host-name <- shop.example.test", "id:host-address <- localhost:9443"}, "id:host-form-submit", "id:host-name", []string{"id:host-form-cancel"}, "id:hostname-shop.example.test"},
		{"tunnels", "private route", []string{"text:office-gateway", "id:tab-private", "id:add-route", "id:route-network <- 10.99.0.0/16"}, "id:route-form-submit", "id:route-network", []string{"id:route-form-cancel"}, "text:10.99.0.0/16"},
		{"tunnels", "virtual network", []string{"id:virtual-networks", "id:add-virtual", "id:virtual-name <- branch"}, "id:virtual-form-submit", "id:virtual-name", []string{"id:virtual-form-cancel"}, "text:branch"},
		{"vpc", "service", []string{"id:add", "id:service-name <- reports", "id:service-tunnel", "text:home-lab", "id:service-host <- reports.internal"}, "id:service-form-submit", "id:service-name", []string{"id:service-form-cancel", "id:confirm-action"}, "text:/^reports$/"},
		{"turnstile", "widget", []string{"id:add", "id:widget-name <- Comments", "id:widget-domains <- example.com,"}, "id:widget-form-submit", "id:widget-name", []string{"id:widget-form-cancel"}, "text:Comments"},
		{"lists", "list", []string{"id:add", "id:list-name <- blocked_ips"}, "id:list-form-submit", "id:list-name", []string{"id:list-form-cancel"}, "text:blocked_ips"},
		{"lists", "bulk redirect", []string{"id:tab-rules", "id:add-rule", "id:rule-name <- Spring"}, "id:rule-form-submit", "id:rule-name", []string{"id:rule-form-cancel"}, "text:Spring"},
		{"hyperdrive", "configuration", []string{"id:add", "id:form-name <- acme-new", "id:form-url <- mysql://worker:pw@new.db.example.com:3307/app"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action"}, "text:acme-new"},
		{"pipelines", "stream", []string{"id:tab-streams", "id:add", "id:stream-name <- orders"}, "id:stream-form-submit", "id:stream-name", []string{"id:stream-form-cancel"}, "id:stream-orders"},
		{"members", "invitation", []string{"id:invite", "id:form-email <- ana@example.net", "label:/^Billing/"}, "id:form-save", "id:form-email", []string{"label:Back", "id:confirm-action"}, "text:ana@example.net"},
		{"secretsstore", "secret", []string{"id:add", "id:secret-name <- MAIL_API_KEY", "id:secret-value <- s3cret"}, "id:secret-form-submit", "id:secret-name", []string{"id:secret-form-cancel"}, "text:MAIL_API_KEY"},
		{"images", "image", []string{"id:add", "id:from-address", "id:upload-address <- https://example.com/cat.jpg"}, "id:upload-form-submit", "id:upload-address", []string{"id:upload-form-cancel"}, "label:/^cat.jpg/"},
		{"images", "variant", []string{"id:tab-variants", "id:add", "id:variant-name <- square"}, "id:variant-form-submit", "id:variant-name", []string{"id:variant-form-cancel"}, "id:variant-square"},
		{"stream", "video", []string{"id:add", "id:from-address", "id:upload-address <- https://example.com/cat.mp4"}, "id:upload-form-submit", "id:upload-address", []string{"id:upload-form-cancel"}, "id:video >> label:/^cat.mp4/"},
		{"realtime", "SFU app", []string{"id:add", "id:item-name <- acme-events"}, "id:name-form-submit", "id:item-name", []string{"id:name-form-cancel"}, "text:acme-events"},
		{"aisearch", "instance", []string{"id:create", "id:instance-name <- acme-help", "id:source-website", "id:website <- example.com"}, "id:instance-form-submit", "id:instance-name", []string{"id:instance-form-cancel"}, "text:acme-help"},
		{"tokens", "token", []string{"id:add", "id:form-name <- Night shift", "id:choose", "label:D1 Read", "id:permissions-done"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action"}, "text:Night shift"},
		{"access", "bookmark", []string{"id:add", "id:app-type", "id:type-bookmark", "id:app-name <- Status page", "id:app-address <- https://status.example.com"}, "id:form-save", "id:app-name", []string{"label:Back", "id:confirm-action"}, "text:Status page"},
		{"access", "policy", []string{"id:tab-policies", "id:add", "id:policy-name <- Partners", "id:include-add", "id:include-values <- lee@example.net,"}, "id:form-save", "id:policy-name", []string{"label:Back", "id:confirm-action"}, "text:Partners"},
		{"notifications", "notification", []string{"id:add", "text:Universal SSL Alert", "id:form-name <- After hours", "id:form-emails <- lee@example.net,"}, "id:form-save", "id:form-name", []string{"label:Back", "id:confirm-action", "id:types >> label:Back"}, "text:After hours"},
		{"logpush", "job", []string{"id:add", "id:job-bucket <- acme-logs", "id:job-key <- demo-key", "id:job-secret <- demo-secret", "id:job-name <- nightly"}, "id:job-form-submit", "id:job-bucket", []string{"id:job-form-cancel", "id:confirm-action"}, "text:nightly"},
		{"notifications", "webhook", []string{"id:tab-webhooks", "id:add", "id:webhook-name <- Relay", "id:webhook-address <- https://pager.example.com/x"}, "id:webhook-form-submit", "id:webhook-name", []string{"id:webhook-form-cancel"}, "text:Relay"},
		{"billing", "limit", []string{"id:tab-limits", "id:add-limit", "id:limit-name <- Night cap", "id:limit-amount <- 40", "id:limit-notify", "id:limit-email <- ops@example.com"}, "id:limit-form-submit", "id:limit-amount", []string{"id:limit-form-cancel"}, "text:Night cap"},
		{"billing", "budget alert", []string{"id:tab-limits", "id:add-budget", "id:limit-name <- Hard stop", "id:limit-amount <- 75.50", "id:budget-emails <- ops@example.com,"}, "id:budget-form-submit", "id:limit-amount", []string{"id:budget-form-cancel"}, "text:Hard stop"},
		{"gateway", "policy", []string{"id:add", "id:policy-name <- No games", "id:condition-add", "id:condition-values <- games.example.com"}, "id:form-save", "id:policy-name", []string{"label:Back", "id:confirm-action"}, "text:No games"},
		{"gateway", "list", []string{"id:tab-lists", "id:add", "id:list-name <- Printers"}, "id:list-form-submit", "id:list-name", []string{"id:list-form-cancel", "id:confirm-action"}, "text:Printers"},
		{"devices", "profile", []string{"id:tab-profiles", "id:add", "id:profile-name <- Interns", `id:profile-match-field <- os.name == "mac"`}, "id:profile-form-submit", "id:profile-name", []string{"id:profile-form-cancel", "id:confirm-action"}, "text:Interns"},
		{"kv", "key", []string{"text:feature-flags", "id:add-key", "id:entry-name <- alpha", "label:Value <- 1"}, "id:save", "id:entry-name", []string{"label:Back", "id:confirm-action"}, "id:key >> text:alpha"},
		{"r2", "lifecycle rule", []string{"id:bucket-acme-assets", "id:settings", "below id:edit-lifecycle", "id:add-rule"}, "id:save-rules", "id:rules-json", []string{"label:Back", "id:confirm-action"}, "text:New rule"},
		{"r2", "lock rule", []string{"id:bucket-acme-assets", "id:settings", "below id:add-lock", "id:lock-name <- Invoices"}, "id:lock-form-submit", "id:lock-name", []string{"id:lock-form-cancel"}, "text:Invoices"},
		{"r2", "folder", []string{"id:bucket-acme-assets", "id:more", "id:new-folder", "id:folder-name <- press"}, "id:folder-form-submit", "id:folder-name", []string{"id:folder-form-cancel"}, "id:object-press/"},
	} {
		t.Run(c.service+" "+c.name, func(t *testing.T) {
			s := faulty.New(cftest.Demo())
			app := startService(t, s, c.service)
			walk(app, c.steps...)
			typed := app.Find(c.field).Text
			lost := s.Fail(faulty.Writes, faulty.Lost)
			walk(app, c.submit)
			app.WaitUntil(wait, func() bool { return app.Exists("text:/It may have been done all the same/") && app.Enabled(c.submit) })
			if now := app.Find(c.field).Text; now != typed || lost.Hits() != 1 {
				t.Errorf("after %d requests the form has %q for %q", lost.Hits(), now, typed)
			}
			walk(app, c.leave...)
			app.WaitForGone(c.submit, wait)
			app.WaitFor(c.made, wait)
		})
	}
}

// TestLostImport imports a zone file whose answer is lost: the list has its records, or the user would import it again.
func TestLostImport(t *testing.T) {
	file := filepath.Join(t.TempDir(), "zone.txt")
	if err := os.WriteFile(file, []byte("last.example.com.\t1\tIN\tA\t192.0.2.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := faulty.New(cftest.Demo())
	app := startService(t, s, "zones")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "zone.txt", Path: file}} }
	walk(app, zone, "id:page-dns")
	app.WaitFor("text:staging", wait)
	s.FailNext(faulty.Writes, faulty.Lost)
	walk(app, "label:More", "id:import", "id:import-form-submit")
	app.WaitFor("text:/It may have been done all the same/", wait)
	walk(app, "id:import-form-cancel")
	app.WaitFor("text:192.0.2.99", wait)
}

// TestLostMigration starts a migration whose answer is lost: the list has it, or the user would start another.
func TestLostMigration(t *testing.T) {
	headless(t)
	s := faulty.New(cftest.Demo())
	app := startService(t, s, "r2")
	walk(app, "id:more", "id:migrations", "id:add-migration", "id:from-bucket <- acme-raw", "id:from-key-id <- AKIAEXAMPLE", "id:from-secret <- s3cret", "id:target-bucket", "id:target-bucket-acme-assets",
		"id:target-key-id <- "+strings.Repeat("0a", 16), "id:target-secret <- "+strings.Repeat("0b", 32))
	s.FailNext(faulty.At(http.MethodPost, "/slurper/jobs"), faulty.Lost)
	walk(app, "id:migration-form-submit")
	app.WaitFor("text:/It may have been done all the same/", wait)
	walk(app, "id:migration-form-cancel", "id:confirm-action")
	app.WaitFor("text:acme-raw", wait)
}

// TestHostnameAgain saves a hostname again after the answer was lost, which leaves it once.
func TestHostnameAgain(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := startService(t, s, "tunnels")
	walk(app, "text:office-gateway", "id:add-hostname", "id:host-name <- shop.example.test", "id:host-address <- localhost:9443")
	s.FailNext(faulty.At(http.MethodPut, "/configurations"), faulty.Lost)
	walk(app, "id:host-form-submit")
	app.WaitFor("id:host-form-error", wait)
	walk(app, "id:host-form-submit")
	app.WaitForGone("id:host-form", wait)
	c := tunnels.NewClient(s.Session())
	list, err := c.List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(t tunnels.Tunnel) bool { return t.Name == "office-gateway" })
	if err != nil || i < 0 {
		t.Fatalf("no tunnel: %v, %v", list, err)
	}
	config, err := c.Config(t.Context(), cftest.AccountID, list[i].ID)
	n := 0
	for _, h := range config.Hosts {
		if h.Hostname == "shop.example.test" {
			n++
		}
	}
	if err != nil || n != 1 {
		t.Errorf("the hostname is there %d times, %v", n, err)
	}
}

// places are what the services show, first pages and inner ones: before leads to the page that opens it, open is what to press there, none for a service's first, and has is something on it.
var places = []struct {
	service, name string
	before        []string
	open, has     string
}{
	{"home", "summary", nil, "", "id:pages-acme-storefront"},
	{"zones", "list", nil, "", "id:zone-" + cftest.ZoneID},
	{"zones", "website", nil, "id:zone-" + cftest.ZoneID, "id:pause"},
	{"zones", "plans", []string{zone}, "below id:plan", "id:plan-business"},
	{"zones", "dns", []string{zone}, "id:page-dns", "id:type-filter"},
	{"zones", "dnssec", []string{zone, "id:page-dns", "label:More"}, "id:open-dnssec", "id:dnssec-switch"},
	{"zones", "dns queries", []string{zone, "id:page-dns", "label:More"}, "id:open-queries", "id:rank-1"},
	{"zones", "dns settings", []string{zone, "id:page-dns", "label:More"}, "id:open-settings", "id:multi-provider"},
	{"zones", "email", []string{zone}, "id:page-email", "id:tab-rules"},
	{"zones", "email addresses", []string{zone, "id:page-email"}, "id:tab-destinations", "text:maya@acme.example"},
	{"zones", "email settings", []string{zone, "id:page-email"}, "id:tab-settings", "id:routing"},
	{"zones", "caching", []string{zone}, "id:page-caching", "id:purge-custom"},
	{"zones", "ssl", []string{zone}, "id:page-ssl", "id:tls_1_3"},
	{"zones", "security", []string{zone}, "id:page-security", "id:browser_check"},
	{"zones", "speed", []string{zone}, "id:page-speed", "id:rocket_loader"},
	{"zones", "speed tests", []string{zone}, "id:page-speedtests", "text:docs.example.com/start"},
	{"zones", "speed test", []string{zone, "id:page-speedtests"}, "text:docs.example.com/start", "id:mobile-score"},
	{"zones", "health checks", []string{zone}, "id:page-health", "text:api-origin"},
	{"zones", "crawlers", []string{zone}, "id:page-crawlers", "id:share-GPTBot"},
	{"zones", "crawler referrals", []string{zone, "id:page-crawlers"}, "id:by-referral", "id:share-OpenAI"},
	{"zones", "rules", []string{zone}, "id:page-rules", "id:tab-managed"},
	{"zones", "managed transforms", []string{zone, "id:page-rules"}, "id:tab-managed", "id:switch-add_security_headers"},
	{"zones", "request trace", []string{zone, "id:page-rules", "id:more"}, "id:trace-request", "id:trace-run"},
	{"zones", "error pages", []string{zone, "id:page-rules"}, "id:tab-errorpages", "id:error-page-500_errors"},
	{"zones", "snippets", []string{zone, "id:page-rules"}, "id:tab-snippets", "text:security_headers"},
	{"zones", "snippet", []string{zone, "id:page-rules", "id:tab-snippets"}, "text:security_headers", "id:snippet-code"},
	{"zones", "Cloud Connector rules", []string{zone, "id:page-rules"}, "id:tab-connector", "text:Product photos"},
	{"zones", "page rules", []string{zone, "id:page-rules"}, "id:tab-pagerules", "text:http://example.com/blog/*"},
	{"zones", "waiting rooms", []string{zone}, "id:page-waitingrooms", "text:spring_sale"},
	{"zones", "firewall", []string{zone}, "id:page-firewall", "text:Uptime checks"},
	{"zones", "rate limits", []string{zone, "id:page-firewall"}, "text:Rate limits", "text:Sign-in attempts"},
	{"zones", "IP access", []string{zone, "id:page-firewall"}, "text:IP access", "text:203.0.113.0/24"},
	{"zones", "client-side scripts", []string{zone, "id:page-firewall", "id:more"}, "id:open-client-scripts", "text:https://cdn.example.net/checkout.js"},
	{"zones", "security.txt", []string{zone, "id:page-firewall", "id:more"}, "id:open-security-txt", "text:mailto:security@example.com"},
	{"zones", "events", []string{zone, "id:page-firewall"}, "text:Events", "id:event"},
	{"zones", "managed rules", []string{zone, "id:page-firewall"}, "text:Managed rules", "text:Cloudflare OWASP Core Ruleset"},
	{"zones", "managed ruleset", []string{zone, "id:page-firewall", "text:Managed rules"}, "text:Cloudflare Managed Ruleset", "text:/October CMS/"},
	{"zones", "managed exception", []string{zone, "id:page-firewall", "text:Managed rules"}, "text:Payment provider's callbacks", "id:excepted"},
	{"zones", "top events", []string{zone, "id:page-firewall", "text:Events"}, "id:by-ip", "id:top-198.51.100.23"},
	{"zones", "load balancers", []string{zone}, "id:page-loadbalancing", "text:www.example.com"},
	{"zones", "load balancer", []string{zone, "id:page-loadbalancing"}, "text:www.example.com", "id:balancer-pools"},
	{"zones", "pools", []string{zone, "id:page-loadbalancing"}, "id:tab-pools", "text:us-east"},
	{"zones", "monitors", []string{zone, "id:page-loadbalancing"}, "id:tab-monitors", "text:Website answers"},
	{"zones", "custom hostnames", []string{zone}, "id:page-customhostnames", "text:shop.harborbooks.example"},
	{"zones", "custom hostname", []string{zone, "id:page-customhostnames"}, "text:store.northwind-tea.example", "id:certificate-records"},
	{"zones", "tools", []string{zone}, "id:page-zaraz", "text:Google Analytics 4"},
	{"zones", "history of tools", []string{zone, "id:page-zaraz", "id:zaraz >> id:more"}, "id:history", "text:Segment visitors"},
	{"zones", "logpush", []string{zone}, "id:page-logpush", "id:job-enabled"},
	{"registrar", "list", nil, "", "text:example.net"},
	{"registrar", "domain", nil, "text:example.net", "id:expires"},
	{"registrar", "search", []string{"id:find", "id:find-query <- acme"}, "id:find-submit", "id:offer"},
	{"registrar", "offer", []string{"id:find", "id:find-query <- acme-shop.com", "id:find-submit"}, "id:offer-acme-shop.com", "id:price"},
	{"webanalytics", "list", nil, "", "text:docs.acme.example"},
	{"webanalytics", "site", nil, "text:example.com", "id:rules"},
	{"workers", "list", nil, "", "id:script-acme-api"},
	{"workers", "overview", nil, "id:script-acme-api", "id:tab-overview"},
	{"workers", "deployments", []string{"id:script-acme-api"}, "id:tab-deployments", "id:show-versions"},
	{"workers", "versions", []string{"id:script-acme-api", "id:tab-deployments"}, "id:show-versions", "text:v29"},
	{"workers", "version", []string{"id:script-acme-api", "id:tab-deployments", "id:show-versions"}, "text:v30", "id:version-info"},
	{"workers", "triggers", []string{"id:script-acme-api"}, "id:tab-triggers", "id:add-cron"},
	{"workers", "secrets", []string{"id:script-acme-api"}, "id:tab-secrets", "id:add-secret"},
	{"workers", "code", []string{"id:script-acme-api"}, "id:tab-code", "id:module"},
	{"workers", "previews", []string{"id:script-acme-api", "id:more"}, "id:previews", "text:fix/burst-limit"},
	{"workers", "preview", []string{"id:script-acme-api", "id:more", "id:previews"}, "text:fix/burst-limit", "id:preview-deployment-2"},
	{"workers", "destinations", []string{"id:more"}, "id:destinations", "id:destination-grafana-logs"},
	{"workers", "dispatch namespaces", []string{"id:more"}, "id:dispatch-namespaces", "id:namespace-customers"},
	{"workers", "dispatched", []string{"id:more", "id:dispatch-namespaces"}, "id:namespace-customers", "id:dispatched-lee-bakery"},
	{"durableobjects", "list", nil, "", "id:namespace-" + cftest.DurableObjectsID},
	{"durableobjects", "namespace", nil, "id:namespace-" + cftest.DurableObjectsID, "id:namespace-page"},
	{"durableobjects", "objects", []string{"id:namespace-" + cftest.DurableObjectsID}, "id:tab-objects", "id:with-data"},
	{"durableobjects", "object", []string{"id:namespace-" + cftest.DurableObjectsID, "id:open-object", "id:object-name <- lobby"}, "id:object-form-submit", "id:object-page"},
	{"workflows", "list", nil, "", "id:workflow-order-fulfilment"},
	{"workflows", "workflow", nil, "id:workflow-order-fulfilment", "id:tab-instances"},
	{"workflows", "instance", []string{"id:workflow-order-fulfilment"}, "id:instance-order-A-20398", "id:tab-steps"},
	{"containers", "list", nil, "", "id:app-" + cftest.ContainerID},
	{"containers", "application", nil, "id:app-" + cftest.ContainerID, "text:Instance limit"},
	{"containers", "instances", []string{"id:app-" + cftest.ContainerID}, "id:tab-instances", "text:render-a"},
	{"containers", "versions", []string{"id:app-" + cftest.ContainerID}, "id:tab-versions", "text:renderer:v11"},
	{"containers", "rollouts", []string{"id:app-" + cftest.ContainerID}, "id:tab-rollouts", "text:11 to 12"},
	{"pages", "list", nil, "", "id:project-acme-docs"},
	{"pages", "project", nil, "id:project-acme-docs", "id:deploy"},
	{"pages", "deployment", []string{"id:project-acme-docs"}, "id:deployment >> role:button >> nth=0", "id:deployment-page"},
	{"pages", "domains", []string{"id:project-acme-docs"}, "text:Domains", "id:add-domain"},
	{"pages", "variables", []string{"id:project-acme-docs"}, "text:Variables", "id:add-variable"},
	{"pages", "functions", []string{"id:project-acme-docs"}, "text:Functions", "id:add-binding"},
	{"pages", "settings", []string{"id:project-acme-docs"}, "text:Settings", "id:command"},
	{"queues", "list", nil, "", "text:newsletter"},
	{"queues", "queue", nil, "text:orders-failed", "id:browse"},
	{"queues", "messages", []string{"text:orders-failed"}, "id:browse", "id:message"},
	{"k2", "streams", nil, "", "text:page_views"},
	{"k2", "stream", nil, "text:orders", "id:subscription >> nth=0"},
	{"flagship", "apps", nil, "", "text:storefront"},
	{"flagship", "flags", nil, "text:storefront", "text:new-checkout"},
	{"flagship", "flag", []string{"text:storefront"}, "text:new-checkout", "id:rule >> nth=0"},
	{"flagship", "history", []string{"text:storefront", "text:new-checkout"}, "id:tab-history", "id:change-0"},
	{"browser", "sessions", nil, "", "text:Browser crashed"},
	{"r2", "list", nil, "", "id:bucket-acme-assets"},
	{"r2", "bucket", nil, "id:bucket-acme-assets", "id:object-images/"},
	{"r2", "folder", []string{"id:bucket-acme-assets"}, "id:object-images/", "id:object-images/products/"},
	{"r2", "object", []string{"id:bucket-acme-assets"}, "id:object-robots.txt", "id:object-download"},
	{"r2", "settings", []string{"id:bucket-acme-assets"}, "id:settings", "id:edit-lifecycle"},
	{"r2", "catalog", []string{"id:bucket-acme-lakehouse", "id:settings", "below id:catalog-tables"}, "id:entry-sales/", "id:entry-orders"},
	{"r2", "migrations", []string{"id:more"}, "id:migrations", "text:acme-exports"},
	{"r2", "migration", []string{"id:more", "id:migrations"}, "text:acme-exports", "id:progress-bar"},
	{"r2", "metrics", []string{"id:bucket-acme-assets"}, "id:tab-metrics", "id:chart"},
	{"r2", "access keys", []string{"id:more"}, "id:access-keys", "text:Contract archive"},
	{"d1", "list", nil, "", "text:acme-prod"},
	{"d1", "database", nil, "text:acme-prod", "id:table-users"},
	{"d1", "table", []string{"text:acme-prod"}, "id:table-users", "id:grid"},
	{"d1", "settings", []string{"text:acme-prod"}, "id:tab-settings", "id:export"},
	{"kv", "list", nil, "", "text:feature-flags"},
	{"kv", "namespace", nil, "text:feature-flags", "id:key >> text:banner"},
	{"kv", "entry", []string{"text:feature-flags"}, "id:key >> text:banner", "id:save"},
	{"hyperdrive", "list", nil, "", "text:acme-billing"},
	{"hyperdrive", "config", nil, "text:acme-billing", "id:edit"},
	{"hyperdrive", "form", []string{"text:acme-billing"}, "id:edit", "id:form-save"},
	{"vectorize", "list", nil, "", "id:index >> text:product-images"},
	{"vectorize", "index", nil, "id:index >> text:product-images", "id:tab-vectors"},
	{"vectorize", "vectors", []string{"id:index >> text:product-images"}, "id:tab-vectors", "id:vector"},
	{"vectorize", "vector", []string{"id:index >> text:product-images", "id:tab-vectors"}, "id:vector >> role:button >> nth=0", "id:find-similar"},
	{"analyticsengine", "list", nil, "", "text:api_events"},
	{"pipelines", "list", nil, "", "id:pipeline-clicks_to_lakehouse"},
	{"pipelines", "pipeline", nil, "id:pipeline-clicks_to_lakehouse", "id:table-clickstream"},
	{"pipelines", "streams", nil, "id:tab-streams", "id:stream-app_logs"},
	{"pipelines", "stream", []string{"id:tab-streams"}, "id:stream-clickstream", "id:field-tags"},
	{"pipelines", "sinks", nil, "id:tab-sinks", "id:sink-logs_archive"},
	{"pipelines", "sink", []string{"id:tab-sinks"}, "id:sink-logs_archive", "id:partition"},
	{"secretsstore", "list", nil, "", "id:secret >> text:STRIPE_API_KEY"},
	{"secretsstore", "secret", nil, "id:secret >> text:STRIPE_API_KEY", "id:rotate"},
	{"workersai", "list", nil, "", "id:model"},
	{"workersai", "model", []string{"id:search <- gpt-oss-120b"}, "id:model >> text:gpt-oss-120b >> nth=0", "id:composer-input"},
	{"aisearch", "list", nil, "", "id:instance >> text:acme-docs"},
	{"aisearch", "instance", nil, "id:instance >> text:acme-docs", "id:count-error"},
	{"aisearch", "items", []string{"id:instance >> text:acme-docs"}, "id:tab-items", "id:item"},
	{"aigateway", "list", nil, "", "id:gateway-production"},
	{"aigateway", "gateway", nil, "id:gateway-production", "id:log"},
	{"aigateway", "log", []string{"id:gateway-production"}, "id:log >> text:gpt-5-mini >> nth=0", "id:save-response"},
	{"aigateway", "routes", []string{"id:gateway-production"}, "id:tab-routes", "id:route-support"},
	{"aigateway", "route", []string{"id:gateway-production", "id:tab-routes"}, "id:route-support", "id:step-3"},
	{"aigateway", "version", []string{"id:gateway-production", "id:tab-routes", "id:route-support"}, "id:versions >> role:button >> nth=2", "id:flow-json"},
	{"aigateway", "custom providers", []string{"id:more"}, "id:custom-providers", "id:custom-acme-models"},
	{"images", "list", nil, "", "label:/^logo.png/"},
	{"images", "image", nil, "label:/^logo.png/", "id:image-page >> id:edit"},
	{"images", "variants", nil, "id:tab-variants", "id:variant-thumbnail"},
	{"stream", "list", nil, "", "id:video >> label:/^Product launch/"},
	{"stream", "video", nil, "id:video >> label:/^Product launch/", "id:caption-en"},
	{"stream", "inputs", nil, "id:tab-live", "id:input >> label:/^Studio A/"},
	{"stream", "input", []string{"id:tab-live"}, "id:input >> label:/^Studio A/", "id:rtmps-key"},
	{"realtime", "apps", nil, "", "text:acme-calls-staging"},
	{"realtime", "keys", nil, "id:tab-keys", "text:office demo"},
	{"realtime", "app", nil, "text:acme-calls-staging", "id:rename"},
	{"access", "list", nil, "", "text:Grafana"},
	{"access", "application", nil, "text:Grafana", "id:edit"},
	{"access", "edit", []string{"text:Grafana"}, "id:edit", "id:app-name"},
	{"access", "SaaS application", nil, "text:Outline", "id:saas-client-id"},
	{"access", "policies", nil, "id:tab-policies", "text:Contractors, approved"},
	{"access", "policy", []string{"id:tab-policies"}, "text:Contractors, approved", "id:policy-name"},
	{"access", "groups", nil, "id:tab-groups", "text:Contractors"},
	{"access", "tokens", nil, "id:tab-tokens", "text:notebook"},
	{"access", "logins", nil, "id:tab-logins", "id:login"},
	{"tunnels", "list", nil, "", "text:office-gateway"},
	{"tunnels", "tunnel", nil, "text:office-gateway", "id:add-hostname"},
	{"tunnels", "private routes", []string{"text:office-gateway"}, "id:tab-private", "text:corp.example.net"},
	{"tunnels", "virtual networks", nil, "id:virtual-networks", "text:staging"},
	{"vpc", "list", nil, "", "id:service-" + cftest.VPCServiceID},
	{"vpc", "service", nil, "id:service-" + cftest.VPCServiceID, "text:10.0.0.53"},
	{"gateway", "policies", nil, "", "text:Wiki inside"},
	{"gateway", "policy", nil, "text:Wiki inside", "id:policy-name"},
	{"gateway", "network", nil, "id:tab-network", "text:Production SSH"},
	{"gateway", "locations", nil, "id:tab-locations", "text:Berlin office"},
	{"gateway", "location", []string{"id:tab-locations"}, "text:Berlin office", "id:addresses"},
	{"gateway", "lists", nil, "id:tab-lists", "text:Office networks"},
	{"gateway", "list", []string{"id:tab-lists"}, "text:Office networks", "text:203.0.113.0/24"},
	{"gateway", "activity", nil, "id:tab-activity", "id:rank-1"},
	{"devices", "devices", nil, "", "text:ACME-LT-014"},
	{"devices", "device", nil, "text:ACME-LT-014", "id:registration"},
	{"devices", "profiles", nil, "id:tab-profiles", "text:Contractors"},
	{"devices", "profile", []string{"id:tab-profiles"}, "text:Engineers", "text:Only 3 destinations"},
	{"devices", "split tunnels", []string{"id:tab-profiles", "text:Engineers"}, "id:split", "text:10.20.0.0/16"},
	{"devices", "local domains", []string{"id:tab-profiles", "text:Engineers"}, "id:locals", "text:intra.example.com"},
	{"turnstile", "list", nil, "", "text:Checkout"},
	{"turnstile", "widget", nil, "text:Checkout", "id:reveal"},
	{"account", "settings", nil, "", "id:require-two-factor"},
	{"account", "profile", nil, "id:tab-profile", "id:country"},
	{"account", "memberships", nil, "id:tab-memberships", "text:Northwind Studio"},
	{"members", "list", nil, "", "text:Lee Park"},
	{"members", "member", nil, "text:Lee Park", "id:edit"},
	{"members", "roles", []string{"text:Lee Park"}, "id:edit", "id:role >> nth=0"},
	{"members", "invite", nil, "id:invite", "id:form-email"},
	{"lists", "list", nil, "", "text:office_ips"},
	{"lists", "items", nil, "text:office_ips", "id:item"},
	{"lists", "bulk redirects", nil, "id:tab-rules", "id:rule"},
	{"securitycenter", "list", nil, "", "text:old.example.com"},
	{"securitycenter", "archived", nil, "id:tab-archived", "text:/security.txt/i"},
	{"securitycenter", "insight", nil, "text:Acme Labs >> nth=0", "id:context"},
	{"urlscanner", "list", nil, "", "id:scan >> label:/^https:..shop.example.com/"},
	{"urlscanner", "report", nil, "id:scan >> label:/^https:..shop.example.com/", "id:submitted"},
	{"tokens", "list", nil, "", "text:DNS automation"},
	{"tokens", "token", nil, "text:DNS automation", "id:edit"},
	{"tokens", "edit", []string{"text:DNS automation"}, "id:edit", "id:form-save"},
	{"tokens", "new", nil, "id:add", "id:choose"},
	{"tokens", "account", nil, "text:Account tokens", "id:add"},
	{"audit", "list", nil, "", "id:entry"},
	{"notifications", "list", nil, "", "text:Certificates"},
	{"notifications", "types", nil, "id:add", "text:Universal SSL Alert"},
	{"notifications", "new", []string{"id:add"}, "text:Expiring Access Service Token Alert", "id:filter-token_id"},
	{"notifications", "edit", nil, "text:Certificates", "id:form-name"},
	{"notifications", "webhooks", nil, "id:tab-webhooks", "text:Ops chat"},
	{"notifications", "PagerDuty", nil, "id:tab-pagerduty", "text:Website on call"},
	{"notifications", "history", nil, "id:tab-history", "id:record"},
	{"billing", "usage", nil, "", "id:chart"},
	{"billing", "product", nil, "id:product-Workers AI Neurons", "id:used"},
	{"billing", "limits", nil, "id:tab-limits", "id:add-limit"},
	{"billing", "subscriptions", nil, "id:tab-subscriptions", "text:Workers Paid"},
	{"billing", "history", nil, "id:tab-history", "id:entry"},
	{"logpush", "jobs", nil, "", "text:worker-traces"},
	{"logpush", "job", nil, "text:worker-traces", "id:destination"},
	{"audit", "filters", nil, "id:filters", "id:result-filter"},
}

// TestUnreadPages opens each page while Cloudflare fails, which it says, in its own words and with a way to try again that brings the page; and with nulls for what Cloudflare may leave out, which no page may break on or wait for.
func TestUnreadPages(t *testing.T) {
	headless(t)
	const why = "Internal failure"
	for _, p := range places {
		for _, f := range []struct {
			name  string
			fault faulty.Fault
		}{{"failing", faulty.Refused(http.StatusInternalServerError, 10001, why)}, {"null fields", faulty.NullFields}, {"null lists", faulty.NullLists(true)}} {
			t.Run(p.service+" "+p.name+" "+f.name, func(t *testing.T) {
				t.Parallel()
				s := faulty.New(cftest.Demo())
				var rule *faulty.Rule
				if p.open == "" {
					rule = s.Fail(faulty.Every, f.fault)
				}
				app := startService(t, s, p.service)
				walk(app, p.before...)
				if rule == nil {
					open := strings.TrimPrefix(p.open, "below ")
					app.WaitFor(open, wait)
					app.WaitForGone("id:loading", wait)
					// A button that waits for what the page still loads would lead nowhere once that fails.
					app.WaitUntil(wait, func() bool { return app.Enabled(open) })
					// A page that shows what the list knew loads the rest behind it: failing, that takes the place of what is pressed.
					app.WaitUntil(wait, func() bool { return !app.Exists("id:refresh") || app.Enabled("id:refresh >> nth=0") })
					rule = s.Fail(faulty.Every, f.fault)
					walk(app, p.open)
				}
				app.WaitForGone("id:loading", wait)
				if f.name != "failing" {
					return
				}
				// A page that needs nothing more than the one before it is there all the same.
				app.WaitUntil(wait, func() bool { return app.Exists("text:/"+why+"/") || app.Exists(p.has) })
				rule.Stop()
				app.WaitUntil(wait, func() bool {
					for _, again := range []string{"id:retry", "id:try-again", "id:row-retry"} {
						if shown := app.Query(again); len(shown) > 0 {
							app.Press(again + " >> nth=0")
							// Beside a page that is there it stays until the answer comes, which could take it away from under a second press.
							app.WaitUntil(wait, func() bool { return !slices.Contains(app.Query(again), shown[0]) })
							return false
						}
					}
					return app.Exists(p.has)
				})
			})
		}
	}
}

// TestUnreadScan is TestUnreadPages for the scan of a website's records, which asks for them again and again as time goes by.
func TestUnreadScan(t *testing.T) {
	headless(t)
	const why = "Internal failure"
	for name, fault := range map[string]faulty.Fault{"failing": faulty.Refused(http.StatusInternalServerError, 10001, why), "null fields": faulty.NullFields, "null lists": faulty.NullLists(true)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := faulty.New(cftest.Demo())
			app := startService(t, s, "zones")
			walk(app, zone, "id:page-dns", "label:More")
			app.WaitFor("id:open-scan", wait)
			rule := s.Fail(faulty.Every, fault)
			walk(app, "id:open-scan")
			if name == "failing" {
				app.WaitFor("id:scan >> text:/"+why+"/", wait)
				rule.Stop()
				app.Press("id:scan >> id:retry")
			}
			for end := time.Now().Add(2 * wait); !app.Exists("id:found") || app.Exists("id:scan-again >> role:progressbar"); time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the scan does not end: %q", app.Texts())
				}
				app.Advance(time.Second)
			}
		})
	}
}
