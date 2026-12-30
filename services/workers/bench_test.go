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

func BenchmarkStoredLogs2000(b *testing.B) {
	const total = 2000
	events := make([]map[string]any, total)
	for i := range events {
		if i%3 == 0 {
			events[i] = map[string]any{
				"timestamp": float64(1764581400000 + i*10),
				"$metadata": map[string]any{
					"id":         fmt.Sprintf("ev-%06d", i),
					"requestId":  fmt.Sprintf("req-%06d", i),
					"rayId":      fmt.Sprintf("8f%014x-NRT", i),
					"service":    "acme-api",
					"level":      "info",
					"message":    fmt.Sprintf("GET https://api.example.com/v1/orders/%d", i),
					"type":       "cf-worker-event",
					"statusCode": 200,
				},
				"$workers": map[string]any{
					"eventType":     "fetch",
					"scriptName":    "acme-api",
					"outcome":       "ok",
					"cpuTimeMs":     1.4,
					"wallTimeMs":    18.2,
					"scriptVersion": map[string]any{"id": "ver-001"},
					"event": map[string]any{
						"request":  map[string]any{"method": "GET", "url": fmt.Sprintf("https://api.example.com/v1/orders/%d", i)},
						"response": map[string]any{"status": 200},
					},
				},
			}
		} else {
			events[i] = map[string]any{
				"timestamp": float64(1764581400000 + i*10),
				"source": map[string]any{
					"message": fmt.Sprintf("processed order %d", i),
					"level":   "info",
					"orderId": i,
					"region":  "nrt",
				},
				"$metadata": map[string]any{
					"id":        fmt.Sprintf("ev-%06d", i),
					"requestId": fmt.Sprintf("req-%06d", i-1),
					"service":   "acme-api",
					"level":     "info",
					"message":   fmt.Sprintf("processed order %d", i),
					"type":      "cf-worker",
				},
				"$workers": map[string]any{
					"eventType":  "fetch",
					"scriptName": "acme-api",
					"outcome":    "ok",
					"event": map[string]any{
						"request": map[string]any{"method": "GET", "url": "https://api.example.com/v1/orders"},
					},
				},
			}
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result": map[string]any{
			"events": map[string]any{
				"events": events,
			},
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
	client := workers.NewClient(s)
	q := workers.LogQuery{
		From:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		To:     time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		Script: "acme-api",
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.StoredLogs(ctx, account, q, total, "")
		if err != nil || len(got.Lines) != total {
			b.Fatalf("StoredLogs = %d, %v", len(got.Lines), err)
		}
	}
}

func BenchmarkWorkersSettings50Bindings(b *testing.B) {
	binds := make([]map[string]any, 50)
	for i := range binds {
		switch i % 5 {
		case 0:
			binds[i] = map[string]any{"name": fmt.Sprintf("KV_%02d", i), "type": "kv_namespace", "namespace_id": fmt.Sprintf("ns-%032x", i)}
		case 1:
			binds[i] = map[string]any{"name": fmt.Sprintf("DB_%02d", i), "type": "d1", "id": fmt.Sprintf("db-%032x", i)}
		case 2:
			binds[i] = map[string]any{"name": fmt.Sprintf("CFG_%02d", i), "type": "json", "json": map[string]any{"retries": 3, "region": "nrt"}}
		case 3:
			binds[i] = map[string]any{"name": fmt.Sprintf("SVC_%02d", i), "type": "service", "service": "auth-worker", "entrypoint": "AuthRPC"}
		default:
			binds[i] = map[string]any{"name": fmt.Sprintf("VAR_%02d", i), "type": "plain_text", "text": fmt.Sprintf("value-%d", i)}
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success": true,
		"result": map[string]any{
			"compatibility_date":  "2026-11-02",
			"compatibility_flags": []string{"nodejs_compat"},
			"usage_model":         "standard",
			"limits":              map[string]any{"cpu_ms": 50},
			"bindings":            binds,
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
	client := workers.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Settings(ctx, account, "acme-api")
		if err != nil || len(got.Bindings) != 50 {
			b.Fatalf("Settings = %d, %v", len(got.Bindings), err)
		}
	}
}

func BenchmarkWorkersSecrets100(b *testing.B) {
	items := make([]map[string]any, 100)
	for i := range items {
		items[i] = map[string]any{"name": fmt.Sprintf("SECRET_%03d", 100-i), "type": "secret_text"}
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
	client := workers.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Secrets(ctx, account, "acme-api")
		if err != nil || len(got) != 100 {
			b.Fatalf("Secrets = %d, %v", len(got), err)
		}
	}
}
