package queues_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkQueuesSubscriptions100(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	items := make([]map[string]any, 100)
	for i := range items {
		items[i] = map[string]any{
			"id":          fmt.Sprintf("sub-%03d", i),
			"name":        fmt.Sprintf("subscription-%03d", 100-i),
			"enabled":     true,
			"events":      []string{"build.started", "build.succeeded", "build.failed"},
			"created_at":  ts,
			"modified_at": ts,
			"source":      map[string]any{"type": "workersBuilds.worker", "worker_name": fmt.Sprintf("worker-%03d", i)},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":     true,
		"result":      items,
		"result_info": map[string]any{"page": 1, "per_page": 100, "count": 100, "total_count": 100, "total_pages": 1},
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
	c := queues.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Subscriptions(ctx, cftest.AccountID, "q1")
		if err != nil || len(got) != 100 {
			b.Fatalf("Subscriptions = %d, %v", len(got), err)
		}
	}
}
