package pages_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func sampleDeployment(idx int, ts time.Time) map[string]any {
	return map[string]any{
		"id":             fmt.Sprintf("dep-%04d", idx),
		"short_id":       fmt.Sprintf("%08x", idx+1),
		"environment":    "production",
		"url":            fmt.Sprintf("https://%08x.acme-docs.pages.dev", idx+1),
		"aliases":        []string{"https://acme-docs.pages.dev"},
		"created_on":     ts,
		"is_skipped":     false,
		"uses_functions": true,
		"deployment_trigger": map[string]any{
			"type": "github:push",
			"metadata": map[string]any{
				"branch":         "main",
				"commit_hash":    fmt.Sprintf("%040x", idx+1),
				"commit_message": "Deploy updated documentation",
			},
		},
		"latest_stage": map[string]any{
			"name":       "deploy",
			"status":     "success",
			"started_on": ts,
			"ended_on":   ts.Add(20 * time.Second),
		},
		"stages": []map[string]any{
			{"name": "queued", "status": "success", "started_on": ts, "ended_on": ts.Add(time.Second)},
			{"name": "initialize", "status": "success", "started_on": ts.Add(time.Second), "ended_on": ts.Add(3 * time.Second)},
			{"name": "clone_repo", "status": "success", "started_on": ts.Add(3 * time.Second), "ended_on": ts.Add(6 * time.Second)},
			{"name": "build", "status": "success", "started_on": ts.Add(6 * time.Second), "ended_on": ts.Add(15 * time.Second)},
			{"name": "deploy", "status": "success", "started_on": ts.Add(15 * time.Second), "ended_on": ts.Add(20 * time.Second)},
		},
	}
}

func BenchmarkPagesProjects50(b *testing.B) {
	const total, perPage = 50, 10
	pagesData := make([][]byte, total/perPage)
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	for p := range pagesData {
		items := make([]map[string]any, perPage)
		for i := range items {
			idx := p*perPage + i
			dep := sampleDeployment(idx, ts)
			items[i] = map[string]any{
				"id":                fmt.Sprintf("proj-%04d", idx),
				"name":              fmt.Sprintf("site-%04d", total-idx),
				"subdomain":         fmt.Sprintf("site-%04d.pages.dev", total-idx),
				"domains":           []string{fmt.Sprintf("site-%04d.pages.dev", total-idx), fmt.Sprintf("site-%04d.example.com", total-idx)},
				"created_on":        ts,
				"production_branch": "main",
				"build_config": map[string]any{
					"build_command":   "npm run build",
					"destination_dir": "dist",
					"root_dir":        "web",
					"build_caching":   true,
				},
				"source": map[string]any{
					"type": "github",
					"config": map[string]any{
						"owner":                          "acme",
						"repo_name":                      fmt.Sprintf("site-%04d", idx),
						"production_branch":              "main",
						"production_deployments_enabled": true,
						"preview_deployment_setting":     "all",
						"pr_comments_enabled":            true,
					},
				},
				"latest_deployment":    dep,
				"canonical_deployment": dep,
				"deployment_configs": map[string]any{
					"production": map[string]any{
						"compatibility_date":  "2026-11-01",
						"compatibility_flags": []string{"nodejs_compat"},
						"env_vars": map[string]any{
							"NODE_ENV": map[string]any{"type": "plain_text", "value": "production"},
							"API_KEY":  map[string]any{"type": "secret_text", "value": ""},
						},
						"kv_namespaces": map[string]any{
							"CACHE": map[string]any{"namespace_id": "kv-1"},
						},
					},
					"preview": map[string]any{
						"compatibility_date": "2026-11-01",
						"env_vars": map[string]any{
							"NODE_ENV": map[string]any{"type": "plain_text", "value": "preview"},
						},
					},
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
				"total_pages": len(pagesData),
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		pagesData[p] = body
	}
	empty := []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"page":6,"per_page":10,"count":0,"total_count":50,"total_pages":5}}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if p < 1 {
				p = 1
			}
			data := empty
			if p <= len(pagesData) {
				data = pagesData[p-1]
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	c := pages.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := c.Projects(ctx, cftest.AccountID)
		if err != nil || len(got) != total {
			b.Fatalf("Projects = %d, %v", len(got), err)
		}
	}
}

func BenchmarkPagesDeployments25(b *testing.B) {
	const total = 25
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	items := make([]map[string]any, total)
	for i := range items {
		items[i] = sampleDeployment(i, ts)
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
	c := pages.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := c.Deployments(ctx, cftest.AccountID, "acme-docs", "", 1)
		if err != nil || len(page.Deployments) != total {
			b.Fatalf("Deployments = %d, %v", len(page.Deployments), err)
		}
	}
}
