package tunnels_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkTunnelsList200(b *testing.B) {
	const total, perPage = 200, 100
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			items[i] = map[string]any{
				"id":         fmt.Sprintf("%08x-0000-4000-8000-%012x", idx+1, idx+1),
				"name":       fmt.Sprintf("tunnel-%04d", total-idx),
				"status":     "healthy",
				"config_src": "cloudflare",
				"created_at": ts,
				"connections": []map[string]any{
					{"client_id": fmt.Sprintf("c-%d-a", idx), "colo_name": "NRT"},
					{"client_id": fmt.Sprintf("c-%d-a", idx), "colo_name": "KIX"},
					{"client_id": fmt.Sprintf("c-%d-b", idx), "colo_name": "NRT"},
				},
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
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":3,"per_page":100,"count":0,"total_count":200,"total_pages":2}}`)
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
	c := tunnels.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.List(ctx, cftest.AccountID)
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("List = %d, %v", len(got), err)
		}
	}
}

func BenchmarkTunnelsPrivateRoutes1000(b *testing.B) {
	const numNet, numHost = 800, 200
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	netItems := make([]map[string]any, numNet)
	for i := range netItems {
		netItems[i] = map[string]any{
			"id":                   fmt.Sprintf("net-%04d", i),
			"network":              fmt.Sprintf("10.%d.%d.0/24", (numNet-i)/256, (numNet-i)%256),
			"virtual_network_id":   "vn-1",
			"virtual_network_name": "default",
			"comment":              "Office subnet",
			"created_at":           ts,
		}
	}
	hostItems := make([]map[string]any, numHost)
	for i := range hostItems {
		hostItems[i] = map[string]any{
			"id":         fmt.Sprintf("host-%04d", i),
			"hostname":   fmt.Sprintf("svc-%04d.internal.example.com", numHost-i),
			"match_type": "exact",
			"comment":    "Internal app",
			"created_at": ts,
		}
	}
	netPayload, err := json.Marshal(map[string]any{
		"success":     true,
		"errors":      []any{},
		"messages":    []any{},
		"result":      netItems,
		"result_info": map[string]any{"page": 1, "per_page": 1000, "count": numNet, "total_count": numNet, "total_pages": 1},
	})
	if err != nil {
		b.Fatal(err)
	}
	hostPayload, err := json.Marshal(map[string]any{
		"success":     true,
		"errors":      []any{},
		"messages":    []any{},
		"result":      hostItems,
		"result_info": map[string]any{"page": 1, "per_page": 1000, "count": numHost, "total_count": numHost, "total_pages": 1},
	})
	if err != nil {
		b.Fatal(err)
	}
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":2,"per_page":1000,"count":0,"total_pages":1}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			data := empty
			if p <= 1 {
				if strings.Contains(r.URL.Path, "hostname") {
					data = hostPayload
				} else {
					data = netPayload
				}
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	c := tunnels.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.PrivateRoutes(ctx, cftest.AccountID, "tun-1")
		cancel()
		if err != nil || len(got) != numNet+numHost {
			b.Fatalf("PrivateRoutes = %d, %v", len(got), err)
		}
	}
}

func BenchmarkTunnelsParseLines50(b *testing.B) {
	logs := make([]map[string]any, 50)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	for i := range logs {
		logs[i] = map[string]any{
			"time":    ts,
			"level":   "info",
			"event":   "http",
			"message": fmt.Sprintf("GET https://api.example.com/v1/items/%d", i),
			"fields": map[string]any{
				"connIndex":  i % 4,
				"originURL":  "http://127.0.0.1:8080",
				"statusCode": 200,
				"tls":        true,
				"meta":       map[string]any{"colo": "NRT", "attempt": 1},
			},
		}
	}
	msg, err := json.Marshal(map[string]any{"type": "logs", "logs": logs})
	if err != nil {
		b.Fatal(err)
	}
	payload := string(msg)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got := tunnels.ParseLines(payload)
		if len(got) != 50 {
			b.Fatalf("ParseLines = %d", len(got))
		}
	}
}

func BenchmarkTunnelsZoneOf200(b *testing.B) {
	list := make([]tunnels.Zone, 200)
	for i := range list {
		list[i] = tunnels.Zone{ID: fmt.Sprintf("z-%03d", i), Name: fmt.Sprintf("site-%03d.example.com", i)}
	}
	list[199] = tunnels.Zone{ID: "z-best", Name: "prod.site-150.example.com"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		z, ok := tunnels.ZoneOf(list, "api.prod.site-150.example.com")
		if !ok || z.ID != "z-best" {
			b.Fatalf("ZoneOf = %+v, %v", z, ok)
		}
	}
}
