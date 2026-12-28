package r2_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkR2Objects1000(b *testing.B) {
	const total = 1000
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"key":           fmt.Sprintf("assets/2026/12/file-%05d.png", i),
			"size":          1024 * (i + 1),
			"etag":          fmt.Sprintf(`"%032x"`, i+1),
			"last_modified": ts,
			"storage_class": "Standard",
			"http_metadata": map[string]any{"contentType": "image/png"},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"cursor":       "next-1000",
			"delimited":    []string{"assets/2026/11/", "assets/2026/12/"},
			"is_truncated": true,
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
	c := r2.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Objects(ctx, cftest.AccountID, r2.Ref{Name: "acme-assets"}, r2.Query{Delimiter: "/"})
		if err != nil || len(got.Objects) != total {
			b.Fatalf("Objects = %d, %v", len(got.Objects), err)
		}
	}
}
