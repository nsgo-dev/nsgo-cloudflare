package console_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
)

// TestEditAgain saves something, and edits it once more while the page it is on is still being read after that: the second time starts from what was just saved, and is no change made elsewhere.
func TestEditAgain(t *testing.T) {
	headless(t)
	for _, c := range []struct {
		service, name string
		open          []string
		// item opens the form each time, first and second fill it in, and back leaves the page it was opened on.
		item          []string
		first, second string
		submit, form  string
		back          []string
		method        string
		// hold is what the paths of the late answers end in, and pass what the form itself has to read.
		hold, pass string
	}{
		{"access", "application", nil, []string{"text:/^Grafana/", "id:edit"}, "id:app-name <-  2", "id:app-name <-  3", "id:form-save", "id:app-form", []string{"id:app-page >> label:Back"}, http.MethodPut, "", ""},
		{"access", "policy", []string{"id:tab-policies"}, []string{"text:/^Contractors, approved/"}, "id:policy-name <-  2", "id:policy-name <-  3", "id:form-save", "id:policy-form", nil, http.MethodPut, "", ""},
		{"access", "group", []string{"id:tab-groups"}, []string{"id:group >> text:/^Engineering/"}, "id:group-name <-  2", "id:group-name <-  3", "id:form-save", "id:group-form", nil, http.MethodPut, "", ""},
		{"access", "login method", []string{"id:tab-methods"}, []string{"text:/^Partner SSO/"}, "id:method-name <-  2", "id:method-name <-  3", "id:form-save", "id:method-form", nil, http.MethodPut, "", ""},
		{"billing", "limit", []string{"id:tab-limits"}, []string{"id:limit-5f0c1a52-7d1e-4b0b-9c39-000000000001"}, "id:limit-name <-  2", "id:limit-name <-  3", "id:limit-form-submit", "id:limit-form", nil, http.MethodPut, "", ""},
		{"billing", "budget alert", []string{"id:tab-limits"}, []string{"id:budget-b1c6e2f09a7d4835962e4f0d8c3a5b17"}, "id:limit-name <-  2", "id:limit-name <-  3", "id:budget-form-submit", "id:budget-form", nil, http.MethodPut, "", ""},
		{"zones", "DNS record", []string{zone, "id:page-dns"}, []string{"text:staging"}, "id:record-comment <-  2", "id:record-comment <-  3", "id:record-form-submit", "id:record-form", nil, http.MethodPatch, "", ""},
		{"zones", "SPF record", []string{zone, "id:page-email", "id:tab-authentication"}, []string{"id:spf-record-edit"}, "id:spf-servers <- \nip4:192.0.2.9", "id:spf-servers <- \nip4:192.0.2.10", "id:spf-form-submit", "id:spf-form", nil, http.MethodPatch, "", ""},
		{"zones", "IP access rule", []string{zone, "id:page-firewall", "text:IP access"}, []string{"text:203.0.113.0/24"}, "id:access-notes <-  2", "id:access-notes <-  3", "id:access-form-submit", "id:access-form", nil, http.MethodPatch, "", ""},
		{"zones", "snippet", []string{zone, "id:page-rules", "id:tab-snippets"}, []string{"text:security_headers"}, "id:snippet-description <-  2", "id:snippet-description <-  3", "id:form-save", "id:snippet-page", nil, http.MethodPut, "", "/content"},
		{"zones", "error page", []string{zone, "id:page-rules", "id:tab-errorpages"}, []string{"id:error-page-500_errors"}, "id:error-page-url <- ?2", "id:error-page-url <- ?3", "id:error-page-form-submit", "id:error-page-form", nil, http.MethodPut, "", ""},
		{"zones", "health check", []string{zone, "id:page-health"}, []string{"text:api-origin"}, "id:check-note <-  2", "id:check-note <-  3", "id:check-form-submit", "id:check-form", nil, http.MethodPut, "", ""},
		{"gateway", "location", []string{"id:tab-locations"}, []string{"text:/^Berlin office/", "id:edit"}, "id:location-name <-  2", "id:location-name <-  3", "id:form-save", "id:location-form", []string{"id:location-page >> label:Back"}, http.MethodPut, "", ""},
		{"gateway", "list", []string{"id:tab-lists"}, []string{"text:/^Vendors/", "id:list-page >> id:more", "id:edit"}, "id:list-name <-  2", "id:list-name <-  3", "id:list-form-submit", "id:list-form", []string{"id:list-page >> label:Back"}, http.MethodPut, "", ""},
		{"lists", "item", []string{"id:list >> text:office_ips"}, []string{"id:item >> text:/^192.0.2.17$/"}, "id:item-comment <-  2", "id:item-comment <-  3", "id:item-form-submit", "id:item-form", nil, http.MethodPost, "/items", ""},
		{"members", "roles", nil, []string{"text:Lee Park", "id:edit"}, "label:/^Billing,/", "label:/^Firewall,/", "id:form-save", "id:member-form", []string{"id:member-page >> label:Back"}, http.MethodPut, "", "/permission_groups"},
		{"notifications", "notification", nil, []string{"text:/^Certificates/"}, "id:form-name <-  2", "id:form-name <-  3", "id:form-save", "id:policy-form", nil, http.MethodPut, "", ""},
		{"queues", "event subscription", []string{"text:orders-failed"}, []string{"id:subscription >> text:/^deploys/"}, "id:subscription-name <-  2", "id:subscription-name <-  3", "id:subscription-form-submit", "id:subscription-form", nil, http.MethodPatch, "", ""},
		{"secretsstore", "secret", nil, []string{"id:secret >> text:STRIPE_API_KEY", "id:secret-page >> id:more", "id:edit"}, "id:secret-comment <-  2", "id:secret-comment <-  3", "id:secret-form-submit", "id:secret-form", []string{"id:secret-page >> label:Back"}, http.MethodPatch, "", ""},
		{"tokens", "token", nil, []string{"text:/^Backup to R2/", "id:edit"}, "id:form-name <-  2", "id:form-name <-  3", "id:form-save", "id:token-form", []string{"id:token-page >> label:Back"}, http.MethodPut, "", "/permission_groups"},
		{"turnstile", "widget", nil, []string{"id:widget >> text:/^Newsletter/", "id:edit"}, "id:widget-name <-  2", "id:widget-name <-  3", "id:widget-form-submit", "id:widget-form", []string{"id:widget-page >> label:Back"}, http.MethodPut, "", ""},
		{"webanalytics", "rule", []string{"text:example.com"}, []string{"below id:rule-0c0a6f0e-7d1c-4b55-9a53-2f6b1c8d7e02"}, "id:rule-paths <- \n/x2", "id:rule-paths <- \n/x3", "id:rule-form-submit", "id:rule-form", nil, http.MethodPut, "", ""},
		{"workflows", "retention", []string{"id:workflow-order-fulfilment", "id:tab-details"}, []string{"id:kept-success", "id:retention-success"}, "id:retention-success-336", "id:retention-success-720", "id:retention-form-submit", "id:retention-form", nil, http.MethodPut, "", ""},
	} {
		t.Run(c.service+" "+c.name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := startView(t, s.Session(), c.service)
			walk(app, c.open...)
			walk(app, c.item...)
			write := s.Hold(c.method, "")
			walk(app, c.first, c.submit)
			write.Given()
			if c.pass != "" {
				s.Pass(http.MethodGet, c.pass)
			}
			loads := s.HoldEvery(http.MethodGet, c.hold)
			write.Arrive()
			app.WaitForGone(c.form, wait)
			app.Advance(time.Second)
			walk(app, c.back...)
			walk(app, c.item...)
			walk(app, c.second)
			loads.Arrive()
			walk(app, c.submit)
			app.WaitForGone(c.form, wait)
		})
	}
}

// TestEditSeveralAgain is TestEditAgain for several DNS records at once. Their form follows the list while it is open, so the list's late answer stays out until the second time is through.
func TestEditSeveralAgain(t *testing.T) {
	headless(t)
	s := late.New(cftest.Demo())
	app := startView(t, s.Session(), "zones")
	walk(app, zone, "id:page-dns")
	edit := []string{"label:Select A staging.example.com, 192.0.2.24", "id:edit-selected", "id:bulk-ttl"}
	walk(app, edit...)
	write := s.Hold(http.MethodPost, "/batch")
	walk(app, "role:option 300 seconds", "id:bulk-form-submit")
	write.Given()
	list := s.Hold(http.MethodGet, "/dns_records")
	write.Arrive()
	app.WaitForGone("id:bulk-form", wait)
	list.Given()
	app.Advance(time.Second)
	walk(app, edit...)
	walk(app, "role:option 60 seconds", "id:bulk-form-submit")
	app.WaitForGone("id:bulk-form", wait)
	list.Arrive()
}
