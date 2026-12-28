package devices_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkDevicesPage50(b *testing.B) {
	const total = 50
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id":                   fmt.Sprintf("dev-%04d", i),
			"name":                 fmt.Sprintf("macbook-%04d", i),
			"device_type":          "mac",
			"os_version":           "15.2",
			"os_version_extra":     "(24C101)",
			"client_version":       "2026.11.0",
			"manufacturer":         "Apple Inc.",
			"model":                "MacBookPro18,2",
			"serial_number":        fmt.Sprintf("C02X%08d", i),
			"active_registrations": 1,
			"last_seen_at":         ts.Add(-time.Duration(i) * time.Minute),
			"created_at":           ts.Add(-30 * 24 * time.Hour),
			"last_seen_user": map[string]any{
				"email": fmt.Sprintf("user%03d@example.com", i),
				"name":  fmt.Sprintf("Engineer %03d", i),
			},
			"last_seen_registration": map[string]any{
				"policy": map[string]any{
					"name": "Engineering",
				},
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"cursor": "cur-50",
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
	c := devices.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := c.Devices(ctx, cftest.AccountID, devices.Query{}, "")
		if err != nil || len(page.Devices) != total {
			b.Fatalf("Devices = %d, %v", len(page.Devices), err)
		}
	}
}

func BenchmarkDevicesRegistrations200(b *testing.B) {
	const total, perPage = 200, 50
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			items[i] = map[string]any{
				"id":           fmt.Sprintf("reg-%04d", idx),
				"virtual_ipv4": fmt.Sprintf("100.96.%d.%d", idx/250, idx%250+1),
				"virtual_ipv6": fmt.Sprintf("fd01:db8::%x", idx+1),
				"last_seen_at": ts.Add(-time.Duration(idx) * time.Minute),
				"created_at":   ts.Add(-time.Duration(idx) * time.Hour),
				"user": map[string]any{
					"email": fmt.Sprintf("user%03d@example.com", idx),
					"name":  fmt.Sprintf("Engineer %03d", idx),
				},
				"policy": map[string]any{
					"name": "Engineering",
				},
			}
		}
		info := map[string]any{
			"count":       len(items),
			"total_count": total,
		}
		if p+1 < len(pages) {
			info["cursor"] = strconv.Itoa((p + 1) * perPage)
		}
		body, err := json.Marshal(map[string]any{
			"success":     true,
			"errors":      []any{},
			"messages":    []any{},
			"result":      items,
			"result_info": info,
		})
		if err != nil {
			b.Fatal(err)
		}
		pages[p] = body
	}
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"count":0}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			cur, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
			idx := cur / perPage
			data := empty
			if idx >= 0 && idx < len(pages) {
				data = pages[idx]
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	c := devices.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.Registrations(ctx, cftest.AccountID, "dev-1")
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("Registrations = %d, %v", len(got), err)
		}
	}
}
