package d1_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func TestMetrics(t *testing.T) {
	c := d1.NewClient(cftest.Demo().Session())
	db, err := c.Get(t.Context(), account, prod)
	if err != nil {
		t.Fatal(err)
	}
	for period, points := range map[d1.Period]int{d1.Last24Hours: 24, d1.Last7Days: 7, d1.Last30Days: 30} {
		traffic, err := c.Traffic(t.Context(), account, prod, period)
		if err != nil {
			t.Fatalf("period %d: %v", period, err)
		}
		for name, s := range map[string]d1.Series{"rows read": traffic.RowsRead, "rows written": traffic.RowsWritten, "read queries": traffic.ReadQueries, "write queries": traffic.WriteQueries, "latency": traffic.Latency} {
			if len(s.Values) != points || len(s.Times) != points || slices.Contains(s.Values, 0) || s.Total <= 0 || s.Period != period {
				t.Errorf("period %d: %s = %+v", period, name, s)
			}
		}
		if traffic.RowsRead.Total <= traffic.ReadQueries.Total || traffic.Latency.Total != 2.71 {
			t.Errorf("period %d: %+v", period, traffic)
		}
		list, err := c.Insights(t.Context(), account, prod, period, d1.ByRowsRead)
		var read, written float64
		for _, i := range list {
			read, written = read+float64(i.RowsRead), written+float64(i.RowsWritten)
		}
		if err != nil || read > traffic.RowsRead.Total || written > traffic.RowsWritten.Total {
			t.Errorf("period %d: the statements read %.0f and wrote %.0f rows, all of %.0f and %.0f, %v", period, read, written, traffic.RowsRead.Total, traffic.RowsWritten.Total, err)
		}
		storage, err := c.Storage(t.Context(), account, prod, period)
		if err != nil || !storage.Measured || len(storage.Bytes.Values) != points || slices.Contains(storage.Bytes.Values, 0) || storage.Bytes.Total != storage.Bytes.Values[points-1] || storage.Bytes.Total != float64(db.Size) {
			t.Errorf("period %d: Storage = %+v, %v", period, storage, err)
		}
	}
	if traffic, err := c.Traffic(t.Context(), account, scratch, d1.Last7Days); err != nil || traffic.RowsRead.Total != 0 || len(traffic.RowsRead.Values) != 7 {
		t.Fatalf("Traffic of an idle database = %+v, %v", traffic, err)
	}
	if storage, err := c.Storage(t.Context(), account, scratch, d1.Last7Days); err != nil || storage.Measured {
		t.Fatalf("Storage of a database without readings = %+v, %v", storage, err)
	}
}

// analytics answers a dataset with groups, whatever is asked of it.
func analytics(s *cftest.Server, dataset string, groups ...map[string]any) {
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}})
		return cftest.Raw("application/json", body)
	})
}

// TestStorageGap fills hours without a reading from the last one, which may be older than the period.
func TestStorageGap(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	at := func(ago int, bytes float64) map[string]any {
		return map[string]any{"dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339)}, "max": map[string]any{"databaseSizeBytes": bytes}}
	}
	analytics(s, "d1StorageAdaptiveGroups", at(5, 30), at(25, 20), at(27, 10))
	got, err := d1.NewClient(s.Session()).Storage(t.Context(), account, "db", d1.Last24Hours)
	if v := got.Bytes.Values; err != nil || v[0] != 20 || v[17] != 20 || v[18] != 30 || v[23] != 30 || got.Bytes.Total != 30 {
		t.Fatalf("Storage = %+v, %v", got, err)
	}
}

func TestMetricsWithoutAccount(t *testing.T) {
	s := cftest.New()
	s.HandleGraphQL("d1AnalyticsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}},"errors":null}`))
	})
	if _, err := d1.NewClient(s.Session()).Traffic(t.Context(), account, "db", d1.Last7Days); err == nil {
		t.Fatal("no answer reads as no traffic")
	}
}

// TestMetricsView shows the numbers in a window as narrow as a phone, asks for them only once their tab shows, and keeps the others when one dataset is refused.
func TestMetricsView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 360, core.Environment{})
	asked := func() bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasSuffix(r, "/graphql") })
	}
	open(t, app, "acme-prod", "")
	app.WaitFor("id:table-users", wait)
	if asked() {
		t.Fatal("the metrics are read before they show")
	}
	within := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
				t.Errorf("%s is at %+v", id, b)
			}
		}
	}
	within("tab-tables", "tab-settings", "search")
	label := func(metric string) string { return app.Find("id:metric-" + metric).Props.Label }
	app.Press("id:tab-metrics")
	app.WaitFor("id:chart", wait)
	app.WaitUntil(wait, func() bool { return !strings.Contains(label("storage"), "—") })
	within("metric-rows-read", "metric-rows-written", "metric-storage", "chart", "period-month")
	if got := label("latency"); got != "Latency, P90, 2.71 ms" {
		t.Errorf("the latency reads %q", got)
	}
	day := label("rows-read")
	app.Press("id:period-month")
	app.WaitUntil(wait, func() bool { return label("rows-read") != day && !strings.Contains(label("rows-read"), "—") })

	s.HandleGraphQL("d1StorageAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account","extensions":{"code":"authz"}}]}`))
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(wait, func() bool { return strings.Contains(label("storage"), "—") })
	app.Press("id:metric-storage")
	app.WaitFor("text:/lacks the permission/", wait)
	app.Press("id:metric-write-queries")
	app.WaitFor("id:chart", wait)
}

// TestMetricsIdle says that nothing was asked of a database.
func TestMetricsIdle(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "scratch", "")
	app.Press("id:tab-metrics")
	app.WaitFor("id:no-data", wait)
}
