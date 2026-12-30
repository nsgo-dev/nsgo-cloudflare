package customhostnames_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkCustomHostnamesList50(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	exp := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	items := make([]map[string]any, 50)
	for i := range items {
		items[i] = map[string]any{
			"id":                   fmt.Sprintf("ch-%04d", i),
			"hostname":             fmt.Sprintf("shop-%03d.customer.example", i),
			"status":               "active",
			"created_at":           ts,
			"custom_origin_server": "origin.example.com",
			"ownership_verification": map[string]any{
				"type": "txt", "name": "_cf-custom-hostname", "value": "tok",
			},
			"ssl": map[string]any{
				"id":                    fmt.Sprintf("ssl-%04d", i),
				"status":                "active",
				"method":                "txt",
				"certificate_authority": "google",
				"expires_on":            exp,
				"settings":              map[string]any{"min_tls_version": "1.2"},
				"validation_records":    []map[string]any{{"txt_name": "_acme", "txt_value": "val"}},
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":     true,
		"result":      items,
		"result_info": map[string]any{"page": 1, "per_page": 50, "count": 50, "total_count": 50},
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
	c := customhostnames.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.List(ctx, cftest.ZoneID, "", 1)
		if err != nil || len(got.Hostnames) != 50 {
			b.Fatalf("List = %d, %v", len(got.Hostnames), err)
		}
	}
}
