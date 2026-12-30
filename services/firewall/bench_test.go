package firewall_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkFirewallManagedRulesOf200(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	rules := make([]map[string]any, 200)
	for i := range rules {
		rules[i] = map[string]any{
			"id":              fmt.Sprintf("rule-%04d", i),
			"description":     fmt.Sprintf("SQL injection rule %d", i),
			"action":          "block",
			"enabled":         true,
			"last_updated":    ts,
			"categories":      []string{"paranoia-level-1", "sqli"},
			"score_threshold": 40,
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success": true,
		"result":  map[string]any{"id": "rs-managed", "rules": rules},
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
	c := firewall.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.RulesOf(ctx, cftest.ZoneID, "rs-managed")
		if err != nil || len(got) != 200 {
			b.Fatalf("RulesOf = %d, %v", len(got), err)
		}
	}
}

func BenchmarkFirewallManaged20Sets(b *testing.B) {
	sets := make([]map[string]any, 20)
	for i := range sets {
		sets[i] = map[string]any{
			"id":          fmt.Sprintf("set-%02d", i),
			"name":        fmt.Sprintf("Managed Set %02d", i),
			"description": "Cloudflare managed ruleset",
			"kind":        "managed",
			"phase":       "http_request_firewall_managed",
		}
	}
	entryPayload, err := json.Marshal(map[string]any{
		"success": true,
		"result": map[string]any{
			"id": "entry-1",
			"rules": []map[string]any{
				{
					"id":          "r-1",
					"action":      "execute",
					"enabled":     true,
					"expression":  "true",
					"description": "Managed Set 00",
					"action_parameters": map[string]any{
						"id": "set-00",
					},
				},
			},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	listPayload, err := json.Marshal(map[string]any{"success": true, "result": sets})
	if err != nil {
		b.Fatal(err)
	}
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			data := listPayload
			if strings.Contains(r.URL.Path, "/entrypoint") {
				data = entryPayload
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	c := firewall.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Managed(ctx, cftest.ZoneID)
		if err != nil || len(got.Sets) != 20 {
			b.Fatalf("Managed = %d, %v", len(got.Sets), err)
		}
	}
}
