package pipelines_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pipelines"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait    = 5 * time.Second
	account = cftest.AccountID
	base    = " /accounts/{account}/pipelines/v1/"
)

func start(t *testing.T, s *cftest.Server, width core.Points, change ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	for _, c := range change {
		c(&env)
	}
	dark := env.Dark
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		if dark {
			cx.SetAppearance(core.AppearanceDark)
		}
		return pipelines.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(width, 780), nsgotest.Environment(env))
}

// TestRead reads what the demo's account has.
func TestRead(t *testing.T) {
	c, ctx := pipelines.NewClient(cftest.Demo().Session()), t.Context()
	list, err := c.Pipelines(ctx, account)
	if err != nil || len(list) != 2 || list[0].Name != "clicks_to_lakehouse" || list[0].Status != pipelines.Running || list[1].Status != pipelines.Failed {
		t.Fatalf("Pipelines = %+v, %v", list, err)
	}
	one, err := c.Pipeline(ctx, account, list[0].ID)
	if err != nil || len(one.Tables) != 2 || one.Tables[0].Name != "clickstream" || one.Tables[0].Sink || !one.Tables[1].Sink || one.Created.IsZero() {
		t.Fatalf("Pipeline = %+v, %v", one, err)
	}
	if failed, err := c.Pipeline(ctx, account, list[1].ID); err != nil || failed.Failure == "" || !failed.Outdated {
		t.Errorf("Pipeline = %+v, %v", failed, err)
	}
	streams, err := c.Streams(ctx, account)
	if err != nil || len(streams) != 2 || streams[0].Name != "app_logs" || streams[0].HTTP || streams[0].Fields != nil || !streams[1].Authenticated || len(streams[1].Origins) != 2 || streams[1].Fields[4].TypeText() != "list<string>" {
		t.Fatalf("Streams = %+v, %v", streams, err)
	}
	if s, err := c.Stream(ctx, account, streams[1].ID); err != nil || !reflect.DeepEqual(s, streams[1]) {
		t.Errorf("Stream = %+v, %v", s, err)
	}
	sinks, err := c.Sinks(ctx, account)
	if err != nil || len(sinks) != 2 || sinks[0].Kind != pipelines.Catalog || sinks[0].Table != "page_views" || sinks[0].Interval != 5*time.Minute || sinks[1].Path != "logs" || sinks[1].Jurisdiction != "" || sinks[1].Size != 100<<20 {
		t.Fatalf("Sinks = %+v, %v", sinks, err)
	}
	if s, err := c.Sink(ctx, account, sinks[1].ID); err != nil || s != sinks[1] {
		t.Errorf("Sink = %+v, %v", s, err)
	}
	if _, err := c.Pipeline(ctx, account, "none"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a pipeline that is not there: %v", err)
	}
}

// TestOldCatalog reads a sink made before Basin Catalog had its name.
func TestOldCatalog(t *testing.T) {
	s := cftest.New()
	s.Handle("GET"+base+"sinks/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "x", "name": "old", "type": "r2_data_catalog", "config": nil, "format": nil})
	})
	if got, err := pipelines.NewClient(s.Session()).Sink(t.Context(), account, "x"); err != nil || got.Kind != pipelines.Catalog {
		t.Errorf("Sink = %+v, %v", got, err)
	}
}

// TestCreate makes a stream, two sinks and a pipeline, and deletes the stream, which takes the pipeline along.
func TestCreate(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pipelines.NewClient(s.Session()), t.Context()
	fields, err := pipelines.ParseFields(`{"fields": [{"name": "id", "type": "int64", "required": true}, {"name": "at", "type": "struct", "fields": [{"name": "city", "type": "string"}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.CreateStream(ctx, account, pipelines.Stream{Name: "orders", HTTP: true, Authenticated: true, Origins: []string{"*"}, Fields: fields})
	if err != nil || stream.ID == "" || stream.Endpoint == "" || stream.Worker || !slices.Equal(stream.Origins, []string{"*"}) || stream.Fields[1].TypeText() != "struct<city string>" {
		t.Fatalf("CreateStream = %+v, %v", stream, err)
	}
	table, err := c.CreateSink(ctx, account, pipelines.Sink{Name: "orders_table", Kind: pipelines.Catalog, Bucket: "acme-lakehouse", Namespace: "sales", Table: "orders", Interval: time.Minute}, pipelines.Access{Token: "made-up"})
	if err != nil || table.Table != "orders" || table.Format != pipelines.Parquet || table.Interval != time.Minute {
		t.Fatalf("CreateSink = %+v, %v", table, err)
	}
	files, err := c.CreateSink(ctx, account, pipelines.Sink{Name: "orders_files", Kind: pipelines.Files, Bucket: "acme-customer-records", Jurisdiction: "eu", Path: "orders", Partition: "day=%d", Format: pipelines.JSON, Compression: "gzip"}, pipelines.Access{KeyID: "id", Secret: "made-up"})
	if err != nil || files.Jurisdiction != "eu" || files.Path != "orders" || files.Partition != "day=%d" || files.Compression != "gzip" {
		t.Fatalf("CreateSink = %+v, %v", files, err)
	}
	made, err := c.CreatePipeline(ctx, account, "orders_out", "INSERT INTO orders_table SELECT * FROM orders; INSERT INTO orders_files SELECT * FROM orders")
	if err != nil || made.Status != pipelines.Running {
		t.Fatalf("CreatePipeline = %+v, %v", made, err)
	}
	if _, err := c.CreatePipeline(ctx, account, "none", "INSERT INTO orders_table SELECT * FROM nothing"); err == nil || !strings.Contains(session.Message(err), "nothing") {
		t.Errorf("SQL that reads what is not there: %v", err)
	}
	if err := c.DeleteStream(ctx, account, stream.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pipeline(ctx, account, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Errorf("the pipeline outlives its stream: %v", err)
	}
	for _, id := range []string{table.ID, files.ID} {
		if err := c.DeleteSink(ctx, account, id); err != nil {
			t.Error(err)
		}
	}
	if err := c.DeletePipeline(ctx, account, made.ID); err != nil {
		t.Errorf("deleting what is gone: %v", err)
	}
}

// TestCreateBodies has the bodies as the documentation gives them.
func TestCreateBodies(t *testing.T) {
	s := cftest.New()
	var body map[string]any
	for _, kind := range []string{"streams", "sinks"} {
		s.Handle("POST"+base+kind, func(r *cftest.Request) cftest.Response {
			body = nil
			r.Decode(&body)
			return cftest.Result(map[string]any{"id": "x"})
		})
	}
	c, ctx := pipelines.NewClient(s.Session()), t.Context()
	if _, err := c.CreateStream(ctx, account, pipelines.Stream{Name: "a", Worker: true}); err != nil {
		t.Fatal(err)
	}
	if want := (map[string]any{"name": "a", "format": map[string]any{"type": "json", "unstructured": true}, "http": map[string]any{"enabled": false, "authentication": false}, "worker_binding": map[string]any{"enabled": true}}); !reflect.DeepEqual(body, want) {
		t.Errorf("a stream without fields is sent as %v", body)
	}
	if _, err := c.CreateSink(ctx, account, pipelines.Sink{Name: "b", Kind: pipelines.Files, Bucket: "acme"}, pipelines.Access{KeyID: "id", Secret: "key"}); err != nil {
		t.Fatal(err)
	}
	if want := (map[string]any{"name": "b", "type": "r2", "format": map[string]any{"type": "parquet"}, "config": map[string]any{"account_id": account, "bucket": "acme", "credentials": map[string]any{"access_key_id": "id", "secret_access_key": "key"}}}); !reflect.DeepEqual(body, want) {
		t.Errorf("a sink of files is sent as %v", body)
	}
	if _, err := c.CreateSink(ctx, account, pipelines.Sink{Name: "c", Kind: pipelines.Catalog, Bucket: "acme", Namespace: "n", Table: "t"}, pipelines.Access{Token: "token"}); err != nil {
		t.Fatal(err)
	}
	if want := (map[string]any{"account_id": account, "bucket": "acme", "namespace": "n", "table_name": "t", "token": "token"}); body["type"] != "basin_catalog" || !reflect.DeepEqual(body["config"], want) {
		t.Errorf("a sink of a table is sent as %v", body)
	}
}

func TestParseFields(t *testing.T) {
	renamed := `[{"name":"@timestamp","type":"int64","required":true,"sql_name":"at"},{"name":"region","type":"string","required":false,"metadata_key":"region"}]`
	list, err := pipelines.ParseFields(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if sent, _ := json.Marshal(list); string(sent) != renamed {
		t.Errorf("fields with a column of another name are sent as %s", sent)
	}
	for text, ok := range map[string]bool{
		`[{"name": "a", "type": "string"}]`:             true,
		`{"fields": [{"name": "a", "type": "string"}]}`: true,
		`[{"name": "a", "type": "list", "items": {"type": "struct", "fields": [{"name": "b", "type": "bool"}]}}]`: true,
		``: false, `[]`: false, `{}`: false, `[{"type": "string"}]`: false, `[{"name": "a"}]`: false, `[{"name": "a", "type": "list"}]`: false, `[{"name": "a", "type": "struct"}]`: false,
		`[{"name": "a", "type": "string", "requried": true}]`: false, `[{"name": "a", "type": "string"}] more`: false, `null`: false,
	} {
		if list, err := pipelines.ParseFields(text); (err == nil) != ok || (len(list) > 0) != ok {
			t.Errorf("ParseFields(%s) = %v, %v", text, list, err)
		}
	}
}

func TestValidName(t *testing.T) {
	for name, ok := range map[string]bool{"a": true, "Orders_2026": true, strings.Repeat("a", 128): true, strings.Repeat("a", 129): false, "": false, "my-sink": false, "naïve": false} {
		if pipelines.ValidName(name) != ok {
			t.Errorf("ValidName(%q) = %t", name, !ok)
		}
	}
}

// TestReadOnly says that a pipeline is behind without the button that a session for looking alone would refuse.
func TestReadOnly(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ReadOnlyKey.Provide(cx, true)
		return pipelines.View{Session: cftest.Demo().Session(), AccountID: account}
	}, nsgotest.Size(900, 780), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:pipeline-logs_to_archive", wait)
	app.Press("id:pipeline-logs_to_archive")
	app.WaitFor("text:/has changed since the pipeline started/", wait)
	if app.Exists("id:update") {
		t.Error("it can be updated")
	}
}

// TestUnreadStreams does not say that there are no streams when they did not load.
func TestUnreadStreams(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET"+base+"streams", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	s.Handle("GET"+base+"sinks", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app := start(t, s, 900)
	app.WaitFor("id:pipeline-logs_to_archive", wait)
	app.Press("id:add")
	app.WaitFor("id:pipeline-form", wait)
	app.WaitFor("id:pipeline-into >> text:No sinks", wait)
	if !app.Exists("id:pipeline-from >> text:Choose a stream") {
		t.Errorf("it says %q", app.Texts())
	}
}

// TestPages opens a pipeline, updates it, and goes on to its stream and its sink.
func TestPages(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width)
		app.WaitFor("id:pipeline-logs_to_archive", wait)
		app.Press("id:pipeline-logs_to_archive")
		app.WaitFor("text:/access key has expired/", wait)
		app.WaitFor("id:update", wait)
		app.Press("id:update")
		app.WaitForGone("id:update", wait)
		if app.Exists("text:/access key has expired/") || !app.Exists("id:status >> text:Running") {
			t.Errorf("once updated it says %q", app.Texts())
		}
		app.ScrollIntoView("id:table-app_logs")
		app.Press("id:table-app_logs")
		app.WaitFor("id:unstructured", wait)
		app.Press("id:stream-page >> label:Back")
		app.WaitForGone("id:stream-page", wait)
		app.ScrollIntoView("id:table-logs_archive")
		app.Press("id:table-logs_archive")
		app.WaitFor("id:partition", wait)
		if !app.Exists("id:interval >> text:/^10 /") {
			t.Errorf("the sink says %q", app.Texts())
		}
		app.Press("id:sink-page >> label:Back")
		app.WaitForGone("id:sink-page", wait)
		app.Press("id:pipeline-page >> label:Back")
		app.WaitForGone("id:pipeline-page", wait)
		app.Press("id:tab-streams")
		app.WaitFor("id:stream-clickstream", wait)
		app.Press("id:stream-clickstream")
		app.WaitFor("id:field-tags", wait)
		if !app.Exists("label:Copy Endpoint") {
			t.Error("no way to copy the endpoint")
		}
	}
}

// TestMakeAll makes a stream, a sink and a pipeline between them.
func TestMakeAll(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		s := cftest.Demo()
		app := start(t, s, width)
		app.WaitFor("id:pipeline-logs_to_archive", wait)
		app.Press("id:tab-streams")
		app.WaitFor("label:New stream", wait)
		app.Press("id:add")
		app.WaitFor("id:stream-form", wait)
		app.Type("id:stream-name", "or-ders")
		app.WaitFor("text:Letters, digits and underscores, 128 at most.", wait)
		app.Clear("id:stream-name")
		app.Type("id:stream-name", "orders")
		app.Type("id:stream-origins >> role:textbox", "https://shop.example.com")
		app.Press("id:events-fixed")
		app.WaitFor("id:stream-fields", wait)
		app.Press("id:stream-form-submit")
		app.WaitFor("id:field-user_id", wait)
		if !app.Exists("id:origins >> text:https://shop.example.com") {
			t.Errorf("the website typed and not entered is lost: %q", app.Texts())
		}
		app.Press("id:stream-page >> label:Back")
		app.WaitForGone("id:stream-page", wait)

		app.Press("id:tab-sinks")
		app.WaitFor("label:New sink", wait)
		app.Press("id:add")
		app.WaitFor("id:sink-form", wait)
		app.Type("id:sink-name", "orders_table")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:sink-bucket") })
		app.Press("id:sink-bucket")
		if app.Exists("id:bucket-acme-customer-records") {
			t.Error("a table is offered in a bucket held to a jurisdiction")
		}
		app.Press("id:bucket-acme-lakehouse")
		app.Type("id:sink-namespace", "sales")
		app.Type("id:sink-table", "orders")
		if app.Enabled("id:sink-form-submit") {
			t.Error("a sink can be made without what it writes with")
		}
		app.Type("id:sink-token", "made-up-token")
		app.Press("id:sink-form-submit")
		app.WaitFor("id:namespace", wait)
		app.Press("id:sink-page >> label:Back")
		app.WaitForGone("id:sink-page", wait)

		app.Press("id:tab-pipelines")
		app.WaitFor("label:New pipeline", wait)
		app.Press("id:add")
		app.WaitFor("id:pipeline-form", wait)
		app.Type("id:pipeline-name", "orders_to_table")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:pipeline-from") && app.Enabled("id:pipeline-into") })
		app.Press("id:pipeline-from")
		app.WaitFor("id:from-orders", wait)
		app.Press("id:from-orders")
		app.Press("id:pipeline-into")
		app.WaitFor("id:into-orders_table", wait)
		app.Press("id:into-orders_table")
		app.Press("id:pipeline-form-submit")
		app.WaitFor("id:pipeline-page", wait)
		app.WaitFor("id:table-orders_table", wait)
		made, err := pipelines.NewClient(s.Session()).Pipelines(t.Context(), account)
		if err != nil || len(made) != 3 || made[2].SQL != "INSERT INTO orders_table\nSELECT * FROM orders" {
			t.Errorf("Pipelines = %+v, %v", made, err)
		}
	}
}

// TestMakeFiles makes a sink of files for a bucket whose name is typed, as when the token may not list them.
func TestMakeFiles(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/r2/buckets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.Press("id:tab-sinks")
	app.WaitFor("id:sink-logs_archive", wait)
	app.Press("id:add")
	app.WaitFor("id:sink-form", wait)
	app.Press("id:kind-files")
	app.WaitUntil(wait, func() bool {
		return app.Exists("id:sink-bucket") && app.Find("id:sink-bucket").Props.Role == core.RoleTextField
	})
	app.Type("id:sink-name", "raw")
	app.Type("id:sink-bucket", "missing")
	app.Type("id:sink-folder", "/raw/")
	app.Press("id:format-json")
	app.Type("id:sink-key-id", "id")
	app.Type("id:sink-secret", "made-up")
	app.Press("id:sink-form-submit")
	app.WaitFor("id:sink-form-error", wait)
	app.Clear("id:sink-bucket")
	app.Type("id:sink-bucket", "acme-assets")
	app.Press("id:sink-form-submit")
	app.WaitFor("id:sink-page", wait)
	app.WaitFor("id:path >> text:raw", wait)
}

// TestOwnSQL leaves alone the SQL that the user wrote, and asks before it is lost.
func TestOwnSQL(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("id:pipeline-logs_to_archive", wait)
	app.Press("id:add")
	app.WaitFor("id:pipeline-form", wait)
	app.Focus("id:pipeline-sql")
	app.Type("id:pipeline-sql", "INSERT INTO x SELECT 1")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:pipeline-from") && app.Enabled("id:pipeline-into") })
	app.Press("id:pipeline-from")
	app.WaitFor("id:from-app_logs", wait)
	app.Press("id:from-app_logs")
	app.Press("id:pipeline-into")
	app.WaitFor("id:into-logs_archive", wait)
	app.Press("id:into-logs_archive")
	app.Type("id:pipeline-name", "mine")
	app.Press("id:pipeline-form-submit")
	app.WaitFor("id:pipeline-form-error", wait)
	app.Press("id:pipeline-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:pipeline-form", wait)
}

// TestDelete deletes a stream by its name, and with it the pipeline that reads it.
func TestDelete(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("id:pipeline-logs_to_archive", wait)
	app.Press("id:tab-streams")
	app.WaitFor("id:stream-app_logs", wait)
	app.Press("id:stream-app_logs")
	app.WaitFor("id:stream-page", wait)
	app.Press("label:More for app_logs")
	app.WaitFor("id:delete", wait)
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "app_logs")
	app.Press("id:confirm-action")
	app.WaitForGone("id:stream-page", wait)
	app.WaitForGone("id:stream-app_logs", wait)
	app.Press("id:tab-pipelines")
	app.WaitForGone("id:pipeline-logs_to_archive", wait)
	app.WaitFor("id:pipeline-clicks_to_lakehouse", wait)
}

// TestFailure says why a list does not load, and loads it again.
func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET"+base+"pipelines", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET"+base+"pipelines", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:no-pipelines", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for _, l := range []struct {
		prefix, locale string
		dark           bool
		width          core.Points
	}{{"", "en-US", false, 900}, {"phone-", "en-US", false, 360}, {"dark-", "en-US", true, 900}, {"chinese-", "zh-Hans-CN", false, 900}} {
		app := start(t, cftest.Demo(), l.width, func(e *core.Environment) { e.Locale, e.Dark = l.locale, l.dark })
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(l.prefix + name)
		}
		app.WaitFor("id:pipeline-logs_to_archive", wait)
		shot("pipelines")
		app.Press("id:pipeline-logs_to_archive")
		app.WaitFor("id:table-app_logs", wait)
		shot("pipeline")
		app.Press("id:pipeline-page >> role:button >> nth=0")
		app.WaitForGone("id:pipeline-page", wait)
		app.Press("id:tab-streams")
		app.WaitFor("id:stream-clickstream", wait)
		shot("streams")
		app.Press("id:stream-clickstream")
		app.WaitFor("id:field-tags", wait)
		shot("stream")
		app.Press("id:stream-page >> role:button >> nth=0")
		app.WaitForGone("id:stream-page", wait)
		app.Press("id:add")
		app.WaitFor("id:stream-form", wait)
		app.Type("id:stream-name", "orders")
		app.Press("id:events-fixed")
		app.WaitFor("id:stream-fields", wait)
		shot("stream-form")
		app.Press("id:stream-form-cancel")
		app.WaitForGone("id:stream-form", wait)
		app.Press("id:tab-sinks")
		app.WaitFor("id:sink-clicks_table", wait)
		shot("sinks")
		app.Press("id:sink-logs_archive")
		app.WaitFor("id:partition", wait)
		shot("sink")
		app.Press("id:sink-page >> role:button >> nth=0")
		app.WaitForGone("id:sink-page", wait)
		app.Press("id:add")
		app.WaitFor("id:sink-form", wait)
		app.Type("id:sink-name", "orders_table")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:sink-bucket") })
		shot("sink-form")
		app.Press("id:kind-files")
		app.WaitFor("id:sink-folder", wait)
		shot("sink-form-files")
		app.Press("id:sink-form-cancel")
		app.WaitForGone("id:sink-form", wait)
		app.Press("id:tab-pipelines")
		app.WaitFor("id:pipeline-logs_to_archive", wait)
		app.Press("id:add")
		app.WaitFor("id:pipeline-form", wait)
		app.Type("id:pipeline-name", "orders_to_table")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:pipeline-from") && app.Enabled("id:pipeline-into") })
		app.Press("id:pipeline-from")
		app.Press("id:from-clickstream")
		app.Press("id:pipeline-into")
		app.Press("id:into-clicks_table")
		shot("pipeline-form")
	}
}
