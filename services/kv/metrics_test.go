package kv_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
)

func TestMetrics(t *testing.T) {
	c := kv.NewClient(cftest.Demo().Session())
	id := namespace(t, c, "sessions")
	for period, points := range map[kv.Period]int{kv.Last24Hours: 24, kv.Last7Days: 7, kv.Last30Days: 30} {
		o, err := c.Operations(t.Context(), cftest.AccountID, id, period)
		if err != nil || len(o.Reads.Values) != points || len(o.Lists.Times) != points || slices.Contains(o.Reads.Values, 0) || o.Reads.Total <= o.Writes.Total || o.Writes.Total <= o.Deletes.Total || o.Deletes.Total <= o.Lists.Total || o.Lists.Total <= 0 {
			t.Errorf("period %d: Operations = %+v, %v", period, o, err)
		}
		storage, err := c.Storage(t.Context(), cftest.AccountID, id, period)
		if err != nil || !storage.Measured || len(storage.Keys.Values) != points || slices.Contains(storage.Bytes.Values, 0) || storage.Keys.Total != storage.Keys.Values[points-1] || storage.Bytes.Total <= storage.Keys.Total {
			t.Errorf("period %d: Storage = %+v, %v", period, storage, err)
		}
	}
	idle := namespace(t, c, "acme-docs-assets")
	if o, err := c.Operations(t.Context(), cftest.AccountID, idle, kv.Last7Days); err != nil || o.Reads.Total != 0 || len(o.Reads.Values) != 7 {
		t.Fatalf("Operations of an idle namespace = %+v, %v", o, err)
	}
	if storage, err := c.Storage(t.Context(), cftest.AccountID, idle, kv.Last7Days); err != nil || storage.Measured {
		t.Fatalf("Storage of a namespace without readings = %+v, %v", storage, err)
	}
}

// TestStorageGap fills hours without a reading from the last one, which may be older than the period.
func TestStorageGap(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	at := func(ago int, keys, bytes float64) map[string]any {
		return map[string]any{"dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339)}, "max": map[string]any{"keyCount": keys, "byteCount": bytes}}
	}
	s.HandleGraphQL("kvStorageAdaptiveGroups", func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": []any{at(5, 3, 30), at(25, 2, 20), at(27, 1, 10)}}}}}})
		return cftest.Raw("application/json", body)
	})
	got, err := kv.NewClient(s.Session()).Storage(t.Context(), cftest.AccountID, "ns", kv.Last24Hours)
	if k, b := got.Keys.Values, got.Bytes.Values; err != nil || k[0] != 2 || b[17] != 20 || k[18] != 3 || b[23] != 30 || got.Bytes.Total != 30 || got.Keys.Total != 3 {
		t.Fatalf("Storage = %+v, %v", got, err)
	}
}

func TestMetricsWithoutAccount(t *testing.T) {
	s := cftest.New()
	s.HandleGraphQL("kvOperationsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}},"errors":null}`))
	})
	if _, err := kv.NewClient(s.Session()).Operations(t.Context(), cftest.AccountID, "ns", kv.Last7Days); err == nil {
		t.Fatal("no answer reads as no traffic")
	}
}

// TestMetricsView shows the numbers in a window as narrow as a phone, and keeps the others when one dataset is refused.
func TestMetricsView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 360)
	open(t, app, "sessions")
	within := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
				t.Errorf("%s is at %+v", id, b)
			}
		}
	}
	within("tab-keys", "tab-metrics", "search")
	if slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasSuffix(r, "/graphql") }) {
		t.Fatal("the metrics are read before they show")
	}
	label := func(metric string) string { return app.Find("id:metric-" + metric).Props.Label }
	app.Press("id:tab-metrics")
	app.WaitFor("id:chart", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return !strings.Contains(label("storage"), "—") })
	within("metric-reads", "metric-writes", "metric-storage", "chart", "period-month")
	if got := label("reads"); !strings.HasPrefix(got, "Reads, ") {
		t.Errorf("the reads are called %q", got)
	}
	day := label("reads")
	app.Press("id:period-week")
	app.WaitUntil(5*time.Second, func() bool { return label("reads") != day && !strings.Contains(label("reads"), "—") })

	s.HandleGraphQL("kvStorageAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account","extensions":{"code":"authz"}}]}`))
	})
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(5*time.Second, func() bool { return strings.Contains(label("storage"), "—") })
	app.Press("id:metric-storage")
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	app.Press("id:tab-keys")
	app.WaitFor("id:count", 5*time.Second)
}
