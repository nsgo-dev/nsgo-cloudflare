package session_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestReadOnly sends what is sure to change nothing, and keeps back the rest.
func TestReadOnly(t *testing.T) {
	sent := 0
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", ReadOnly: true, HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		sent++
		return answer(r, 200, `{"success":true}`), nil
	})}})
	if !s.ReadOnly() || !s.WithToken("another").ReadOnly() || cftest.Demo().Session().ReadOnly() {
		t.Error("ReadOnly is not what the config says")
	}
	const d1, object = "accounts/a/d1/database/b/", "accounts/a/workers/durable_objects/namespaces/n/query/v2"
	for _, c := range []struct {
		method, path, body string
		sends              bool
	}{
		{"GET", "zones", "", true},
		{"HEAD", "zones", "", true},
		{"PUT", "graphql", `{"query":"{ viewer { zones { id } } }"}`, false},
		{"PATCH", "zones/z", `{}`, false},
		{"DELETE", "zones/z", "", false},
		{"POST", "zones", `{"name":"example.com"}`, false},

		{"POST", "graphql", `{"query":"query { viewer { zones { id } } }"}`, true},
		{"POST", "graphql", `{"query":"mutation { x }"}`, false},
		{"POST", "graphql", `not JSON`, false},
		{"POST", "zones/z/graphql", `{"query":"{ viewer { zones { id } } }"}`, false},

		{"POST", d1 + "query", `{"sql":"SELECT * FROM users"}`, true},
		{"POST", d1 + "raw", `{"sql":" select 1;\nSELECT 2; "}`, true},
		{"POST", d1 + "raw", `{"sql":"SELECT replace(name, 'a', 'b') FROM users"}`, true},
		{"POST", d1 + "raw", `{"sql":"SELECT '; DROP' FROM \"a;=\"\"b\""}`, true},
		{"POST", d1 + "raw", `{"sql":"-- it's all\nSELECT 1 /* ; DROP TABLE users */"}`, true},
		{"POST", d1 + "raw", `{"sql":"WITH x AS (SELECT 1)\nSELECT * FROM x"}`, true},
		{"POST", d1 + "raw", `{"sql":"EXPLAIN QUERY PLAN SELECT 1"}`, true},
		{"POST", d1 + "raw", `{"sql":"PRAGMA table_xinfo(\"users\")"}`, true},
		{"POST", d1 + "raw", `{"batch":[{"sql":"SELECT 1"},{"sql":"SELECT 2"}]}`, true},
		{"POST", d1 + "raw", `{"sql":"DELETE FROM users"}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECT 1; DROP TABLE users"}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECT 'it''s'; DROP TABLE users"}`, false},
		// A quote in a comment opens no text that would hide what follows.
		{"POST", d1 + "raw", `{"sql":"SELECT 1 -- it's\n; DROP TABLE users -- it's"}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECT 1 /* \" */; DROP TABLE users /* \" */"}`, false},
		{"POST", d1 + "raw", "{\"sql\":\"SELECT 1 AS `'`; DROP TABLE users; SELECT 1 AS [']\"}", false},
		// Nor does one in the parentheses of a value's name.
		{"POST", d1 + "raw", `{"sql":"SELECT $a('); DROP TABLE users; --'"}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECT 1, @é::b(\"); DROP TABLE users; --\""}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECT id FROM users WHERE id = ?1 AND name IN ($name, :other)"}`, true},
		{"POST", d1 + "raw", `{"sql":"WITH x AS (SELECT 1)\nDELETE FROM users"}`, false},
		{"POST", d1 + "raw", `{"sql":"PRAGMA user_version = 2"}`, false},
		{"POST", d1 + "raw", `{"sql":"PRAGMA optimize"}`, false},
		{"POST", d1 + "raw", `{"sql":"SELECTED"}`, false},
		{"POST", d1 + "raw", `{"sql":"-- nothing"}`, false},
		{"POST", d1 + "raw", `{"batch":[{"sql":"SELECT 1"},{"sql":"DELETE FROM users"}]}`, false},
		{"POST", d1 + "raw", `{"sql":"DELETE FROM users","batch":[{"sql":"SELECT 1"}]}`, false},
		{"POST", d1 + "raw", `{}`, false},
		{"POST", d1 + "export", `{}`, false},
		{"POST", "accounts/a/d1/database", `{"name":"x"}`, false},
		{"POST", object, `{"queries":[{"sql":"SELECT 1"}]}`, true},
		{"POST", object, `{"queries":[{"sql":"SELECT 1"},{"sql":"UPDATE t SET a = 1"}]}`, false},

		{"POST", "accounts/a/analytics_engine/sql", "SHOW TABLES", true},
		{"POST", "accounts/a/vectorize/v2/indexes/i/query", `{}`, true},
		{"POST", "accounts/a/vectorize/v2/indexes/i/get_by_ids", `{}`, true},
		{"POST", "accounts/a/vectorize/v2/indexes/i/delete_by_ids", `{}`, false},
		{"POST", "accounts/a/vectorize/v2/indexes/i/upsert", `{}`, false},
		{"POST", "accounts/a/workers/observability/telemetry/query", `{}`, true},
		{"POST", "accounts/a/workers/observability/destinations", `{}`, false},
		{"POST", "accounts/a/storage/kv/namespaces/n/bulk/get", `{}`, true},
		{"POST", "accounts/a/storage/kv/namespaces/n/bulk/delete", `{}`, false},
		{"POST", "accounts/a/queues/q/messages/peek", `{}`, true},
		{"POST", "accounts/a/queues/q/messages/pull", `{}`, false},
		{"POST", "accounts/a/registrar/domain-check", `{}`, true},
		{"POST", "accounts/a/request-tracer/trace", `{}`, true},
		{"POST", "accounts/a/registrar/registrations", `{}`, false},
		{"POST", "accounts/a/workers/scripts/s/tails", "", true},
		{"DELETE", "accounts/a/workers/scripts/s/tails/t", "", true},
		{"DELETE", "accounts/a/workers/scripts/s", "", false},
		// Running a model may be billed, and so may a search by one.
		{"POST", "accounts/a/ai/run/@cf/meta/llama", `{}`, false},
		{"POST", "accounts/a/ai-search/instances/i/search", `{}`, false},
	} {
		before := sent
		resp, err := s.Do(t.Context(), c.method, c.path, nil, "application/json", strings.NewReader(c.body))
		if err == nil {
			resp.Body.Close()
		}
		if (sent > before) != c.sends || c.sends != (err == nil) {
			t.Errorf("%s %s %s: sent %v, %v", c.method, c.path, c.body, sent > before, err)
		}
		if !c.sends && (!errors.Is(err, session.ErrReadOnly) || session.KindOf(err) != session.KindReadOnly) {
			t.Errorf("%s %s: %v is not ErrReadOnly", c.method, c.path, err)
		}
	}
}

// TestReadOnlyClients is the same for the calls of the SDK, which do not try again what is refused.
func TestReadOnlyClients(t *testing.T) { synctest.Test(t, testReadOnlyClients) }

func testReadOnlyClients(t *testing.T) {
	fake := cftest.Demo()
	heard := 0
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", ReadOnly: true, HTTPClient: &http.Client{Transport: fake}, OnRequest: func(session.Request) { heard++ }})
	records, err := dns.NewClient(s).List(t.Context(), cftest.ZoneID)
	if err != nil || len(records) == 0 {
		t.Fatal(records, err)
	}
	before, start := len(fake.Requests()), time.Now()
	heard = 0
	if err := dns.NewClient(s).Delete(t.Context(), cftest.ZoneID, records[0].ID); session.KindOf(err) != session.KindReadOnly {
		t.Errorf("Delete: %v", err)
	}
	if n := len(fake.Requests()) - before; n != 0 || heard != 0 || time.Since(start) != 0 {
		t.Errorf("%d requests left, %d were heard of, in %v", n, heard, time.Since(start))
	}
}

// TestWrites counts what may change something as it leaves and as it is over, for the sessions of short-lived tokens too, and nothing that only reads.
func TestWrites(t *testing.T) {
	var s *session.Session
	var during int64
	s = session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		during = s.Writes()
		return answer(r, 200, `{"success":true,"result":{},"data":{}}`), nil
	})}})
	ctx, start := t.Context(), s.Writes()
	var out map[string]any
	_ = s.JSON(ctx, http.MethodGet, "zones/z", nil, nil, &out)
	_ = s.GraphQL(ctx, "{ viewer { budget } }", nil, &out)
	if now := s.Writes(); now != start {
		t.Fatalf("reading made %d of %d", now, start)
	}
	for _, by := range []*session.Session{s, s.WithToken("short-lived")} {
		before := s.Writes()
		_ = by.JSON(ctx, http.MethodPatch, "zones/z", nil, map[string]any{}, nil)
		if now := s.Writes(); during == before || now == during {
			t.Errorf("a write counts %d before, %d while it goes and %d after", before, during, now)
		}
	}
}
