package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkAuditList100Entries(b *testing.B) {
	const total = 100
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id": fmt.Sprintf("aud-%06d", i),
			"action": map[string]any{
				"description": "Updated DNS record",
				"result":      "success",
				"time":        ts.Add(-time.Duration(i) * time.Minute),
				"type":        "update",
			},
			"actor": map[string]any{
				"id":         "usr-1",
				"context":    "api_token",
				"email":      "ops@example.com",
				"ip_address": "198.51.100.10",
				"type":       "user",
				"token":      map[string]any{"id": "tok-1", "name": "ci-deploy"},
			},
			"raw": map[string]any{
				"cf_ray_id":   fmt.Sprintf("8f%014x-NRT", i),
				"method":      "PATCH",
				"status_code": 200,
				"uri":         fmt.Sprintf("/client/v4/zones/z1/dns_records/rec-%04d", i),
				"user_agent":  "cloudflare-go/7.16.0",
			},
			"resource": map[string]any{
				"id":      fmt.Sprintf("rec-%04d", i),
				"product": "dns",
				"type":    "dns_record",
				"scope":   "zones",
				"request": map[string]any{
					"name":    fmt.Sprintf("host-%04d.example.com", i),
					"type":    "A",
					"content": "192.0.2.10",
					"ttl":     300,
					"proxied": true,
				},
				"response": map[string]any{
					"success": true,
					"result": map[string]any{
						"id":      fmt.Sprintf("rec-%04d", i),
						"name":    fmt.Sprintf("host-%04d.example.com", i),
						"type":    "A",
						"content": "192.0.2.10",
						"ttl":     300,
						"proxied": true,
					},
				},
			},
			"zone": map[string]any{"id": "z1", "name": "example.com"},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"cursor": "next-cursor-100",
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	c := audit.NewClient(s)
	f := audit.Filter{Since: ts.Add(-24 * time.Hour), Before: ts}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := c.List(ctx, cftest.AccountID, f, audit.Cursor{})
		if err != nil || len(page.Entries) != total {
			b.Fatalf("List = %d, %v", len(page.Entries), err)
		}
	}
}

func BenchmarkAuditChangesSince(b *testing.B) {
	earlier := audit.Entry{
		Action: audit.Updated,
		Request: audit.Request{
			Answer: `{"success":true,"result":{"id":"rule-1","name":"API rate limit","enabled":true,"precedence":100,"traffic":"http.request.uri.path contains \"/v1\"","rule_settings":{"block_page_enabled":false,"override_ips":["192.0.2.1","192.0.2.2"],"biso_admin_controls":{"dcp":false,"dd":true,"dk":false}},"tags":["prod","api","v1"]}}`,
		},
	}
	later := audit.Entry{
		Action: audit.Updated,
		Request: audit.Request{
			Answer: `{"success":true,"result":{"id":"rule-1","name":"API rate limit v2","enabled":true,"precedence":200,"traffic":"http.request.uri.path contains \"/v2\"","rule_settings":{"block_page_enabled":true,"override_ips":["192.0.2.1","192.0.2.3"],"biso_admin_controls":{"dcp":true,"dd":true,"dk":false}},"tags":["prod","api","v2"]}}`,
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		diff, ok := audit.ChangesSince(earlier, later)
		if !ok || len(diff) == 0 {
			b.Fatalf("ChangesSince = %v, %v", diff, ok)
		}
	}
}
