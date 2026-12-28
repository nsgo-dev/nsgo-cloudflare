package lists_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkListsItems500(b *testing.B) {
	const total = 500
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id":          fmt.Sprintf("%032x", i+1),
			"comment":     fmt.Sprintf("Redirect rule %d", i),
			"modified_on": ts,
			"redirect": map[string]any{
				"source_url":            fmt.Sprintf("old-%04d.example.com/path", i),
				"target_url":            fmt.Sprintf("https://example.com/new/%04d", i),
				"status_code":           301,
				"preserve_query_string": true,
				"include_subdomains":    i%2 == 0,
				"subpath_matching":      true,
				"preserve_path_suffix":  true,
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"cursors": map[string]any{"after": "cur-500"},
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
	c := lists.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := c.Items(ctx, cftest.AccountID, "list-1", lists.Query{})
		if err != nil || len(page.Items) != total {
			b.Fatalf("Items = %d, %v", len(page.Items), err)
		}
	}
}

func BenchmarkLists200(b *testing.B) {
	const total = 200
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = map[string]any{
			"id":                      fmt.Sprintf("%032x", i+1),
			"name":                    fmt.Sprintf("list_%04d", total-i),
			"kind":                    "ip",
			"description":             fmt.Sprintf("Blocklist %d", i),
			"num_items":               100 + i,
			"num_referencing_filters": 2,
			"created_on":              ts,
			"modified_on":             ts,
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
	c := lists.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Lists(ctx, cftest.AccountID)
		if err != nil || len(got) != total {
			b.Fatalf("Lists = %d, %v", len(got), err)
		}
	}
}
