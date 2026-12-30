package zones_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkList2000Zones(b *testing.B) {
	const total, perPage = 2000, 50
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		start := p * perPage
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := start + i
			items[i] = map[string]any{
				"id":           fmt.Sprintf("%032x", idx+1),
				"name":         fmt.Sprintf("site-%04d.example.com", idx),
				"status":       "active",
				"paused":       false,
				"type":         "full",
				"account":      map[string]any{"id": cftest.AccountID, "name": "Acme"},
				"plan":         map[string]any{"name": "Pro Website"},
				"name_servers": []string{"ns1.cloudflare.com", "ns2.cloudflare.com"},
				"created_on":   ts,
				"activated_on": ts,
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
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":41,"per_page":50,"count":0,"total_count":2000,"total_pages":40}}`)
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
	client := zones.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := client.List(ctx, cftest.AccountID)
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("List = %d, %v", len(got), err)
		}
	}
}

func BenchmarkZonesCertificates50(b *testing.B) {
	ts := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	items := make([]map[string]any, 50)
	for i := range items {
		items[i] = map[string]any{
			"id":                    fmt.Sprintf("pack-%03d", i),
			"type":                  "advanced",
			"status":                "active",
			"hosts":                 []string{"example.com", fmt.Sprintf("*.s%d.example.com", i)},
			"certificate_authority": "google",
			"validation_method":     "txt",
			"certificates": []map[string]any{
				{"issuer": "Google Trust Services", "expires_on": ts},
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":     true,
		"result":      items,
		"result_info": map[string]any{"page": 1, "per_page": 50, "count": 50, "total_count": 50, "total_pages": 1},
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
	client := zones.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Certificates(ctx, cftest.ZoneID)
		if err != nil || len(got) != 50 {
			b.Fatalf("Certificates = %d, %v", len(got), err)
		}
	}
}
