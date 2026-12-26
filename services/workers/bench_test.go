package workers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkList1000Scripts(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, 1000)
	for i := range items {
		// Mix upper/lower case names in reverse order to exercise sorting.
		prefix := "worker"
		if i%2 == 0 {
			prefix = "Worker"
		}
		items[i] = map[string]any{
			"id":                 fmt.Sprintf("%s-%04d", prefix, 1000-i),
			"created_on":         ts,
			"modified_on":        ts,
			"handlers":           []string{"fetch", "scheduled"},
			"usage_model":        "standard",
			"compatibility_date": "2026-11-02",
			"last_deployed_from": "wrangler",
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
	client := workers.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := client.List(ctx, account)
		cancel()
		if err != nil || len(got) != 1000 {
			b.Fatalf("List = %d, %v", len(got), err)
		}
	}
}
