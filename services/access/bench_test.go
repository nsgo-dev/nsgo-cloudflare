package access_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkApps200(b *testing.B) {
	const total, perPage = 200, 100
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		start := p * perPage
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := start + i
			items[i] = map[string]any{
				"id":                        fmt.Sprintf("%032x", idx+1),
				"name":                      fmt.Sprintf("App %03d", idx),
				"type":                      "self_hosted",
				"domain":                    fmt.Sprintf("app-%03d.example.com", idx),
				"aud":                       fmt.Sprintf("aud-%03d", idx),
				"session_duration":          "24h",
				"app_launcher_visible":      true,
				"auto_redirect_to_identity": false,
				"allowed_idps":              []string{"idp-1"},
				"destinations": []map[string]any{
					{"type": "public", "uri": fmt.Sprintf("app-%03d.example.com", idx)},
				},
				"policies": []map[string]any{
					{"id": "pol-1", "name": "Engineering", "decision": "allow", "precedence": 1, "include": []map[string]any{{"email_domain": map[string]any{"domain": "example.com"}}}},
				},
				"created_at": ts,
				"updated_at": ts,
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
	c := access.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.Apps(ctx, cftest.AccountID)
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("Apps = %d, %v", len(got), err)
		}
	}
}
