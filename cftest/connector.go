package cftest

import (
	"fmt"
	"net/http"
	"strings"
)

func init() { services = append(services, connectorData) }

// connectorData answers the Cloud Connector rules of the zones, which one request replaces. Only the first zone has any.
func connectorData(s *Server) {
	type m = map[string]any
	bucket := func(id, description, expression string, enabled bool, provider, host string) m {
		return m{"id": id, "description": description, "expression": expression, "enabled": enabled, "provider": provider, "parameters": m{"host": host}}
	}
	rules := map[string][]m{ZoneID: {
		bucket("c1b7e0a95d2f4c6f8a3e7b9d0c5f1a24", "Product photos", `http.request.uri.path wildcard "/photos/*"`, true, "aws_s3", "acme-photos.s3.eu-west-1.amazonaws.com"),
		bucket("7d3a9f1c0b8e4e25b6c4d2f7a1e9538b", "Downloads", `starts_with(http.request.uri.path, "/downloads/")`, true, "cloudflare_r2", "files.example.com"),
		bucket("e05c2b8d6a1f4937a9d8f3b4c7e60512", "", `http.host eq "archive.example.com"`, false, "gcp_storage", "acme-archive.storage.googleapis.com"),
	}}
	// The documentation has how many rules a plan takes and what the host of a provider looks like, and neither the wording nor the codes of a refusal.
	limits := map[string]int{"free": 10, "pro": 25, "business": 50}
	hosts := map[string][]string{"aws_s3": {".amazonaws.com", ".amazonaws.com.cn"}, "cloudflare_r2": nil, "gcp_storage": {"storage.googleapis.com", "storage.cloud.google.com"}, "azure_storage": {".blob.core.windows.net", ".web.core.windows.net"}, "oci_storage": {".oraclecloud.com", ".oci.customer-oci.com"}}
	refuse := func(format string, args ...any) Response {
		return Refuse(http.StatusBadRequest, 20127, fmt.Sprintf(format, args...))
	}
	listed := func(zone string) Response {
		if rules[zone] == nil {
			return Result([]m{})
		}
		return Result(rules[zone])
	}
	s.Handle("GET /zones/{zone}/cloud_connector/rules", func(r *Request) Response { return listed(r.PathValue("zone")) })
	s.Handle("PUT /zones/{zone}/cloud_connector/rules", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in []m
		r.Decode(&in)
		if limit, ok := limits[s.plan(zone)]; ok && len(in) > limit {
			return Refuse(http.StatusForbidden, 20217, fmt.Sprintf("exceeded the maximum number of rules in the phase http_cloud_connector: %d out of %d", len(in), limit))
		}
		for _, rule := range in {
			expression, _ := rule["expression"].(string)
			if strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")") {
				return refuse("'%s' is not a valid value for expression because the expression is invalid: Filter parsing error", expression)
			}
			provider, _ := rule["provider"].(string)
			ends, known := hosts[provider]
			if !known {
				return refuse("'%s' is not a valid value for provider", provider)
			}
			parameters, _ := rule["parameters"].(m)
			host, _ := parameters["host"].(string)
			fits := provider == "cloudflare_r2" && host != "" && !strings.HasSuffix(host, ".r2.dev")
			for _, end := range ends {
				fits = fits || strings.HasSuffix(host, end)
			}
			if !fits {
				return refuse("'%s' is not a valid host for the provider %s", host, provider)
			}
		}
		for _, rule := range in {
			if id, _ := rule["id"].(string); id == "" {
				rule["id"] = s.ID()
			}
		}
		rules[zone] = in
		return listed(zone)
	})
}
