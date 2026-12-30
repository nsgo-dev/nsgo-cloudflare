package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type benchTransport func(*http.Request) (*http.Response, error)

func (t benchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func BenchmarkRules200(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	list := make([]map[string]any, 200)
	for i := range list {
		list[i] = map[string]any{
			"id":           fmt.Sprintf("rule-%04d", i),
			"description":  fmt.Sprintf("Rewrite headers rule %d", i),
			"expression":   fmt.Sprintf(`(http.request.uri.path starts_with "/v%d/")`, i),
			"action":       "rewrite",
			"enabled":      i%5 != 0,
			"last_updated": ts,
			"action_parameters": map[string]any{
				"uri": map[string]any{
					"path":  map[string]any{"value": fmt.Sprintf("/api/v%d", i)},
					"query": map[string]any{"expression": `concat("v=", http.request.uri.query)`},
				},
				"headers": map[string]any{
					"X-Edge-Rule": map[string]any{"operation": "set", "value": fmt.Sprintf("r-%d", i)},
					"X-Request":   map[string]any{"operation": "add", "expression": "cf.ray_id"},
					"X-Remove":    map[string]any{"operation": "remove"},
				},
			},
		}
	}
	payload, err := json.Marshal(map[string]any{
		"success":  true,
		"errors":   []any{},
		"messages": []any{},
		"result": map[string]any{
			"id":    "rs-bench",
			"rules": list,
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
	client := rules.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Rules(ctx, cftest.ZoneID, rules.Rewrites)
		if err != nil || len(got.Rules) != 200 {
			b.Fatalf("Rules = %d, %v", len(got.Rules), err)
		}
	}
}

func BenchmarkRulesSnippets100(b *testing.B) {
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	snips := make([]map[string]any, 100)
	srules := make([]map[string]any, 100)
	for i := range snips {
		name := fmt.Sprintf("snippet_%03d", i)
		snips[i] = map[string]any{"snippet_name": name, "created_on": ts, "modified_on": ts}
		srules[i] = map[string]any{"snippet_name": name, "description": fmt.Sprintf("Rule %d", i), "expression": "true", "enabled": true}
	}
	snipsPayload, err := json.Marshal(map[string]any{
		"success":     true,
		"result":      snips,
		"result_info": map[string]any{"page": 1, "per_page": 100, "count": 100, "total_count": 100, "total_pages": 1},
	})
	if err != nil {
		b.Fatal(err)
	}
	rulesPayload, err := json.Marshal(map[string]any{"success": true, "result": srules})
	if err != nil {
		b.Fatal(err)
	}
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			data := snipsPayload
			if strings.HasSuffix(r.URL.Path, "/snippet_rules") {
				data = rulesPayload
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	})
	client := rules.NewClient(s)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got, err := client.Snippets(ctx, cftest.ZoneID)
		if err != nil || len(got) != 100 {
			b.Fatalf("Snippets = %d, %v", len(got), err)
		}
	}
}
