package kv_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkKVNamespaces200(b *testing.B) {
	const total, perPage = 200, 100
	pages := make([][]byte, total/perPage)
	for p := range pages {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			items[i] = map[string]any{
				"id":           fmt.Sprintf("%032x", idx+1),
				"title":        fmt.Sprintf("ns-%04d", total-idx),
				"jurisdiction": "eu",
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
	c := kv.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := c.Namespaces(ctx, cftest.AccountID)
		cancel()
		if err != nil || len(got) != total {
			b.Fatalf("Namespaces = %d, %v", len(got), err)
		}
	}
}

func BenchmarkKVPutAll1000(b *testing.B) {
	entries := make([]kv.Entry, 1000)
	for i := range entries {
		entries[i] = kv.Entry{
			Key:   kv.Key{Name: fmt.Sprintf("key:%04d", i), Metadata: json.RawMessage(`{"env":"prod"}`)},
			Value: []byte(fmt.Sprintf("value-payload-%04d", i)),
			TTL:   10 * time.Minute,
		}
	}
	seq := iter.Seq2[kv.Entry, error](func(yield func(kv.Entry, error) bool) {
		for _, e := range entries {
			if !yield(e, nil) {
				return
			}
		}
	})
	respBody := []byte(`{"success":true,"errors":[],"messages":[],"result":{"successful_key_count":1000,"unsuccessful_keys":[]}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, r.Body)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(respBody)),
				Request:    r,
			}, nil
		})},
	})
	c := kv.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.PutAll(ctx, cftest.AccountID, "ns1", seq, nil)
		if err != nil || len(got.Keys) != 1000 {
			b.Fatalf("PutAll = %d, %v", len(got.Keys), err)
		}
	}
}
