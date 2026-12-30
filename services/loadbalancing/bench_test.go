package loadbalancing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkLoadBalancingPools100(b *testing.B) {
	items := make([]map[string]any, 100)
	for i := range items {
		items[i] = map[string]any{
			"id":              fmt.Sprintf("pool-%03d", i),
			"name":            fmt.Sprintf("pool-%03d", 100-i),
			"description":     "Regional origin pool",
			"enabled":         true,
			"minimum_origins": 1,
			"monitor":         "mon-1",
			"check_regions":   []string{"WNAM", "WEU", "NEAS"},
			"origin_steering": map[string]any{"policy": "random"},
			"origins": []map[string]any{
				{"name": "primary", "address": fmt.Sprintf("192.0.2.%d", (i%200)+1), "port": 443, "enabled": true, "weight": 1.0, "header": map[string]any{"Host": []string{"api.example.com"}}},
				{"name": "backup", "address": fmt.Sprintf("198.51.100.%d", (i%200)+1), "port": 443, "enabled": true, "weight": 0.5},
			},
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
	c := loadbalancing.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Pools(ctx, cftest.AccountID)
		if err != nil || len(got) != 100 {
			b.Fatalf("Pools = %d, %v", len(got), err)
		}
	}
}
