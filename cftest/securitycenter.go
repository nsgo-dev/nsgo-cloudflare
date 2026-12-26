package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func init() { services = append(services, securityCenterData) }

// securityCenterData answers the insights of the account's security scans. Cloudflare's reference names two of the classes and none of the texts, so the rest are written after the checks its docs list.
func securityCenterData(s *Server) {
	const day = 24 * time.Hour
	const dash = "https://dash.cloudflare.com/" + AccountID
	var insights []map[string]any
	add := func(class, kind, severity, subject string, age time.Duration, method, advice, link string) map[string]any {
		i := map[string]any{"id": fmt.Sprintf("6e2b7a90-41c3-4d5f-8e07-%012x", 0xa10+len(insights)), "issue_class": class, "issue_type": kind, "severity": severity, "subject": subject, "since": demoTime.Add(-age), "timestamp": demoTime.Add(-5 * time.Hour),
			"source": "cloudflare", "status": "active", "dismissed": false, "user_classification": nil, "has_extended_context": false, "resolve_text": advice, "resolve_link": link, "payload": map[string]any{"detection_method": method, "zone_tag": ZoneID}}
		insights = append(insights, i)
		return i
	}
	add("always_use_https_not_enabled", "insecure_configuration", "Moderate", "example.com", 40*day, "We requested the domain over HTTP and were not redirected to HTTPS.", "Turn on Always Use HTTPS", dash+"/example.com/ssl-tls/edge-certificates")
	add("a_record_dangling", "exposed_infrastructure", "Critical", "old.example.com", 3*day, "The A record points to an address that no longer answers.", "Remove the record, or point it to an address of yours", dash+"/example.com/dns/records")
	add("minimum_tls_version_not_enforced", "insecure_configuration", "Moderate", "shop.example.com", 21*day, "The host accepted a connection with TLS 1.0.", "Set the minimum TLS version to 1.2", dash+"/example.com/ssl-tls/edge-certificates")
	add("no_dmarc_record", "email_security", "Low", "example.com", 63*day, "The domain has MX records and no DMARC record.", "Add a DMARC record", dash+"/example.com/dns/records")
	add("exposed_rdp_server", "exposed_infrastructure", "Critical", "192.0.2.44", 11*day, "A server answered on the port of the Remote Desktop Protocol.", "Put the server behind a tunnel", dash+"/access/tunnels")
	add("users_without_mfa", "weak_authentication", "Moderate", "Acme Labs", 9*day, "Members of the account sign in with a password alone.", "Ask the members to turn on two-factor authentication", dash+"/members")["has_extended_context"] = true
	add("ip_list_not_configured", "configuration_suggestion", "Low", "example.com", 30*day, "We detected security rules referencing multiple IP addresses directly in the rules.", "", "")
	add("security_txt_not_configured", "configuration_suggestion", "Low", "example.com", 120*day, "The domain has no security.txt.", "Turn on security.txt", dash+"/example.com/security/settings")["dismissed"] = true

	of := func(r *Request) map[string]any {
		if i := slices.IndexFunc(insights, func(i map[string]any) bool { return i["id"] == r.PathValue("insight") }); i >= 0 && r.PathValue("account") == AccountID {
			return insights[i]
		}
		return nil
	}
	missing := Refuse(http.StatusNotFound, 10404, "The insight was not found")
	const all = "/accounts/{account}/security-center/insights"
	s.Handle("GET "+all, func(r *Request) Response {
		q := r.URL.Query()
		list := []map[string]any{}
		for _, i := range insights {
			if r.PathValue("account") == AccountID && (!q.Has("dismissed") || q.Get("dismissed") == strconv.FormatBool(i["dismissed"].(bool))) {
				list = append(list, i)
			}
		}
		size, page := 25, 1
		for name, into := range map[string]*int{"per_page": &size, "page": &page} {
			if q.Has(name) {
				*into, _ = strconv.Atoi(q.Get(name))
			}
		}
		if size < 1 || size > 1000 || page < 1 {
			return Refuse(http.StatusBadRequest, 10400, "per_page is between 1 and 1000")
		}
		start := min((page-1)*size, len(list))
		return Result(map[string]any{"count": len(list), "issues": list[start:min(start+size, len(list))], "page": page, "per_page": size})
	})
	s.Handle("PUT "+all+"/{insight}/dismiss", func(r *Request) Response {
		i := of(r)
		if i == nil {
			return missing
		}
		in := struct{ Dismiss bool }{true}
		r.Decode(&in)
		i["dismissed"] = in.Dismiss
		return Result(nil)
	})
	s.Handle("GET "+all+"/{insight}/context", func(r *Request) Response {
		if i := of(r); i == nil || i["has_extended_context"] != true {
			return missing
		}
		return Result(map[string]any{"users": []map[string]any{{"email": "sam@example.com", "two_factor_authentication_enabled": false}, {"email": "lee@example.net", "two_factor_authentication_enabled": false}}})
	})
}
