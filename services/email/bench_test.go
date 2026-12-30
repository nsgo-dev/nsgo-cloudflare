package email_test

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

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkEmailRules100(b *testing.B) {
	pages := make([][]byte, 2)
	for p := range pages {
		items := make([]map[string]any, 50)
		for i := range items {
			idx := p*50 + i
			items[i] = map[string]any{
				"id":       fmt.Sprintf("rule-%03d", idx),
				"name":     fmt.Sprintf("Forward %03d", idx),
				"enabled":  true,
				"priority": idx,
				"matchers": []map[string]any{{"type": "literal", "field": "to", "value": fmt.Sprintf("alias%d@example.com", idx)}},
				"actions":  []map[string]any{{"type": "forward", "value": []string{"team@example.org"}}},
			}
		}
		body, err := json.Marshal(map[string]any{
			"success":     true,
			"result":      items,
			"result_info": map[string]any{"page": p + 1, "per_page": 50, "count": 50, "total_count": 100, "total_pages": 2},
		})
		if err != nil {
			b.Fatal(err)
		}
		pages[p] = body
	}
	catchAll := []byte(`{"success":true,"result":{"id":"catch-all","name":"catch-all","enabled":true,"matchers":[{"type":"all"}],"actions":[{"type":"drop"}]}}`)
	empty := []byte(`{"success":true,"result":[],"result_info":{"page":3,"per_page":50,"count":0,"total_count":100,"total_pages":2}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			data := empty
			if strings.HasSuffix(r.URL.Path, "/catch_all") {
				data = catchAll
			} else {
				p, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if p < 1 {
					p = 1
				}
				if p <= len(pages) {
					data = pages[p-1]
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
	c := email.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Rules(ctx, cftest.ZoneID)
		if err != nil || len(got.List) != 100 {
			b.Fatalf("Rules = %d, %v", len(got.List), err)
		}
	}
}
