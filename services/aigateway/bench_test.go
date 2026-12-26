package aigateway_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkLogsPage50(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, 50)
	for i := range items {
		items[i] = map[string]any{
			"id":                  fmt.Sprintf("log-%04d", i),
			"created_at":          ts.Add(-time.Duration(i) * time.Second),
			"provider":            "openai",
			"model":               "gpt-4o-mini",
			"path":                "chat/completions",
			"success":             true,
			"cached":              i%4 == 0,
			"status_code":         200,
			"duration":            320 + i,
			"tokens_in":           1200,
			"tokens_out":          450,
			"cost":                0.00042,
			"metadata":            `{"env":"prod","tenant":"acme"}`,
			"collect_log_payload": i%3 != 0,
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
	client := aigateway.NewClient(s, cftest.AccountID)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Logs(ctx, "production", aigateway.LogQuery{})
		if err != nil || len(got.Logs) != 50 {
			b.Fatalf("Logs = %d, %v", len(got.Logs), err)
		}
	}
}
