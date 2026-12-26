package r2_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

func TestMetrics(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	for period, points := range map[r2.Period]int{r2.Last24Hours: 24, r2.Last7Days: 7, r2.Last30Days: 30} {
		o, err := c.Operations(ctx, account, assets, period)
		if err != nil || len(o.ClassA.Values) != points || len(o.ClassB.Times) != points || o.ClassA.Total <= 0 || o.ClassB.Total <= o.ClassA.Total || slices.Contains(o.ClassB.Values, 0) {
			t.Fatalf("period %d: Operations = %+v, %v", period, o, err)
		}
		h, err := c.Held(ctx, account, assets, period)
		if err != nil || !h.Measured || len(h.Size.Values) != points || slices.Contains(h.Size.Values, 0) || slices.Contains(h.Objects.Values, 0) || !slices.IsSorted(h.Size.Values) || h.Size.Total != 0 {
			t.Fatalf("period %d: Held = %+v, %v", period, h, err)
		}
		b, err := c.Bandwidth(ctx, account, assets, period)
		if err != nil || len(b.Uploaded.Values) != points || b.Uploaded.Total <= 0 || b.Downloaded.Total <= b.Uploaded.Total {
			t.Fatalf("period %d: Bandwidth = %+v, %v", period, b, err)
		}
	}
	// Some of its objects are in Infrequent Access, and count too.
	if h, err := c.Held(ctx, account, assets, r2.Last24Hours); err != nil || h.Objects.Values[23] < 45_000 {
		t.Fatalf("Held = %+v, %v", h, err)
	}
	// A bucket with a jurisdiction goes by another name in analytics.
	if o, err := c.Operations(ctx, account, records, r2.Last7Days); err != nil || o.ClassB.Total <= 0 {
		t.Fatalf("Operations = %+v, %v", o, err)
	}
	if h, err := c.Held(ctx, account, r2.Ref{Name: "staging"}, r2.Last7Days); err != nil || h.Measured {
		t.Fatalf("Held of a bucket never measured = %+v, %v", h, err)
	}
}

// answered is a client whose dataset has these groups, each as many hours old as its key.
func answered(dataset string, groups map[int][]map[string]any) *r2.Client {
	s := cftest.New()
	var list []any
	for ago, all := range groups {
		for _, g := range all {
			dimensions, _ := g["dimensions"].(map[string]any)
			if dimensions == nil {
				dimensions = map[string]any{}
			}
			dimensions["time"] = time.Now().UTC().Truncate(time.Hour).Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339)
			g["dimensions"] = dimensions
			list = append(list, g)
		}
	}
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": list}}}}})
		return cftest.Raw("application/json", body)
	})
	return r2.NewClient(s.Session())
}

// TestOperationClasses counts each operation for the class R2 bills it as, and those it does not bill for none.
func TestOperationClasses(t *testing.T) {
	did := func(action string, n int) map[string]any {
		return map[string]any{"dimensions": map[string]any{"actionType": action}, "sum": map[string]any{"requests": n}}
	}
	c := answered("r2OperationsAdaptiveGroups", map[int][]map[string]any{0: {did("PutObject", 1), did("ListObjects", 2), did("GetObject", 40), did("DeleteObject", 500)}, 23: {did("UploadPart", 4), did("HeadObject", 80), did("AbortMultipartUpload", 600)}})
	o, err := c.Operations(t.Context(), account, assets, r2.Last24Hours)
	if err != nil || o.ClassA.Total != 7 || o.ClassB.Total != 120 || o.ClassA.Values[23] != 3 || o.ClassA.Values[0] != 4 || o.ClassB.Values[23] != 40 {
		t.Fatalf("Operations = %+v, %v", o, err)
	}
}

// TestHeldGap fills hours without a measure from the last one, which may be older than the period.
func TestHeldGap(t *testing.T) {
	held := func(objects, payload, metadata int) []map[string]any {
		return []map[string]any{{"max": map[string]any{"objectCount": objects, "payloadSize": payload, "metadataSize": metadata}}}
	}
	c := answered("r2StorageAdaptiveGroups", map[int][]map[string]any{5: held(3, 25, 5), 25: held(2, 15, 5), 27: held(1, 8, 2)})
	h, err := c.Held(t.Context(), account, assets, r2.Last24Hours)
	if err != nil {
		t.Fatal(err)
	}
	if v, n := h.Size.Values, h.Objects.Values; v[0] != 20 || v[17] != 20 || v[18] != 30 || v[23] != 30 || n[17] != 2 || n[23] != 3 {
		t.Fatalf("Held = %+v", h)
	}
}

// TestHeldClasses adds up the storage classes, which Cloudflare measures each on its own.
func TestHeldClasses(t *testing.T) {
	held := func(class string, objects, payload int) map[string]any {
		return map[string]any{"dimensions": map[string]any{"storageClass": class}, "max": map[string]any{"objectCount": objects, "payloadSize": payload, "metadataSize": 0}}
	}
	c := answered("r2StorageAdaptiveGroups", map[int][]map[string]any{0: {held("Standard", 3, 30), held("InfrequentAccess", 1, 100)}, 25: {held("InfrequentAccess", 1, 90), held("Standard", 2, 20)}, 26: {held("Standard", 9, 900)}})
	h, err := c.Held(t.Context(), account, assets, r2.Last24Hours)
	if err != nil {
		t.Fatal(err)
	}
	if v, n := h.Size.Values, h.Objects.Values; v[0] != 110 || n[0] != 3 || v[23] != 130 || n[23] != 4 {
		t.Fatalf("Held = %+v", h)
	}
}

func TestMetricsWithoutAccount(t *testing.T) {
	s := cftest.New()
	s.HandleGraphQL("r2OperationsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}},"errors":null}`))
	})
	if _, err := r2.NewClient(s.Session()).Operations(t.Context(), account, assets, r2.Last7Days); err == nil {
		t.Fatal("no answer reads as nothing done")
	}
}

// metricSays reports whether the tile of a metric is called by text.
func metricSays(app *nsgotest.App, metric, text string) bool {
	return strings.Contains(app.Find("id:metric-"+metric).Props.Label, text)
}

// TestMetricsTab loads a bucket's numbers once its tab opens, and charts the one chosen, in a phone's window.
func TestMetricsTab(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	if n := sent(s, "POST /graphql"); n != 0 {
		t.Fatalf("the objects ask for %d numbers", n)
	}
	app.Press("id:tab-metrics")
	app.WaitFor("id:chart", 5*time.Second)
	all := map[string]string{"class-a": "Class A operations", "class-b": "Class B operations", "size": "Size", "objects": "Objects", "downloaded": "Downloaded", "uploaded": "Uploaded"}
	for metric, title := range all {
		app.WaitUntil(5*time.Second, func() bool { return metricSays(app, metric, title+", ") && !metricSays(app, metric, "—") })
		if f := app.Find("id:metric-" + metric).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s stands at %v, past a window 360 points wide", metric, f)
		}
		app.Press("id:metric-" + metric)
		app.WaitUntil(5*time.Second, func() bool {
			return app.Exists("id:chart") && strings.HasPrefix(app.Find("id:chart").Props.Label, title+", highest ")
		})
	}
	if !metricSays(app, "size", "GB") || !metricSays(app, "objects", "48,") {
		t.Fatalf("the tiles say %q and %q", app.Find("id:metric-size").Props.Label, app.Find("id:metric-objects").Props.Label)
	}
	before := app.Find("id:metric-class-b").Props.Label
	app.Press("id:period-month")
	app.WaitUntil(5*time.Second, func() bool { return !metricSays(app, "class-b", "—") && !metricSays(app, "class-b", before) })
	// The other datasets may still load, which holds the button.
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	asked := sent(s, "POST /graphql")
	app.Press("id:refresh")
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "POST /graphql") == asked+3 })
	app.Press("id:tab-objects")
	app.WaitFor("id:object-index.html", 5*time.Second)
	app.Press("id:object-images/")
	app.WaitFor("id:object-images/products/", 5*time.Second)
	if app.Exists("id:tab-metrics") {
		t.Fatal("a folder offers metrics, which it has none of")
	}
}

// TestMetricRefused keeps the other numbers when one dataset is refused.
func TestMetricRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("r2BandwidthUsageAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"account does not have access to the path"}]}`))
	})
	app := openAssets(t, s, 900)
	app.Press("id:tab-metrics")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:chart") && !metricSays(app, "size", "—") })
	if !metricSays(app, "downloaded", "—") {
		t.Fatalf("the refused number is %q", app.Find("id:metric-downloaded").Props.Label)
	}
	app.Press("id:metric-uploaded")
	app.WaitFor("text:/does not have access/", 5*time.Second)
	app.Press("id:metric-class-a")
	app.WaitFor("id:chart", 5*time.Second)
}
