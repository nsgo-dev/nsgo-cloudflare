package durableobjects_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkDOObjects5000(b *testing.B) {
	const total = 5000
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id":            fmt.Sprintf("%064x", i+1),
			"hasStoredData": i%3 != 0,
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"cursor": "next-5000",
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
	c := durableobjects.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := c.Objects(ctx, cftest.AccountID, "ns-1", "", total)
		if err != nil || len(page.Objects) != total || page.Cursor != "next-5000" {
			b.Fatalf("Objects = %d, %q, %v", len(page.Objects), page.Cursor, err)
		}
	}
}
