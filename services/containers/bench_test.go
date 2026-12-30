package containers_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkContainersApplications100(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, 100)
	for i := range items {
		items[i] = map[string]any{
			"id":                fmt.Sprintf("app-%03d", i),
			"name":              fmt.Sprintf("container-%03d", 100-i),
			"scheduling_policy": "default",
			"created_at":        ts,
			"updated_at":        ts,
			"max_instances":     10,
			"version":           3,
			"configuration": map[string]any{
				"image":         "registry.example.com/app:v3",
				"instance_type": "standard-1",
				"vcpu":          1.0,
				"memory_mib":    512,
				"disk":          map[string]any{"size_mb": 2000},
			},
			"health": map[string]any{
				"summary":   "healthy",
				"instances": map[string]any{"active": 4, "assigned": 0},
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
	c := containers.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Applications(ctx, cftest.AccountID)
		if err != nil || len(got) != 100 {
			b.Fatalf("Applications = %d, %v", len(got), err)
		}
	}
}
