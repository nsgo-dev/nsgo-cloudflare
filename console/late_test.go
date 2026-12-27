package console_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
)

// TestAnswerAfterLeaving gives up waiting for a deletion or a save, goes to another page of the service, and lets the answer come: it closes the page it was for, never the one that shows by then. An answer that had come when it was given up counts all the same, so each case goes both ways.
func TestAnswerAfterLeaving(t *testing.T) {
	headless(t)
	for _, c := range []struct {
		service, name string
		steps         []string
		method, send  string
		leave, away   []string
		has           string
	}{
		{"workers", "script", []string{"id:script-auth", "id:more", "id:delete", "id:confirm-name <- auth"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:script-acme-api"}, "id:worker"},
		{"workflows", "workflow", []string{"id:workflow-legacy-import", "id:more", "id:delete-workflow", "id:confirm-name <- legacy-import"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:workflow-order-fulfilment"}, "id:workflow-page"},
		{"tunnels", "tunnel", []string{"text:home-lab", "id:more", "id:delete", "id:delete-name <- home-lab"}, http.MethodDelete, "id:delete-action", []string{"id:delete-cancel", "label:Back"}, []string{"text:office-gateway"}, "id:tunnel-page"},
		{"hyperdrive", "configuration", []string{"text:acme-orders", "id:more", "id:delete", "id:confirm-name <- acme-orders"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:acme-billing"}, "id:config-page"},
		{"hyperdrive", "change", []string{"text:acme-orders", "id:edit", "id:form-name <- -2"}, http.MethodPatch, "id:form-save", []string{"id:form >> label:Back", "id:confirm-action", "gone id:form", "label:Back"}, []string{"text:acme-billing"}, "id:config-page"},
		{"access", "application", []string{"text:Staging", "id:more", "id:delete", "id:confirm-name <- Staging"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:Grafana"}, "id:app-page"},
		{"access", "service token", []string{"id:tab-tokens", "text:legacy-sync", "id:more", "id:delete"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:ci-deploy"}, "id:token-page"},
		{"access", "policy's deletion", []string{"id:tab-policies", "text:Sanctioned countries", "id:form-delete"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:tab-apps", "text:Grafana"}, "id:app-page"},
		{"access", "group's deletion", []string{"id:tab-groups", "id:group >> text:Contractors", "id:form-delete"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:tab-apps", "text:Grafana"}, "id:app-page"},
		{"access", "policy", []string{"id:tab-policies", "text:Contractors, approved", "id:policy-name <- 2"}, http.MethodPut, "id:form-save", []string{"label:Back", "id:confirm-action"}, []string{"id:tab-apps", "text:Grafana"}, "id:app-page"},
		{"pages", "project", []string{"id:project-acme-docs", "text:Settings", "id:delete-project", "id:confirm-name <- acme-docs"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:project-acme-storefront"}, "id:tabs"},
		{"r2", "bucket", []string{"id:bucket-staging", "id:settings", "below id:delete-bucket", "id:confirm-name <- staging"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "id:settings-page >> label:Back", "label:Back"}, []string{"id:bucket-acme-assets"}, "id:objects"},
		{"queues", "queue", []string{"text:newsletter", "id:more", "id:delete-queue", "id:confirm-name <- newsletter"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:orders-failed"}, "id:queue-page"},
		{"lists", "list", []string{"id:list >> text:partner_hosts", "id:more", "id:delete-list", "id:confirm-name <- partner_hosts"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:list >> text:office_ips"}, "id:items"},
		{"turnstile", "widget", []string{"id:widget >> text:Checkout", "id:more", "id:delete", "id:confirm-name <- Checkout"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:widget >> text:Newsletter"}, "id:widget-page"},
		{"tokens", "token", []string{"text:Old laptop", "id:more", "id:delete"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:Backup to R2"}, "id:token-page"},
		{"kv", "namespace", []string{"text:sessions", "id:more", "id:delete-namespace", "id:confirm-name <- sessions"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:feature-flags"}, "id:keys"},
		{"vectorize", "index", []string{"id:index >> text:support-tickets", "id:more", "id:delete-index", "id:confirm-name <- support-tickets"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:index >> text:product-images"}, "id:index-page"},
		{"vectorize", "vector", []string{"id:index >> text:product-images", "id:tab-vectors", "id:vector-AC-1042/desk-lamp/1", "id:vector-page >> id:more", "id:delete-vector"}, http.MethodPost, "id:confirm-action", []string{"id:confirm-cancel", "id:vector-page >> label:Back"}, []string{"id:vector-AC-1042/desk-lamp/2"}, "id:vector-page"},
		{"zones", "redirect", []string{zone, "id:page-rules", "text:Careers moved", "id:form-delete"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "id:rule-page >> label:Back"}, []string{"text:Old shop to the new one"}, "id:rule-page"},
	} {
		for kind, hold := range map[string]func(s *late.Server, method, suffix string) *late.Answer{"": (*late.Server).Hold, ", come already": (*late.Server).HoldBody} {
			t.Run(c.service+" "+c.name+kind, func(t *testing.T) {
				s := late.New(cftest.Demo())
				app := startView(t, s.Session(), c.service)
				walk(app, c.steps...)
				answer := hold(s, c.method, "")
				walk(app, c.send)
				answer.Given()
				for _, step := range c.leave {
					walk(app, step)
					app.Advance(time.Second)
				}
				walk(app, c.away...)
				app.WaitFor(c.has, wait)
				answer.Arrive()
				for range 20 {
					time.Sleep(5 * time.Millisecond)
					app.Settle()
					if !app.Exists(c.has) {
						t.Fatal("the answer closes a page it has nothing to do with")
					}
				}
			})
		}
	}
}

// TestAnswerUnderAnother gives up waiting for a deletion whose answer had come, and opens a page over that of the deleted thing: both close, and what is under them shows.
func TestAnswerUnderAnother(t *testing.T) {
	headless(t)
	// Two deployments of a Pages project, neither of them the live one.
	const docsNewer, docsOlder = "text:Add a page about webhooks >> nth=0", "text:Upgrade the search index >> nth=0"
	for _, c := range []struct {
		service, name string
		steps         []string
		method        string
		over          []string
		// covers is the page then on top, and gone that of the deleted thing.
		covers, gone, left string
	}{
		{"workers", "script", []string{"id:script-acme-api", "id:more", "id:delete", "id:confirm-name <- acme-api"}, http.MethodDelete, []string{"id:tab-builds", "text:Page orders by cursor"}, "id:build-page", "id:worker", "id:script-auth"},
		{"pages", "project", []string{"id:project-acme-docs", "text:Settings", "below id:delete-project", "id:confirm-name <- acme-docs"}, http.MethodDelete, []string{"text:Deployments", docsNewer}, "id:deployment-page", "id:tabs", "id:project-acme-storefront"},
		{"pages", "deployment", []string{"id:project-acme-docs", docsOlder, "id:deployment-page >> label:More", "id:delete-deployment"}, http.MethodDelete, []string{"below id:live-log-row"}, "id:live-page", "id:deployment-page", docsNewer},
		{"d1", "table", []string{"text:acme-prod", "id:table-order_items", "see id:grid", "id:more", "id:delete-table", "id:confirm-name <- order_items"}, http.MethodPost, []string{"id:more", "id:columns"}, "id:columns-page", "id:rows", "id:table-users"},
		{"r2", "folder", []string{"id:bucket-acme-assets", "id:object-tmp/", "label:More", "id:delete-folder", "id:confirm-name <- tmp"}, http.MethodPost, []string{"id:object-tmp/été/"}, "id:object-tmp/été/日本語 メモ.txt", "id:object-tmp/été/", "id:object-css/"},
	} {
		t.Run(c.service+" "+c.name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := startView(t, s.Session(), c.service)
			walk(app, c.steps...)
			answer := s.HoldBody(c.method, "")
			walk(app, "id:confirm-action")
			answer.Given()
			walk(app, "id:confirm-cancel")
			app.Advance(time.Second)
			walk(app, c.over...)
			app.WaitFor(c.covers, wait)
			answer.Arrive()
			app.WaitForGone(c.covers, wait)
			app.Advance(time.Second)
			app.WaitFor(c.left, wait)
			if app.Exists(c.gone) {
				t.Fatal("the page of what was deleted is still there")
			}
		})
	}
}

// TestRetryUnderLog builds a deployment again and opens its live log before the answer comes: the new deployment's page takes the place of both, so that going back leads to the list.
func TestRetryUnderLog(t *testing.T) {
	headless(t)
	s := late.New(cftest.Demo())
	app := startView(t, s.Session(), "pages")
	walk(app, "id:project-acme-docs", "text:Upgrade the search index >> nth=0", "id:deployment-page >> label:More")
	answer := s.Hold(http.MethodPost, "/retry")
	walk(app, "id:retry-deployment")
	answer.Given()
	walk(app, "below id:live-log-row", "see id:live-page")
	answer.Arrive()
	walk(app, "see id:deployment-page")
	app.Advance(time.Second)
	walk(app, "id:deployment-page >> label:Back")
	app.WaitFor("id:project", wait)
	app.Advance(time.Second)
	if app.Exists("id:deployment-page") {
		t.Fatal("the deployment built again is still under the new one")
	}
}
