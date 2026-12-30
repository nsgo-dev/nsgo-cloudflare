package session_test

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

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func dnsRecordsPayload(n int) []byte {
	types := []string{"A", "AAAA", "CNAME", "TXT", "A", "A", "CNAME", "TXT", "NS", "MX"}
	items := make([]map[string]any, n)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for i := range items {
		typ := types[i%len(types)]
		m := map[string]any{
			"id":          fmt.Sprintf("%032x", i+1),
			"type":        typ,
			"name":        fmt.Sprintf("host-%04d.example.com", i),
			"content":     fmt.Sprintf("192.0.2.%d", (i%250)+1),
			"proxied":     typ == "A" || typ == "AAAA" || typ == "CNAME",
			"proxiable":   typ == "A" || typ == "AAAA" || typ == "CNAME",
			"ttl":         1,
			"created_on":  ts,
			"modified_on": ts,
			"comment":     "",
			"tags":        []string{},
			"settings":    map[string]any{},
			"meta":        map[string]any{},
		}
		if typ == "MX" {
			m["content"] = fmt.Sprintf("mail-%02d.example.com", i%20)
			m["priority"] = 10
		}
		items[i] = m
	}
	body, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"page":        1,
			"per_page":    n,
			"count":       n,
			"total_count": n,
			"total_pages": 1,
		},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func paginatedZonesPayloads(total, perPage int) [][]byte {
	pages := (total + perPage - 1) / perPage
	out := make([][]byte, pages)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pages {
		start := p * perPage
		end := min(start+perPage, total)
		items := make([]map[string]any, end-start)
		for i := start; i < end; i++ {
			items[i-start] = map[string]any{
				"id":           fmt.Sprintf("%032x", i+1),
				"name":         fmt.Sprintf("site-%04d.example.com", i),
				"status":       "active",
				"paused":       false,
				"type":         "full",
				"account":      map[string]any{"id": "acct1", "name": "Acme"},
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
				"total_pages": pages,
			},
		})
		if err != nil {
			panic(err)
		}
		out[p] = body
	}
	return out
}

func BenchmarkAllDNSRecords2000(b *testing.B) {
	page1 := dnsRecordsPayload(2000)
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":2,"per_page":5000,"count":0,"total_count":2000,"total_pages":1}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			data := page1
			if p := r.URL.Query().Get("page"); p != "" && p != "1" {
				data = empty
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	svc := cfdns.NewRecordService(s.Options()...)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := session.All(ctx, svc.ListAutoPaging(ctx, cfdns.RecordListParams{
			ZoneID:  cloudflare.F("z1"),
			PerPage: cloudflare.F(5000.0),
		}))
		cancel()
		if err != nil || len(got) != 2000 {
			b.Fatalf("All = %d, %v", len(got), err)
		}
	}
}

func BenchmarkAllZonesPaginated2000(b *testing.B) {
	pages := paginatedZonesPayloads(2000, 50)
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":41,"per_page":50,"count":0,"total_count":2000,"total_pages":40}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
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
	svc := cfzones.NewZoneService(s.Options()...)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := session.All(ctx, svc.ListAutoPaging(ctx, cfzones.ZoneListParams{
			PerPage: cloudflare.F(50.0),
		}))
		cancel()
		if err != nil || len(got) != 2000 {
			b.Fatalf("All = %d, %v", len(got), err)
		}
	}
}

func BenchmarkSessionJSONLarge(b *testing.B) {
	payload := dnsRecordsPayload(2000)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	type item struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Name    string `json:"name"`
		Content string `json:"content"`
		TTL     int    `json:"ttl"`
		Proxied bool   `json:"proxied"`
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var out []item
		if err := s.JSON(ctx, http.MethodGet, "zones/z1/dns_records", nil, nil, &out); err != nil || len(out) != 2000 {
			b.Fatalf("JSON = %d, %v", len(out), err)
		}
	}
}

func BenchmarkSessionReadNilLarge(b *testing.B) {
	payload := dnsRecordsPayload(500)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := s.JSON(ctx, http.MethodDelete, "zones/z1/rulesets/r1", nil, nil, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionGraphQLLarge(b *testing.B) {
	groups := make([]map[string]any, 200)
	ts := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := range groups {
		groups[i] = map[string]any{
			"max": map[string]any{
				"objectCount":  10000 + i,
				"payloadSize":  1048576 * (i + 1),
				"metadataSize": 4096 * (i + 1),
			},
			"dimensions": map[string]any{
				"datetime":     ts.Add(-time.Duration(i) * time.Hour).Format(time.RFC3339),
				"storageClass": "Standard",
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"viewer": map[string]any{
				"accounts": []map[string]any{{
					"r2StorageAdaptiveGroups": groups,
				}},
			},
		},
		"errors": nil,
	})
	if err != nil {
		b.Fatal(err)
	}
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json; charset=utf-8"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	type gqlOut struct {
		Viewer struct {
			Accounts []struct {
				Groups []struct {
					Max struct {
						Objects  int64 `json:"objectCount"`
						Payload  int64 `json:"payloadSize"`
						Metadata int64 `json:"metadataSize"`
					} `json:"max"`
					Dimensions struct {
						Time  time.Time `json:"datetime"`
						Class string    `json:"storageClass"`
					} `json:"dimensions"`
				} `json:"r2StorageAdaptiveGroups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	ctx := context.Background()
	vars := map[string]any{"account": "acc1", "bucket": "assets", "since": "2026-11-30T00:00:00Z", "until": "2026-12-01T00:00:00Z"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var out gqlOut
		if err := s.GraphQL(ctx, "query($account: string!) { viewer { accounts { r2StorageAdaptiveGroups { max { objectCount } } } } }", vars, &out); err != nil {
			b.Fatal(err)
		}
		if len(out.Viewer.Accounts) != 1 || len(out.Viewer.Accounts[0].Groups) != 200 {
			b.Fatalf("unexpected groups: %+v", out)
		}
	}
}

func BenchmarkSessionCheckedWithOnRequest(b *testing.B) {
	payload := []byte(`{"success":true,"errors":[],"messages":[],"result":[{"id":"a1","name":"Acme"}],"result_info":{"page":1,"per_page":50,"count":1,"total_count":1,"total_pages":1}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		OnRequest: func(session.Request) {},
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json; charset=utf-8"}, "Cf-Ray": {"8f1234567890abcd-NRT"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := s.Accounts(ctx)
		if err != nil || len(got) != 1 {
			b.Fatalf("Accounts = %d, %v", len(got), err)
		}
	}
}

func BenchmarkSessionReadOnlySQL(b *testing.B) {
	okPayload := []byte(`{"success":true,"result":[{"results":[]}]}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(okPayload)),
				Request:    r,
			}, nil
		})},
	})
	in := map[string]any{
		"sql": "/* fetch recent orders */ SELECT id, status, total FROM orders WHERE region = 'ap-northeast-1' AND status != 'cancelled' -- ignore cancelled\nORDER BY created_at DESC LIMIT 100;",
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := s.JSON(ctx, http.MethodPost, "accounts/a1/d1/database/db1/query", nil, in, nil); err != nil {
			b.Fatal(err)
		}
	}
}
