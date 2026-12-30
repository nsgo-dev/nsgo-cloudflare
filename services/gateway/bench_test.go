package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkGatewayPolicies200(b *testing.B) {
	const total = 200
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id":          fmt.Sprintf("%032x", i+1),
			"name":        fmt.Sprintf("DNS Policy %03d", i),
			"description": "Enforce corporate DNS filtering",
			"filters":     []string{"dns"},
			"action":      "block",
			"enabled":     true,
			"precedence":  int64((total - i) * 100),
			"traffic":     `any(dns.security_category[*] in {80 83 117})`,
			"identity":    `identity.email matches "@example.com$"`,
			"read_only":   false,
			"rule_settings": map[string]any{
				"block_page_enabled": true,
				"block_reason":       "Blocked by security policy",
			},
			"created_at": ts,
			"updated_at": ts,
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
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
	c := gateway.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Policies(ctx, cftest.AccountID)
		if err != nil || len(got) != total {
			b.Fatalf("Policies = %d, %v", len(got), err)
		}
	}
}

func BenchmarkGatewayListItems1000(b *testing.B) {
	const total, perPage = 1000, 100
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			items[i] = map[string]any{
				"value":       fmt.Sprintf("blocked-%04d.example.net", total-idx),
				"description": fmt.Sprintf("Threat feed entry %d", idx),
				"created_at":  ts,
			}
		}
		body, err := json.Marshal(map[string]any{
			"success":  true,
			"errors":   []any{},
			"messages": []any{},
			"result":   items,
			"result_info": map[string]any{
				"page":        p + 1,
				"per_page":    perPage,
				"count":       len(items),
				"total_count": total,
				"total_pages": len(pages),
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		pages[p] = body
	}
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":11,"per_page":100,"count":0,"total_count":1000,"total_pages":10}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if p < 1 {
				p = 1
			}
			data := empty
			if p <= len(pages) {
				data = pages[p-1]
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	c := gateway.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.Items(ctx, cftest.AccountID, "list-1")
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("Items = %d, %v", len(got), err)
		}
	}
}

func BenchmarkGatewayCatalogApps500(b *testing.B) {
	items := make([]map[string]any, 500)
	for i := range items {
		if i < 20 {
			items[i] = map[string]any{"id": i + 1, "name": fmt.Sprintf("Type %02d", 20-i)}
		} else {
			items[i] = map[string]any{"id": i + 100, "name": fmt.Sprintf("App %03d", 500-i), "application_type_id": (i % 20) + 1}
		}
	}
	payload, err := json.Marshal(map[string]any{"success": true, "result": items})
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
	c := gateway.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Apps(ctx, cftest.AccountID)
		if err != nil || len(got.Apps) != 480 || len(got.Types) != 20 {
			b.Fatalf("Apps = %d/%d, %v", len(got.Apps), len(got.Types), err)
		}
	}
}
