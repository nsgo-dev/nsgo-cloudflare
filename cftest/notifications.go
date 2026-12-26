package cftest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, notificationsData) }

// notificationsData answers what the account is told about, whom, and what was sent in the last month up to now, since the history is read by how long ago something was.
func notificationsData(s *Server) {
	type object = map[string]any
	const (
		chat, status, pager = "b115d5ec15c641ee8b7692c449b5227b", "c2f0a5d7e8b14f6c9d3a1b2c4e5f6071", "f174e90afafe4643bbbc4a0ed4fc8415"
		day                 = 24 * time.Hour
	)
	of := func(ids ...string) []object {
		list := make([]object, len(ids))
		for i, id := range ids {
			list[i] = object{"id": id}
		}
		return list
	}
	choice := func(id, name string) object { return object{"ID": id, "Description": name} }
	filter := func(key, size string, values ...object) object {
		o := object{"Key": key, "Range": size, "ComparisonOperator": "==", "AvailableValues": nil}
		if len(values) > 0 {
			o["AvailableValues"] = values
		}
		return o
	}
	kind := func(id, name, description string, filters ...object) object {
		return object{"type": id, "display_name": name, "description": description, "filter_options": append([]object{}, filters...)}
	}
	types := object{
		"Billing": []object{kind("billing_budget_alert", "Budget Alert", "Get notified when what your account has used in a billing period costs more than a set amount.", filter("total_spend_dollars", "1-1")),
			kind("billing_usage_alert", "Usage Based Billing", "Get notified when your usage of a product goes above a set level.", filter("product", "1-1", choice("worker_requests", "Workers Standard Requests"), choice("r2_storage", "R2 Storage")), filter("limit", "1-1"))},
		"Cloudflare Status": []object{
			kind("incident_alert", "Incident Alerts", "Get notified when an ongoing incident at Cloudflare affects you.", filter("affected_components", "0-n", choice("API", "API"), choice("Dashboard", "Dashboard"), choice("DNS", "DNS"), choice("Workers", "Workers"), choice("Pages", "Pages"), choice("R2", "R2"), choice("Access", "Access"), choice("Stream", "Stream"), choice("Images", "Images"), choice("Queues", "Queues")),
				filter("incident_impact", "0-n", choice("INCIDENT_IMPACT_NONE", "None"), choice("INCIDENT_IMPACT_MINOR", "Minor"), choice("INCIDENT_IMPACT_MAJOR", "Major"), choice("INCIDENT_IMPACT_CRITICAL", "Critical"))),
			kind("maintenance_event_notification", "Maintenance Notification", "Get notified of maintenance windows at Cloudflare's data centers.", filter("airport_code", "0-n")),
		},
		"Cloudflare Access": []object{kind("expiring_service_token_alert", "Expiring Access Service Token Alert", "Get notified a week before an Access service token expires.", filter("token_id", "0-n"))},
		"DDoS Protection":   []object{kind("dos_attack_l7", "HTTP DDoS Attack Alert", "Get notified when an HTTP DDoS attack against one of your websites is detected and mitigated.")},
		"Health Checks":     []object{kind("health_check_status_notification", "Health Checks status notification", "Get notified when the status of a health check changes.", filter("health_check_id", "1-n"), filter("status", "1-n", choice("Unhealthy", "Becomes unhealthy"), choice("Healthy", "Becomes healthy")))},
		"Origin Monitoring": []object{kind("http_alert_origin_error", "Origin Error Rate Alert", "High levels of 5xx HTTP errors at your origin.", filter("zones", "1-n"), filter("slo", "0-1", choice("99.7", "Service-Level Objective of 99.7"), choice("99.8", "Service-Level Objective of 99.8"), choice("99.9", "Service-Level Objective of 99.9")))},
		"Pages": []object{kind("pages_event_alert", "Project updates", "Get notified when a deployment of a project starts, fails or succeeds.", filter("project_id", "1-n"), filter("environment", "1-n", choice("ENVIRONMENT_PREVIEW", "Preview"), choice("ENVIRONMENT_PRODUCTION", "Production")),
			filter("event", "1-n", choice("EVENT_DEPLOYMENT_STARTED", "Deployment started"), choice("EVENT_DEPLOYMENT_FAILED", "Deployment failed"), choice("EVENT_DEPLOYMENT_SUCCESS", "Deployment succeeded")))},
		"SSL/TLS": []object{kind("universal_ssl_event_type", "Universal SSL Alert", "Get notified when a Universal SSL certificate is validated, issued, renewed or expires.")},
		"Tunnel": []object{kind("tunnel_health_event", "Tunnel Health Alert", "Get notified when the status of a Cloudflare Tunnel changes.", filter("tunnel_id", "0-n"),
			filter("new_status", "0-n", choice("TUNNEL_STATUS_TYPE_HEALTHY", "Healthy"), choice("TUNNEL_STATUS_TYPE_DEGRADED", "Degraded"), choice("TUNNEL_STATUS_TYPE_DOWN", "Down")))},
		"Web Analytics": []object{kind("web_analytics_metrics_update", "Weekly summary", "Get a weekly summary of the performance of your websites.")},
	}
	required := map[any][]string{}
	for _, group := range types {
		for _, t := range group.([]object) {
			required[t["type"]] = []string{}
			for _, f := range t["filter_options"].([]object) {
				if strings.HasPrefix(f["Range"].(string), "1") {
					required[t["type"]] = append(required[t["type"]], f["Key"].(string))
				}
			}
		}
	}

	policy := func(id, name, description, kind string, enabled bool, filters, mechanisms object) object {
		return object{"id": id, "name": name, "description": description, "alert_type": kind, "enabled": enabled, "filters": filters, "mechanisms": mechanisms, "created": demoTime.Add(-200 * day), "modified": demoTime.Add(-20 * day)}
	}
	policies := []object{
		policy("0da2b59ef118439d8097bdfb215203c9", "Certificates", "", "universal_ssl_event_type", true, nil, object{"email": of("dana@example.com")}),
		policy("3c1a8f0e6b2d4957a1c4e8d27f5b9063", "Origin errors on example.com", "Wakes whoever is on call", "http_alert_origin_error", true, object{"zones": []string{ZoneID}, "slo": []string{"99.8"}}, object{"email": of("dana@example.com", "ops@example.com"), "pagerduty": of(pager)}),
		policy("5e7d9c3b1f8a4206b5d0c7e94a2f6b18", "Tunnel down", "", "tunnel_health_event", true, object{"new_status": []string{"TUNNEL_STATUS_TYPE_DOWN"}}, object{"webhooks": of(chat)}),
		policy("8b4f2e6d0a9c4c71931e5d7f6a8b2c40", "Major incidents", "", "incident_alert", false, object{"incident_impact": []string{"INCIDENT_IMPACT_MAJOR", "INCIDENT_IMPACT_CRITICAL"}}, object{"email": of("ops@example.com"), "webhooks": of(chat, status)}),
		policy("a90c4d1e7b3f45688e2d6c5b4f1a0e97", "Workers usage", "", "billing_usage_alert", true, object{"product": []string{"worker_requests"}, "limit": []string{"10000000"}}, object{"email": of("dana@example.com")}),
		policy("b1c6e2f09a7d4835962e4f0d8c3a5b17", "Monthly budget", "", "billing_budget_alert", true, object{"total_spend_dollars": []string{"50"}}, object{"email": of("finance@example.com", "dana@example.com")}),
		policy("d47f0a3b5c9e4162870b6d1e2f8c9a35", "Runaway usage", "", "billing_budget_alert", true, object{"total_spend_dollars": []string{"250"}}, object{"email": of("ops@example.com"), "webhooks": of(chat)}),
	}
	webhooks := []object{
		{"id": chat, "name": "Ops chat", "type": "slack", "url": "https://hooks.slack.com/...", "created_at": demoTime.Add(-300 * day), "last_success": demoTime.Add(-3 * time.Hour), "last_failure": demoTime.Add(-40 * day)},
		{"id": status, "name": "Status page", "type": "generic", "url": "https://status.example.com/...", "created_at": demoTime.Add(-90 * day), "last_success": demoTime.Add(-12 * day), "last_failure": demoTime.Add(-2 * day)},
	}
	services := []object{{"id": pager, "name": "Website on call"}}

	// shown is a policy without what is empty, which Cloudflare leaves out.
	shown := func(p object) object {
		out := object{}
		for k, v := range p {
			if k != "description" || v != "" {
				out[k] = v
			}
		}
		for _, k := range []string{"filters", "mechanisms"} {
			if m, _ := p[k].(object); len(m) == 0 {
				delete(out, k)
			}
		}
		return out
	}
	// taken reads a policy out of a request, or says why it cannot be one. Of the refusals here only 17103 is known to be Cloudflare's, whose reference lists none.
	taken := func(r *Request, p object) (object, *Response) {
		var in struct {
			Name, Description string
			Type              string `json:"alert_type"`
			Interval          string `json:"alert_interval"`
			Enabled           bool
			Filters           map[string][]string
			Mechanisms        map[string][]object
		}
		r.Decode(&in)
		keys, known := required[in.Type]
		no := func(code int, message string) (object, *Response) {
			resp := Refuse(http.StatusBadRequest, code, message)
			return nil, &resp
		}
		if !known {
			return no(17102, "Invalid alert type")
		}
		if slices.ContainsFunc(keys, func(k string) bool { return len(in.Filters[k]) == 0 }) {
			return no(17103, "Filters selection must be provided to create a policy.")
		}
		if budget := in.Filters["total_spend_dollars"]; in.Type == "billing_budget_alert" {
			if dollars, _ := strconv.ParseFloat(budget[0], 64); len(budget) != 1 || dollars <= 0 {
				return no(17103, "total_spend_dollars takes one value greater than zero")
			}
		}
		p["name"], p["description"], p["alert_type"], p["enabled"], p["modified"] = in.Name, in.Description, in.Type, in.Enabled, time.Now().UTC()
		if in.Interval != "" {
			p["alert_interval"] = in.Interval
		}
		filters, mechanisms := object{}, object{}
		for k, v := range in.Filters {
			filters[k] = v
		}
		for k, v := range in.Mechanisms {
			mechanisms[k] = v
		}
		p["filters"], p["mechanisms"] = filters, mechanisms
		return p, nil
	}
	const base = "/accounts/{account}/alerting/v3/"
	// on answers for the thing the path names.
	on := func(pattern, what string, list *[]object, do func(r *Request, i int) Response) {
		s.Handle(pattern, func(r *Request) Response {
			i := slices.IndexFunc(*list, func(o object) bool { return o["id"] == r.PathValue("id") })
			if i < 0 {
				return Refuse(http.StatusNotFound, 17404, what+" not found")
			}
			return do(r, i)
		})
	}
	drop := func(list *[]object) func(*Request, int) Response {
		return func(_ *Request, i int) Response {
			*list = slices.Delete(*list, i, i+1)
			return Result(nil)
		}
	}
	s.Handle("GET "+base+"available_alerts", func(*Request) Response { return Result(types) })
	s.Handle("GET "+base+"policies", func(*Request) Response {
		list := make([]object, len(policies))
		for i, p := range policies {
			list[i] = shown(p)
		}
		return Result(list)
	})
	s.Handle("POST "+base+"policies", func(r *Request) Response {
		p, no := taken(r, object{"created": time.Now().UTC()})
		if no != nil {
			return *no
		}
		p["id"] = s.ID()
		policies = append(policies, p)
		return Result(object{"id": p["id"]})
	})
	on("GET "+base+"policies/{id}", "Policy", &policies, func(_ *Request, i int) Response { return Result(shown(policies[i])) })
	on("PUT "+base+"policies/{id}", "Policy", &policies, func(r *Request, i int) Response {
		if _, no := taken(r, policies[i]); no != nil {
			return *no
		}
		return Result(object{"id": policies[i]["id"]})
	})
	on("DELETE "+base+"policies/{id}", "Policy", &policies, drop(&policies))
	on("POST "+base+"policies/{id}/test", "Policy", &policies, func(*Request, int) Response { return Result(nil) })

	s.Handle("GET "+base+"destinations/eligible", func(*Request) Response {
		may := object{}
		for name, id := range map[string]string{"Email": "email", "Webhooks": "webhook", "PagerDuty": "pagerduty"} {
			may[name] = []object{{"type": id, "eligible": true, "ready": true}}
		}
		return Result(may)
	})
	s.Handle("GET "+base+"destinations/webhooks", func(*Request) Response { return Result(append([]object{}, webhooks...)) })
	s.Handle("POST "+base+"destinations/webhooks", func(r *Request) Response {
		var in struct{ Name, URL, Secret string }
		r.Decode(&in)
		u, err := url.Parse(in.URL)
		// Nothing answers at a name under .invalid. The documentation has the message, and not its code.
		if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Hostname(), ".invalid") {
			return Refuse(http.StatusBadRequest, 17000, "Webhook test failed with status code 400 Bad Request")
		}
		kind := "generic"
		for host, is := range map[string]string{"hooks.slack.com": "slack", "discord.com": "discord", "chat.googleapis.com": "gchat", "open.feishu.cn": "feishu"} {
			if u.Hostname() == host {
				kind = is
			}
		}
		w := object{"id": s.ID(), "name": in.Name, "type": kind, "url": u.Scheme + "://" + u.Host + "/...", "created_at": time.Now().UTC(), "last_success": time.Now().UTC(), "last_failure": nil}
		webhooks = append(webhooks, w)
		return envelope(http.StatusCreated, object{"result": object{"id": w["id"]}})
	})
	on("GET "+base+"destinations/webhooks/{id}", "Webhook", &webhooks, func(_ *Request, i int) Response { return Result(webhooks[i]) })
	on("PUT "+base+"destinations/webhooks/{id}", "Webhook", &webhooks, func(r *Request, i int) Response {
		var in struct{ Name string }
		r.Decode(&in)
		webhooks[i]["name"] = in.Name
		return Result(object{"id": webhooks[i]["id"]})
	})
	on("DELETE "+base+"destinations/webhooks/{id}", "Webhook", &webhooks, drop(&webhooks))
	s.Handle("GET "+base+"destinations/pagerduty", func(*Request) Response { return Result(append([]object{}, services...)) })
	s.Handle("DELETE "+base+"destinations/pagerduty", func(*Request) Response {
		services = nil
		for _, p := range policies {
			delete(p["mechanisms"].(object), "pagerduty")
		}
		return Result(nil)
	})

	var sent []object
	now := time.Now().UTC().Truncate(time.Second)
	record := func(ago time.Duration, p int, how, to string, body any) {
		text, ok := body.(string)
		if !ok {
			data, _ := json.Marshal(body)
			text = string(data)
		}
		sent = append(sent, object{"id": fmt.Sprintf("f174e90afafe4643bbbc%012d", len(sent)), "policy_id": policies[p]["id"], "name": policies[p]["name"], "description": policies[p]["description"], "alert_type": policies[p]["alert_type"],
			"mechanism": to, "mechanism_type": how, "alert_body": text, "sent": now.Add(-ago)})
	}
	origin := object{"account_id": AccountID, "alert_type": "http_alert_origin_error", "data": object{"zone_name": "example.com", "slo": 99.8, "error_rate": 0.041, "time_window": "5m"}, "text": "The origin of example.com answers 4.1% of requests with a 5xx error."}
	record(35*time.Minute, 1, "email", "ops@example.com", origin)
	record(35*time.Minute, 1, "email", "dana@example.com", origin)
	record(35*time.Minute, 1, "pagerduty", pager, origin)
	record(3*time.Hour, 2, "webhook", chat, "The tunnel office-gateway is down.")
	record(26*time.Hour, 4, "email", "dana@example.com", "Your account has used 10,000,000 Workers Standard Requests this billing period.")
	record(2*day, 0, "email", "dana@example.com", "The Universal SSL certificate of example.com was renewed.")
	for i := range 120 {
		record(3*day+time.Duration(i)*5*time.Hour, 2, "webhook", chat, fmt.Sprintf("The tunnel %s is %s.", []string{"office-gateway", "staging"}[i/2%2], []string{"healthy", "down"}[i%2]))
	}
	s.Handle("GET "+base+"history", func(r *Request) Response {
		q := r.URL.Query()
		since, _ := time.Parse(time.RFC3339, q.Get("since"))
		before, err := time.Parse(time.RFC3339, q.Get("before"))
		return Page(r, slices.DeleteFunc(slices.Clone(sent), func(o object) bool {
			at := o["sent"].(time.Time)
			return at.Before(since) || err == nil && !at.Before(before)
		}))
	})
}
