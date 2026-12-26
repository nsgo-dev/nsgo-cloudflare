package dns_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func makeDNSRecords(n int) []map[string]any {
	types := []string{"A", "AAAA", "CNAME", "TXT", "A", "A", "CNAME", "TXT", "NS", "MX"}
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, n)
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
		} else if typ == "TXT" {
			m["content"] = fmt.Sprintf("v=spf1 ip4:192.0.2.%d ~all", (i%250)+1)
		}
		items[i] = m
	}
	return items
}

func BenchmarkList2000Records(b *testing.B) {
	items := makeDNSRecords(2000)
	page1, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result":   items,
		"result_info": map[string]any{
			"page":        1,
			"per_page":    5000,
			"count":       len(items),
			"total_count": len(items),
			"total_pages": 1,
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":2,"per_page":5000,"count":0,"total_count":2000,"total_pages":1}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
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
	client := dns.NewClient(s)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ctx, cancel := context.WithCancel(context.Background())
		got, err := client.List(ctx, cftest.ZoneID)
		cancel()
		if err != nil || len(got) != 2000 {
			b.Fatalf("List = %d, %v", len(got), err)
		}
	}
}

func BenchmarkViewFilter2000Records(b *testing.B) {
	items := makeDNSRecords(2000)
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, items)
	})
	app := nsgotest.Start(b, func(*core.Scope) core.Node {
		return dns.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(960, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitUntil(10*time.Second, func() bool { return len(app.Query("id:record >> role:button")) > 0 })
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Type("id:search", "1999")
		app.Clear("id:search")
	}
}
