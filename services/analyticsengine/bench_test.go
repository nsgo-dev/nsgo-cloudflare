package analyticsengine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkAnalyticsEngineQuery1000(b *testing.B) {
	rows := make([]map[string]any, 1000)
	for i := range rows {
		rows[i] = map[string]any{
			"timestamp": "2026-12-01 09:30:00",
			"colo":      "NRT",
			"status":    200,
			"latency":   12.5 + float64(i%50)*0.1,
			"cached":    i%2 == 0,
			"path":      fmt.Sprintf("/api/v1/items/%d", i),
		}
	}
	payload, err := json.Marshal(map[string]any{
		"meta": []map[string]any{
			{"name": "timestamp", "type": "DateTime"},
			{"name": "colo", "type": "String"},
			{"name": "status", "type": "UInt16"},
			{"name": "latency", "type": "Float64"},
			{"name": "cached", "type": "Bool"},
			{"name": "path", "type": "String"},
		},
		"data": rows,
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
	c := analyticsengine.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Query(ctx, cftest.AccountID, "SELECT * FROM metrics LIMIT 1000")
		if err != nil || len(got.Rows) != 1000 {
			b.Fatalf("Query = %d, %v", len(got.Rows), err)
		}
	}
}
