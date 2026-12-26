package console_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
)

// TestAnswerAfterLeaving gives up waiting for a deletion or a save, goes to another page of the service, and lets the answer come: it closes the page it was for, never the one that shows by then.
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
		{"access", "policy", []string{"id:tab-policies", "text:Contractors, approved", "id:policy-name <- 2"}, http.MethodPut, "id:form-save", []string{"label:Back", "id:confirm-action"}, []string{"id:tab-apps", "text:Grafana"}, "id:app-page"},
		{"pages", "project", []string{"id:project-acme-docs", "text:Settings", "id:delete-project", "id:confirm-name <- acme-docs"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:project-acme-storefront"}, "id:project"},
		{"r2", "bucket", []string{"id:bucket-staging", "id:settings", "below id:delete-bucket", "id:confirm-name <- staging"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "id:settings-page >> label:Back", "label:Back"}, []string{"id:bucket-acme-assets"}, "id:objects"},
		{"queues", "queue", []string{"text:newsletter", "id:more", "id:delete-queue", "id:confirm-name <- newsletter"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"text:orders-failed"}, "id:queue-page"},
		{"lists", "list", []string{"id:list >> text:partner_hosts", "id:more", "id:delete-list", "id:confirm-name <- partner_hosts"}, http.MethodDelete, "id:confirm-action", []string{"id:confirm-cancel", "label:Back"}, []string{"id:list >> text:office_ips"}, "id:items"},
	} {
		t.Run(c.service+" "+c.name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := startView(t, s.Session(), c.service)
			walk(app, c.steps...)
			answer := s.Hold(c.method, "")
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
