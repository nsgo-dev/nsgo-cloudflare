package cftest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, logpushData) }

// The demo's Logpush jobs: one of the account that works, one that fails and one of the website.
const (
	LogpushJobID        = 482913
	FailingLogpushJobID = 482944
	ZoneLogpushJobID    = 483120
)

// logpushData answers the Logpush jobs of the account and of the website. Refusals have Cloudflare's words where its guide gives them.
func logpushData(s *Server) {
	type object = map[string]any
	jobs := map[string][]object{}
	last := ZoneLogpushJobID
	add := func(owner string, id int, name, dataset, destination string, enabled bool, fields []string, more object) object {
		o := object{"id": id, "name": name, "dataset": dataset, "destination_conf": destination, "enabled": enabled, "kind": "", "last_complete": nil, "last_error": nil, "error_message": nil,
			"output_options": object{"field_names": fields, "output_type": "ndjson", "timestamp_format": "rfc3339"}}
		for k, v := range more {
			o[k] = v
		}
		jobs[owner] = append(jobs[owner], o)
		return o
	}
	account, zone := "accounts/"+AccountID, "zones/"+ZoneID
	key := "?account-id=" + AccountID + "&access-key-id=demo-access-key&secret-access-key=demo-secret"
	add(account, LogpushJobID, "worker-traces", "workers_trace_events", "r2://acme-logs/workers/{DATE}"+key, true, []string{"Event", "EventTimestampMs", "Outcome", "ScriptName"}, object{"last_complete": demoTime.Add(-2 * time.Minute)})
	add(account, FailingLogpushJobID, "audit-to-siem", "audit_logs_v2", "https://siem.example.com/collect/demo-path-token?header_Authorization=Bearer%20demo-secret", true, []string{"ActionResult", "ActionTimestamp", "ActorEmail"},
		object{"last_complete": demoTime.Add(-30 * time.Hour), "last_error": demoTime.Add(-6 * time.Minute), "error_message": "error uploading to https://siem.example.com/collect/demo-path-token?header_Authorization=Bearer%20demo-secret: unexpected status 503"})
	add(account, 482990, "", "gateway_dns", "s3://acme-security/gateway?region=eu-central-1", false, []string{"Datetime", "Email", "QueryName"}, nil)
	add(zone, ZoneLogpushJobID, "example.com", "http_requests", "r2://acme-logs/http/example.com/{DATE}"+key, true, []string{"ClientIP", "ClientRequestHost", "ClientRequestURI", "EdgeResponseStatus", "EdgeStartTimestamp", "RayID"},
		object{"last_complete": demoTime.Add(-time.Minute), "output_options": object{"field_names": []string{"ClientIP", "ClientRequestHost", "ClientRequestURI", "EdgeResponseStatus", "EdgeStartTimestamp", "RayID"}, "output_type": "ndjson", "timestamp_format": "rfc3339", "sample_rate": 0.1}})
	fields := map[string][]string{
		"workers_trace_events": {"CPUTimeMs", "DispatchNamespace", "Entrypoint", "Event", "EventTimestampMs", "EventType", "Exceptions", "Logs", "Outcome", "ScriptName", "ScriptTags", "ScriptVersion", "WallTimeMs"},
		"http_requests":        {"CacheCacheStatus", "ClientASN", "ClientCountry", "ClientIP", "ClientRequestHost", "ClientRequestMethod", "ClientRequestURI", "EdgeResponseBytes", "EdgeResponseStatus", "EdgeStartTimestamp", "RayID"},
		"audit_logs_v2":        {"ActionResult", "ActionTimestamp", "ActionType", "ActorEmail", "ActorIPAddress", "ResourceID", "ResourceType"},
		"firewall_events":      {"Action", "ClientIP", "ClientRequestPath", "Datetime", "RayID", "RuleID", "Source"},
	}
	refuse := func(code int, message string) Response { return Refuse(http.StatusBadRequest, code, message) }
	missing := Refuse(http.StatusNotFound, 1005, "logpush job not found")
	for pattern, kind := range map[string]string{"/accounts/{owner}/logpush/": "accounts/", "/zones/{owner}/logpush/": "zones/"} {
		owner := func(r *Request) string { return kind + r.PathValue("owner") }
		find := func(r *Request) int {
			return slices.IndexFunc(jobs[owner(r)], func(o object) bool { return strconv.Itoa(o["id"].(int)) == r.PathValue("job") })
		}
		s.Handle("GET "+pattern+"jobs", func(r *Request) Response { return Result(append([]object{}, jobs[owner(r)]...)) })
		s.Handle("GET "+pattern+"datasets/{dataset}/fields", func(r *Request) Response {
			found := object{}
			for _, name := range fields[r.PathValue("dataset")] {
				found[name] = "string"
			}
			if len(found) == 0 {
				return Refuse(http.StatusForbidden, 1004, "reading job for product '"+r.PathValue("dataset")+"' is not allowed")
			}
			return Result(found)
		})
		s.Handle("GET "+pattern+"jobs/{job}", func(r *Request) Response {
			if i := find(r); i >= 0 {
				return Result(jobs[owner(r)][i])
			}
			return missing
		})
		s.Handle("PUT "+pattern+"jobs/{job}", func(r *Request) Response {
			i := find(r)
			if i < 0 {
				return missing
			}
			var in object
			r.Decode(&in)
			next := object{}
			for k, v := range jobs[owner(r)][i] {
				next[k] = v
			}
			for k, v := range in {
				next[k] = v
			}
			jobs[owner(r)][i] = next
			return Result(next)
		})
		s.Handle("DELETE "+pattern+"jobs/{job}", func(r *Request) Response {
			i := find(r)
			if i < 0 {
				return missing
			}
			jobs[owner(r)] = slices.Delete(jobs[owner(r)], i, i+1)
			return Result(object{"id": r.PathValue("job")})
		})
		s.Handle("POST "+pattern+"jobs", func(r *Request) Response {
			var in struct {
				Name, Dataset string
				Destination   string `json:"destination_conf"`
				Enabled       bool
				Output        struct {
					Fields []string `json:"field_names"`
				} `json:"output_options"`
			}
			if json.Unmarshal(r.Body, &in) != nil {
				return refuse(1000, "invalid request body")
			}
			scheme, rest, _ := strings.Cut(in.Destination, "://")
			_, query, _ := strings.Cut(rest, "?")
			q, _ := url.ParseQuery(query)
			switch {
			case fields[in.Dataset] == nil:
				return Refuse(http.StatusForbidden, 1004, "creating a new job for product '"+in.Dataset+"' is not allowed")
			case scheme == "r2" && (q.Get("account-id") == "" || q.Get("access-key-id") == "" || q.Get("secret-access-key") == ""), scheme != "r2" && scheme != "https":
				return refuse(1002, "invalid destination_conf")
			case strings.Contains(rest, "refused"):
				return refuse(1002, "error validating destination: error writing object: error uploading to "+in.Destination)
			}
			last++
			return Result(add(owner(r), last, in.Name, in.Dataset, in.Destination, in.Enabled, in.Output.Fields, nil))
		})
	}
}
