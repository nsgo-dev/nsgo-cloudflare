package d1_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func d1QueryPayload(numRows int) []byte {
	rows := make([][]any, numRows)
	for i := range rows {
		var note any = fmt.Sprintf("Customer note #%d for order", i)
		if i%5 == 0 {
			note = nil
		}
		rows[i] = []any{
			i + 1,
			fmt.Sprintf("user-%05d@example.com", i),
			fmt.Sprintf("User %05d", i),
			float64(i)*1.25 + 0.5,
			i%2 == 0,
			note,
			"2026-12-01T09:30:00Z",
			[]int{0xde, 0xad, 0xbe, 0xef},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result": []map[string]any{{
			"success": true,
			"results": map[string]any{
				"columns": []string{"id", "email", "name", "balance", "active", "note", "created_at", "token"},
				"rows":    rows,
			},
			"meta": map[string]any{
				"changed_db":   false,
				"changes":      0,
				"duration":     3.42,
				"rows_read":    numRows,
				"rows_written": 0,
			},
		}},
	})
	if err != nil {
		panic(err)
	}
	return payload
}

func BenchmarkD1Query1000Rows(b *testing.B) {
	payload := d1QueryPayload(1000)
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
	c := d1.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := c.Query(ctx, cftest.AccountID, cftest.D1DatabaseID, "SELECT * FROM users")
		if err != nil || len(res.Rows) != 1000 {
			b.Fatalf("Query = %d, %v", len(res.Rows), err)
		}
	}
}

func BenchmarkD1ResultDecode1000Rows(b *testing.B) {
	payload := d1QueryPayload(1000)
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
	c := d1.NewClient(s)
	res, err := c.Query(context.Background(), cftest.AccountID, cftest.D1DatabaseID, "SELECT * FROM users")
	if err != nil || len(res.Rows) != 1000 {
		b.Fatalf("Query = %d, %v", len(res.Rows), err)
	}
	type userRow struct {
		ID        int64   `json:"id"`
		Email     string  `json:"email"`
		Name      string  `json:"name"`
		Balance   float64 `json:"balance"`
		Active    int     `json:"active"`
		Note      *string `json:"note"`
		CreatedAt string  `json:"created_at"`
		Token     []byte  `json:"token"`
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var out []userRow
		if err := res.Decode(&out); err != nil || len(out) != 1000 {
			b.Fatalf("Decode = %d, %v", len(out), err)
		}
	}
}

func BenchmarkD1List500Databases(b *testing.B) {
	const total, perPage = 500, 100
	pages := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			items[i] = map[string]any{
				"uuid":         fmt.Sprintf("%08x-0000-4000-8000-%012x", idx+1, idx+1),
				"name":         fmt.Sprintf("db-%04d", total-idx),
				"version":      "production",
				"file_size":    float64(1024 * (idx + 1)),
				"created_at":   ts,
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
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":6,"per_page":100,"count":0,"total_count":500,"total_pages":5}}`)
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
	c := d1.NewClient(s)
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
