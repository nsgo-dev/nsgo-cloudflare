package durableobjects_test

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// The app's catalog decides which languages show: this one is an app's in both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait    = 5 * time.Second
	account = cftest.AccountID
	rooms   = cftest.DurableObjectsID
	legacy  = cftest.DurableObjectsLegacyID
	base    = "/accounts/{account}/workers/durable_objects/namespaces"
)

// data is an object of the demo's chat rooms that has data, or one that has none.
func data(t *testing.T, s *cftest.Server, namespace string, stored bool) string {
	t.Helper()
	p, err := durableobjects.NewClient(s.Session()).Objects(t.Context(), account, namespace, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Objects, func(o durableobjects.Object) bool { return o.Stored == stored })
	if i < 0 {
		t.Fatalf("no object has stored=%v", stored)
	}
	return p.Objects[i].ID
}

func TestNamespaces(t *testing.T) {
	c := durableobjects.NewClient(cftest.Demo().Session())
	list, err := c.Namespaces(t.Context(), account)
	if err != nil || len(list) != 4 {
		t.Fatalf("got %+v, %v", list, err)
	}
	want := durableobjects.Namespace{ID: rooms, Name: "acme-api_ChatRoom", Script: "acme-api", Class: "ChatRoom", SQLite: true}
	if list[0] != want || list[3].SQLite {
		t.Fatalf("got %+v", list)
	}
}

// TestNamespacesPaging reads past the first page of an account with more than one.
func TestNamespacesPaging(t *testing.T) {
	s := cftest.New()
	s.Handle("GET "+base, func(r *cftest.Request) cftest.Response {
		all := make([]map[string]any, 1003)
		for i := range all {
			all[i] = map[string]any{"id": strings.Repeat("a", i%7) + time.Duration(i).String(), "name": "n"}
		}
		return cftest.Page(r, all)
	})
	list, err := durableobjects.NewClient(s.Session()).Namespaces(t.Context(), account)
	if err != nil || len(list) != 1003 {
		t.Fatalf("got %d, %v", len(list), err)
	}
}

func TestObjects(t *testing.T) {
	c := durableobjects.NewClient(cftest.Demo().Session())
	first, err := c.Objects(t.Context(), account, rooms, "", 0)
	if err != nil || len(first.Objects) != 1000 || first.Cursor == "" {
		t.Fatalf("got %d objects, cursor %q, %v", len(first.Objects), first.Cursor, err)
	}
	rest, err := c.Objects(t.Context(), account, rooms, first.Cursor, 0)
	if err != nil || len(rest.Objects) != 240 || rest.Cursor != "" || rest.Objects[0].ID <= first.Objects[999].ID {
		t.Fatalf("got %d objects, cursor %q, %v", len(rest.Objects), rest.Cursor, err)
	}
	few, err := c.Objects(t.Context(), account, rooms, "", durableobjects.MinPage)
	if err != nil || len(few.Objects) != 10 || !durableobjects.IsID(few.Objects[0].ID) {
		t.Fatalf("got %+v, %v", few, err)
	}
	if _, err := c.Objects(t.Context(), account, "gone", "", 0); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a namespace that is not there: %v", err)
	}
}

// TestObjectsCursor takes the cursor from where the SDK expects it as well, and goes past a page without objects.
func TestObjectsCursor(t *testing.T) {
	s := cftest.New()
	s.Handle("GET "+base+"/{ns}/objects", func(r *cftest.Request) cftest.Response {
		body := `{"success":true,"errors":[],"messages":[],"result":[{"id":"b","hasStoredData":true}],"result_info":{"count":1}}`
		if r.URL.Query().Get("cursor") == "" {
			body = `{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"cursors":{"after":"on"}}}`
		}
		return cftest.Raw("application/json", []byte(body))
	})
	p, err := durableobjects.NewClient(s.Session()).Objects(t.Context(), account, "n", "", 0)
	if err != nil || len(p.Objects) != 1 || p.Cursor != "" {
		t.Fatalf("got %+v, %v", p, err)
	}
}

func TestQuery(t *testing.T) {
	s := cftest.Demo()
	c := durableobjects.NewClient(s.Session())
	object := durableobjects.Target{ID: data(t, s, rooms, true)}
	results, err := c.Query(t.Context(), account, rooms, object, durableobjects.Statement{SQL: "SELECT id, author, edited_at FROM messages LIMIT 2"}, durableobjects.Statement{SQL: "DELETE FROM members"})
	if err != nil || len(results) != 2 {
		t.Fatalf("got %+v, %v", results, err)
	}
	if r := results[0]; !slices.Equal(r.Columns, []string{"id", "author", "edited_at"}) || len(r.Rows) != 2 || durableobjects.Text(r.Rows[1][0]) != "2" || r.Rows[1][1] != "jonas" || r.Rows[1][2] != nil || r.RowsRead == 0 {
		t.Fatalf("got %+v", r)
	}
	if results[1].RowsWritten != 3 {
		t.Fatalf("got %+v", results[1])
	}
	results, err = c.Query(t.Context(), account, rooms, object, durableobjects.Statement{SQL: "SELECT count(*) FROM members"}, durableobjects.Statement{SQL: "SELECT * FROM nowhere"}, durableobjects.Statement{SQL: "DELETE FROM messages"})
	var refused *durableobjects.QueryError
	if !errors.As(err, &refused) || !strings.Contains(refused.Message, "no such table: nowhere") || len(results) != 1 || durableobjects.Text(results[0].Rows[0][0]) != "0" {
		t.Fatalf("got %+v, %v", results, err)
	}
	if _, err := c.Query(t.Context(), account, legacy, object, durableobjects.Statement{SQL: "SELECT 1"}); err == nil {
		t.Fatal("a key-value object ran SQL")
	}
	if _, err := c.Query(t.Context(), account, rooms, durableobjects.Target{}, durableobjects.Statement{SQL: "SELECT 1"}); err == nil {
		t.Fatal("no object ran SQL")
	}
	// Whoever is meant by a name depends on the jurisdiction.
	for jurisdiction, tables := range map[string]int{"": 2, "eu": 0} {
		results, err := c.Query(t.Context(), account, rooms, durableobjects.Target{Name: "lobby", Jurisdiction: jurisdiction}, durableobjects.Statement{SQL: "SELECT name, type, sql FROM sqlite_master ORDER BY name"})
		if err != nil || len(results[0].Rows) != tables {
			t.Fatalf("in %q: got %+v, %v", jurisdiction, results, err)
		}
	}
}

// TestQueryOnce does not send what may have run again after a failure on the way.
func TestQueryOnce(t *testing.T) {
	s := cftest.New()
	s.Handle("POST "+base+"/{ns}/query/v2", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusServiceUnavailable, 10000, "Try again later")
	})
	if _, err := durableobjects.NewClient(s.Session()).Query(t.Context(), account, "n", durableobjects.Target{Name: "a"}, durableobjects.Statement{SQL: "DELETE FROM t"}); err == nil {
		t.Fatal("the failure is lost")
	}
	if len(s.Requests()) != 1 {
		t.Fatalf("sent %v", s.Requests())
	}
}

// TestQueryValues keeps the digits of large integers, and gives rows as many cells as there are columns.
func TestQueryValues(t *testing.T) {
	s := cftest.New()
	sent := ""
	s.Handle("POST "+base+"/{ns}/query/v2", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"results":[{"columns":["a","b"],"rows":[[9007199254740993,[1,2]],["x,y"],[null,"z",3]],"meta":{"rows_read":3,"rows_written":0}}]}}`))
	})
	results, err := durableobjects.NewClient(s.Session()).Query(t.Context(), account, "n", durableobjects.Target{Name: "a"}, durableobjects.Statement{SQL: "SELECT a, b FROM t WHERE c = ?", Params: []any{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"durable_object_name":"a","jurisdiction":"none","queries":[{"sql":"SELECT a, b FROM t WHERE c = ?","params":["x"]}]}`; strings.TrimSpace(sent) != want {
		t.Fatalf("sent %s", sent)
	}
	var b bytes.Buffer
	if err := results[0].WriteCSV(&b); err != nil || b.String() != "a,b\n9007199254740993,\"[1,2]\"\n\"x,y\",\n,z\n" {
		t.Fatalf("wrote %q, %v", b.String(), err)
	}
}

// TestCSVOfOneColumn keeps a row whose only cell is NULL: readers of CSV skip an empty line.
func TestCSVOfOneColumn(t *testing.T) {
	var b bytes.Buffer
	if err := (durableobjects.Result{Columns: []string{"a"}, Rows: [][]any{{"x"}, {nil}, {"y"}}}).WriteCSV(&b); err != nil {
		t.Fatal(err)
	}
	if rows, err := csv.NewReader(&b).ReadAll(); err != nil || len(rows) != 4 || rows[2][0] != "" || rows[3][0] != "y" {
		t.Fatalf("read back %q, %v", rows, err)
	}
}

func TestExport(t *testing.T) {
	s := cftest.Demo()
	c := durableobjects.NewClient(s.Session())
	var b bytes.Buffer
	object := durableobjects.Target{ID: data(t, s, rooms, true)}
	if err := c.Export(t.Context(), account, rooms, object, time.Now().Add(-time.Hour), &b); err != nil {
		t.Fatal(err)
	}
	if whole, err := durableobjects.Complete(bytes.NewReader(b.Bytes()), int64(b.Len())); !whole || err != nil {
		t.Fatalf("complete: %v, %v", whole, err)
	}
	if err := c.Export(t.Context(), account, rooms, object, time.Now().Add(-31*24*time.Hour), &b); err == nil {
		t.Fatal("exported what is no longer kept")
	}
	if err := c.Export(t.Context(), account, rooms, durableobjects.Target{Name: "nobody"}, time.Time{}, &b); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("an object without data: %v", err)
	}
	if err := c.Export(t.Context(), account, legacy, durableobjects.Target{Name: "lobby"}, time.Time{}, &b); err == nil {
		t.Fatal("exported a key-value object")
	}
}

func archive(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestComplete(t *testing.T) {
	b := archive(t, "main.sqlite", "INCOMPLETE.txt")
	if whole, err := durableobjects.Complete(bytes.NewReader(b), int64(len(b))); whole || err != nil {
		t.Fatalf("got %v, %v", whole, err)
	}
	for _, b := range [][]byte{b[:len(b)-5], archive(t, "other")} {
		if _, err := durableobjects.Complete(bytes.NewReader(b), int64(len(b))); err == nil {
			t.Fatal("a broken archive passes")
		}
	}
}

func TestMetrics(t *testing.T) {
	c := durableobjects.NewClient(cftest.Demo().Session())
	all := durableobjects.Target{}
	for period, points := range map[durableobjects.Period]int{durableobjects.Last24Hours: 24, durableobjects.Last7Days: 7, durableobjects.Last30Days: 30} {
		traffic, err := c.Traffic(t.Context(), account, rooms, all, period)
		if err != nil || len(traffic.Requests.Values) != points || len(traffic.Errors.Times) != points || slices.Contains(traffic.Requests.Values, 0) || traffic.Errors.Total <= 0 || traffic.Errors.Total >= traffic.Requests.Total {
			t.Fatalf("period %d: got %+v, %v", period, traffic, err)
		}
		one, err := c.Traffic(t.Context(), account, rooms, durableobjects.Target{Name: "lobby"}, period)
		if err != nil || one.Requests.Total <= 0 || one.Requests.Total >= traffic.Requests.Total {
			t.Fatalf("period %d: one object got %+v, %v", period, one, err)
		}
		duration, err := c.Duration(t.Context(), account, rooms, all, period)
		if err != nil || len(duration.Values) != points || duration.Total <= 0 {
			t.Fatalf("period %d: got %+v, %v", period, duration, err)
		}
		storage, err := c.Storage(t.Context(), account, durableobjects.Namespace{ID: rooms, SQLite: true}, period)
		if err != nil || !storage.Measured || storage.Namespaces != 1 || storage.Latest <= 0 || slices.Contains(storage.Bytes.Values, 0) {
			t.Fatalf("period %d: got %+v, %v", period, storage, err)
		}
	}
	shared, err := c.Storage(t.Context(), account, durableobjects.Namespace{ID: legacy}, durableobjects.Last7Days)
	if err != nil || shared.Namespaces != 2 || !shared.Measured {
		t.Fatalf("got %+v, %v", shared, err)
	}
	if none, err := c.Storage(t.Context(), account, durableobjects.Namespace{ID: "e05c64d92b8a4f73915d7ab3c2f8061e", SQLite: true}, durableobjects.Last7Days); err != nil || none.Measured {
		t.Fatalf("got %+v, %v", none, err)
	}
}

// TestStorageGap fills hours without a reading from the last one, which may be older than the period.
func TestStorageGap(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	at := func(ago int, bytes float64) map[string]any {
		return map[string]any{"dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339)}, "max": map[string]any{"storedBytes": bytes}}
	}
	s.HandleGraphQL("durableObjectsSqlStorageGroups", func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": []any{at(5, 30), at(25, 20), at(27, 10)}}}}}})
		return cftest.Raw("application/json", body)
	})
	got, err := durableobjects.NewClient(s.Session()).Storage(t.Context(), account, durableobjects.Namespace{ID: "n", SQLite: true}, durableobjects.Last24Hours)
	if err != nil {
		t.Fatal(err)
	}
	if v := got.Bytes.Values; v[0] != 20 || v[17] != 20 || v[18] != 30 || v[23] != 30 || got.Latest != 30 {
		t.Fatalf("got %+v", got)
	}
}

// groups answers a dataset with one group, as old as ago.
func groups(s *cftest.Server, dataset string, ago time.Duration, group map[string]any, dimensions map[string]any) {
	dimensions["time"] = time.Now().UTC().Truncate(time.Hour).Add(-ago).Format(time.RFC3339)
	group["dimensions"] = dimensions
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": []any{group}}}}}})
		return cftest.Raw("application/json", body)
	})
}

// TestSharedStorageBefore says how many namespaces a size is of when its last reading is older than the period.
func TestSharedStorageBefore(t *testing.T) {
	s := cftest.New()
	groups(s, "durableObjectsStorageGroups", 25*time.Hour, map[string]any{"max": map[string]any{"storedBytes": 10}}, map[string]any{"namespaceIds": []string{"n", "m"}})
	got, err := durableobjects.NewClient(s.Session()).Storage(t.Context(), account, durableobjects.Namespace{ID: "n"}, durableobjects.Last24Hours)
	if err != nil || got.Latest != 10 || got.Namespaces != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestMetricsWithoutAccount(t *testing.T) {
	s := cftest.New()
	s.HandleGraphQL("durableObjectsInvocationsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}},"errors":null}`))
	})
	if _, err := durableobjects.NewClient(s.Session()).Traffic(t.Context(), account, "n", durableobjects.Target{}, durableobjects.Last7Days); err == nil {
		t.Fatal("no answer reads as no traffic")
	}
}
