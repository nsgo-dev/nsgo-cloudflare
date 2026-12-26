package vectorize_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	root = "/accounts/{account}/vectorize/v2/indexes"
	lamp = "AC-1042/desk-lamp/1"
)

// start shows the demo account's indexes in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points, change ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	for _, f := range change {
		f(&env)
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return vectorize.View{Session: s.Session(), AccountID: account} }, nsgotest.Size(width, 700), nsgotest.Environment(env))
}

// open goes to an index's page and its tab, "" for the first.
func open(t *testing.T, app *nsgotest.App, index, tab string) {
	t.Helper()
	app.WaitFor("id:index >> text:"+index, 5*time.Second)
	app.Press("id:index >> text:" + index)
	app.WaitFor("id:vector-count", 5*time.Second)
	if tab != "" {
		app.Press("id:tab-" + tab)
	}
	switch {
	case tab == "query":
		app.WaitFor("id:run", 5*time.Second)
	case tab == "vectors" && index != tickets:
		app.WaitFor("id:count", 5*time.Second)
	}
}

// choose opens a menu or a select and presses one of its items.
func choose(app *nsgotest.App, opener, item string) {
	app.Press("id:" + opener)
	app.WaitFor("id:"+item, 5*time.Second)
	app.Press("id:" + item)
}

// says waits for what has this ID to show text.
func says(t *testing.T, app *nsgotest.App, id, text string) {
	t.Helper()
	app.WaitFor("id:"+id, 5*time.Second)
	app.WaitUntil(10*time.Second, func() bool {
		return app.Exists("id:"+id) && strings.Contains(app.Find("id:"+id).Text, text) || app.Exists("id:"+id+" >> text:/"+regexp.QuoteMeta(text)+"/")
	})
}

func TestCreateIndex(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:index", 5*time.Second)
	app.Press("id:create")
	app.WaitFor("id:index-name", 5*time.Second)
	if app.Enabled("id:index-form-submit") {
		t.Fatal("an index without a name can be created")
	}
	app.Type("id:index-name", "Faces")
	if app.Enabled("id:index-form-submit") || !app.Exists("id:index-name-problem") {
		t.Fatal("a name with a capital can be created")
	}
	app.Clear("id:index-name")
	app.Type("id:index-name", docs+"-")
	says(t, app, "index-name-problem", "ending with a letter or digit")
	app.Clear("id:index-name")
	app.Type("id:index-name", docs)
	app.Type("id:index-dimensions", "9")
	if app.WaitFor("id:index-dimensions-problem", 5*time.Second); app.Enabled("id:index-form-submit") {
		t.Fatal("an index of 7689 dimensions can be created")
	}
	// Cloudflare takes no index of fewer than 32.
	app.Clear("id:index-dimensions")
	app.Type("id:index-dimensions", "31")
	if app.WaitFor("id:index-dimensions-problem", 5*time.Second); app.Enabled("id:index-form-submit") {
		t.Fatal("an index of 31 dimensions can be created")
	}
	says(t, app, "index-dimensions-problem", "From 32 to 1,536")
	app.Clear("id:index-dimensions")
	app.Type("id:index-dimensions", "512")
	choose(app, "index-metric", "metric-dot-product")
	app.Press("id:index-form-submit")
	says(t, app, "index-form-error", "duplicate_name")
	app.Type("id:index-name", "-2")
	app.Type("id:index-description", "People in pictures")
	app.Press("id:index-form-submit")
	app.WaitFor("id:vector-count", 5*time.Second)
	c := vectorize.NewClient(s.Session())
	i, err := c.Get(t.Context(), account, docs+"-2")
	if err != nil || i.Dimensions != 512 || i.Metric != vectorize.DotProduct || i.Description != "People in pictures" {
		t.Fatalf("created %+v, %v", i, err)
	}
	says(t, app, "processed", "Never")

	app.Press("label:Back")
	app.WaitFor("id:index >> text:"+docs+"-2", 5*time.Second)
	app.Press("id:create")
	app.WaitFor("id:index-name", 5*time.Second)
	app.Type("id:index-name", "small")
	choose(app, "index-model", "model-0")
	app.WaitForGone("id:index-dimensions", 5*time.Second)
	app.Press("id:index-form-submit")
	app.WaitFor("id:index-page >> text:"+vectorize.Presets[0].Model, 5*time.Second)
	if i, err = c.Get(t.Context(), account, "small"); err != nil || i.Dimensions != 384 || i.Preset != vectorize.Presets[0].Model {
		t.Fatalf("created %+v, %v", i, err)
	}
}

func TestSearchIndexes(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("id:index", 5*time.Second)
	app.Type("id:search", "product")
	app.WaitForGone("text:"+docs, 5*time.Second)
	app.Type("id:search", "zz")
	app.WaitFor("id:no-match", 5*time.Second)
}

func TestDeleteIndex(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, products, "")
	choose(app, "more", "delete-index")
	app.WaitFor("id:confirm-name", 5*time.Second)
	if app.Enabled("id:confirm-action") {
		t.Fatal("an index can be deleted without typing its name")
	}
	app.Type("id:confirm-name", products)
	app.Press("id:confirm-action")
	app.WaitFor("id:index >> text:"+docs, 5*time.Second)
	app.WaitForGone("id:index >> text:"+products, 5*time.Second)
}

// TestMetadata adds and deletes metadata indexes, which show once the index has taken them in.
func TestMetadata(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, products, "")
	app.WaitFor("id:property-category", 5*time.Second)
	app.Press("id:add-property")
	app.WaitFor("id:property-name", 5*time.Second)
	app.Type("id:property-name", "price")
	if app.Enabled("id:property-form-submit") || !app.Exists("id:property-problem") {
		t.Fatal("a property can be indexed twice")
	}
	app.Clear("id:property-name")
	app.Type("id:property-name", "$x")
	if app.Enabled("id:property-form-submit") || !app.Exists("id:property-problem") {
		t.Fatal("a property that starts with $ can be indexed")
	}
	app.Clear("id:property-name")
	app.Type("id:property-name", "image.width")
	choose(app, "property-type", "type-number")
	app.Press("id:property-form-submit")
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitFor("id:property-image.width", 10*time.Second)
	app.WaitForGone("id:processing", 5*time.Second)
	says(t, app, "property-image.width", "Number")

	app.Press("id:delete-property-category")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitForGone("id:property-category", 10*time.Second)
	app.WaitForGone("id:processing", 5*time.Second)
}

// TestVectorList loads all pages, searches, and deletes a selection.
func TestVectorList(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, docs, "vectors")
	says(t, app, "count", "1,000 of 1,320")
	app.Press("id:load-more")
	app.WaitForGone("id:load-more", 5*time.Second)
	says(t, app, "count", "1,320 vectors")
	app.Type("id:search", "ja/releases/regions#1")
	app.WaitForGone("id:vector-en/guides/install#0", 5*time.Second)
	says(t, app, "count", "6 of 1,320 vectors")
	app.Press("label:Select ja/releases/regions#1")
	app.WaitFor("id:selected", 5*time.Second)
	app.Press("id:select-all")
	says(t, app, "selected", "6")
	app.Press("id:clear-selection")
	app.WaitFor("id:search", 5*time.Second)
	app.Press("label:Select ja/releases/regions#1")
	app.WaitFor("id:select-all", 5*time.Second)
	app.Press("id:select-all")
	app.Press("id:delete-vectors")
	app.WaitFor("id:confirm-action", 5*time.Second)
	says(t, app, "confirm", "6 vectors")
	says(t, app, "confirm", "3 more")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-id-match", 5*time.Second)
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitForGone("id:processing", 10*time.Second)
	// The list was read again, as far as it was loaded.
	says(t, app, "count", "1,314 vectors")
	app.WaitForGone("id:load-more", 5*time.Second)
	app.Press("id:tab-overview")
	says(t, app, "vector-count", "1,314")
	if i, err := vectorize.NewClient(s.Session()).Info(t.Context(), account, docs); err != nil || i.Vectors != 1314 {
		t.Fatalf("left %+v, %v", i, err)
	}
}

// TestExpiredCursor starts the list again when Cloudflare no longer goes on with it.
func TestExpiredCursor(t *testing.T) {
	s := cftest.Demo()
	asked := []string{}
	s.Handle("GET "+root+"/{index}/list", func(r *cftest.Request) cftest.Response {
		cursor := r.URL.Query().Get("cursor")
		asked = append(asked, cursor)
		if cursor == "" && len(asked) == 1 {
			return cftest.Result(map[string]any{"count": 1, "totalCount": 2, "isTruncated": true, "vectors": []any{map[string]any{"id": "a"}}, "nextCursor": "old", "cursorExpirationTimestamp": "2020-01-01T00:00:00.000000000+00:00"})
		}
		if cursor == "" {
			return cftest.Result(map[string]any{"count": 1, "totalCount": 2, "isTruncated": true, "vectors": []any{map[string]any{"id": "a"}}, "nextCursor": "new", "cursorExpirationTimestamp": "2099-01-01T00:00:00.000000000+00:00"})
		}
		return cftest.Result(map[string]any{"count": 1, "totalCount": 2, "isTruncated": false, "vectors": []any{map[string]any{"id": "b"}}, "nextCursor": nil})
	})
	app := start(t, s, 900)
	open(t, app, products, "vectors")
	app.Press("id:load-more")
	app.WaitFor("id:vector >> text:b", 5*time.Second)
	says(t, app, "count", "2 vectors")
	if !slices.Equal(asked, []string{"", "", "new"}) {
		t.Fatalf("asked with cursors %q", asked)
	}
}

func TestVectorPage(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, products, "vectors")
	app.Type("id:search", "nowhere")
	app.WaitFor("id:open-id", 5*time.Second)
	app.Press("id:open-id")
	app.WaitFor("id:not-found", 5*time.Second)
	if app.Exists("id:find-similar") {
		t.Fatal("a vector that is not there has actions")
	}
	app.Press("label:Back")
	app.WaitFor("id:search", 5*time.Second)
	app.Clear("id:search")
	app.Press("id:vector >> text:" + lamp)
	app.WaitFor("id:vector-metadata", 5*time.Second)
	says(t, app, "vector-namespace", "None")
	choose(app, "more", "copy-json")
	var v vectorize.Vector
	if text := app.Clipboard; json.Unmarshal([]byte(text), &v) != nil || v.ID != lamp || len(v.Values) != 32 || !strings.Contains(string(v.Metadata), "lighting") {
		t.Fatalf("copied %q", text)
	}
	app.WaitForGone("id:copy-json", 5*time.Second)

	app.Press("id:find-similar")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:match")) == 10 })
	says(t, app, "results", lamp)
	app.Press("id:match >> text:" + lamp)
	app.WaitFor("id:vector-metadata", 5*time.Second)
	choose(app, "more", "delete-vector")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:vector-page", 5*time.Second)
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitForGone("id:processing", 10*time.Second)
	if got, err := vectorize.NewClient(s.Session()).Vectors(t.Context(), account, products, lamp); err != nil || len(got) != 0 {
		t.Fatalf("after deleting it: %+v, %v", got, err)
	}
}

func TestQueryView(t *testing.T) {
	s := cftest.Demo()
	var sent []map[string]any
	stored, err := vectorize.NewClient(s.Session()).Vectors(t.Context(), account, products, lamp)
	if err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	open(t, app, products, "query")
	app.WaitFor("id:no-query", 5*time.Second)
	if app.Enabled("id:run") {
		t.Fatal("a query without a vector can run")
	}
	app.Type("id:query-vector", "[1, x]")
	says(t, app, "vector-problem", "Not a list")
	app.Clear("id:query-vector")
	app.Type("id:query-vector", "1, 2, 3")
	says(t, app, "vector-problem", "3 numbers, not 32")
	app.Clear("id:query-vector")
	text, _ := json.Marshal(stored[0].Values)
	app.Type("id:query-vector", string(text))
	app.WaitForGone("id:vector-problem", 5*time.Second)
	says(t, app, "filterable", "category, inStock, price")
	app.Type("id:query-filter", `{"category": `)
	if app.WaitFor("id:filter-problem", 5*time.Second); app.Enabled("id:run") {
		t.Fatal("half a filter can be sent")
	}
	app.Type("id:query-filter", `"lighting"}`)
	app.WaitForGone("id:filter-problem", 5*time.Second)
	app.Press("id:run")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:match")) == 10 })
	says(t, app, "results", `"category":"lighting"`)

	// More than a query with all metadata may return.
	choose(app, "return-metadata", "return-none")
	app.Clear("id:query-top")
	app.Type("id:query-top", "80")
	app.Press("id:return-values")
	s.Handle("POST "+root+"/{index}/query", func(r *cftest.Request) cftest.Response {
		var in map[string]any
		r.Decode(&in)
		sent = append(sent, in)
		if len(sent) == 1 {
			return cftest.Result(map[string]any{"count": 0, "matches": []any{}})
		}
		return cftest.Refuse(http.StatusBadRequest, 40099, "vectorize.query.refused")
	})
	app.Type("id:query-namespace", "shop")
	app.Press("id:near-id")
	app.WaitFor("id:query-id", 5*time.Second)
	if app.Enabled("id:run") {
		t.Fatal("a query without an ID can run")
	}
	app.Type("id:query-id", lamp)
	app.Press("id:run")
	app.WaitFor("id:no-results", 5*time.Second)
	if q := sent[0]; q["vectorId"] != lamp || q["vector"] != nil || q["topK"] != 50.0 || q["namespace"] != "shop" || q["returnValues"] != true || q["returnMetadata"] != "none" {
		t.Fatalf("sent %v", q)
	}
	app.Press("id:run")
	says(t, app, "query-error", "vectorize.query.refused")
	// What was asked is there again after a look at the overview.
	app.Press("id:tab-overview")
	app.WaitFor("id:vector-count", 5*time.Second)
	app.Press("id:tab-query")
	app.WaitFor("id:query-id", 5*time.Second)
	if app.Find("id:query-id").Text != lamp {
		t.Fatal("the query is gone after another tab")
	}
}

// TestQueryAgain asks again with Return while a query is on its way: the answer to the last one shows.
func TestQueryAgain(t *testing.T) {
	s, release := cftest.Demo(), make(chan struct{})
	asked := make(chan string, 2)
	s.Handle("POST "+root+"/{index}/query", func(r *cftest.Request) cftest.Response {
		var in struct{ VectorID string }
		r.Decode(&in)
		asked <- in.VectorID
		<-release
		return cftest.Result(map[string]any{"count": 1, "matches": []any{map[string]any{"id": "near-" + in.VectorID, "score": 1}}})
	})
	app := start(t, s, 900)
	open(t, app, products, "query")
	app.Press("id:near-id")
	app.WaitFor("id:query-id", 5*time.Second)
	app.Type("id:query-id", "a")
	app.Press("id:run")
	if id := <-asked; id != "a" {
		t.Fatalf("asked for %q", id)
	}
	app.Type("id:query-id", "b")
	app.Submit("id:query-id")
	close(release)
	app.WaitFor("id:match >> text:near-ab", 5*time.Second)
}

// file writes lines to a file that the app is given when it asks for one.
func file(t *testing.T, app *nsgotest.App, name, text string, temporary bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: name, Path: path, Size: int64(len(text)), Temporary: temporary}}
	}
	return path
}

func TestAddVectors(t *testing.T) {
	s := cftest.Demo()
	c := vectorize.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, products, "")
	add := vectors(3)
	add[2].ID = lamp
	good, err := vectorize.Encode(add...)
	if err != nil {
		t.Fatal(err)
	}

	for name, one := range map[string]struct{ text, says string }{
		"no JSON":        {string(good) + "nothing", "Line 4 is not"},
		"no ID":          {`{"values":[]}`, "line 1 has no ID"},
		"long ID":        {`{"id":"` + strings.Repeat("a", 65) + `"}`, "ID on line 1"},
		"long namespace": {`{"id":"a","namespace":"` + strings.Repeat("a", 65) + `"}`, "namespace on line 1"},
		"size":           {`{"id":"a","values":[1]}`, "line 1 has 1 value, not 32"},
		"long metadata":  {strings.TrimSuffix(strings.Split(string(good), "\n")[0], "}") + `,"metadata":{"a":"` + strings.Repeat("a", 10300) + `"}}`, "metadata on line 1"},
		"empty":          {"\n", "No vectors"},
	} {
		path := file(t, app, "bad.ndjson", one.text, name == "no JSON")
		app.Press("id:add-vectors")
		app.WaitFor("id:import-problem", 5*time.Second)
		if got := app.Find("id:import-problem").Text; !strings.Contains(got, one.says) || app.Enabled("id:import-form-submit") {
			t.Fatalf("%s: %q", name, got)
		}
		app.Press("id:import-form-cancel")
		app.WaitForGone("id:import-form", 5*time.Second)
		if _, err := os.Stat(path); os.IsNotExist(err) != (name == "no JSON") {
			t.Fatalf("%s: the file after the dialog: %v", name, err)
		}
	}

	path := file(t, app, "more.ndjson", string(good), true)
	app.Press("id:add-vectors")
	says(t, app, "import-count", "3 vectors")
	// What is stored stays, unless the user says otherwise.
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", 5*time.Second)
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitForGone("id:processing", 10*time.Second)
	says(t, app, "vector-count", "50")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a temporary file is left: %v", err)
	}
	if v, err := c.Vectors(t.Context(), account, products, lamp); err != nil || v[0].Metadata == nil {
		t.Fatalf("skipping replaced %+v, %v", v, err)
	}

	file(t, app, "more.ndjson", string(good), false)
	app.Press("id:add-vectors")
	says(t, app, "import-count", "3 vectors")
	app.Press("id:import-replace")
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", 5*time.Second)
	app.WaitFor("id:processing", 5*time.Second)
	app.WaitForGone("id:processing", 10*time.Second)
	says(t, app, "vector-count", "50")
	if v, err := c.Vectors(t.Context(), account, products, lamp); err != nil || v[0].Metadata != nil {
		t.Fatalf("replacing left %+v, %v", v, err)
	}
}

// TestAddFails keeps the dialog, with how many went, when a later request is refused.
func TestAddFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, products, "")
	good, err := vectorize.Encode(vectors(vectorize.MaxBatch + 1)...)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	s.Handle("POST "+root+"/{index}/insert", func(*cftest.Request) cftest.Response {
		if asked++; asked == 1 {
			return cftest.Result(map[string]any{"mutationId": "first"})
		}
		return cftest.Refuse(http.StatusBadRequest, 40099, "vectorize.insert.refused")
	})
	file(t, app, "many.ndjson", string(good), false)
	app.Press("id:add-vectors")
	says(t, app, "import-count", "5,001 vectors")
	app.Press("id:import-form-submit")
	says(t, app, "import-form-error", "vectorize.insert.refused")
	says(t, app, "import-count", "5,000 of 5,001")
	if !app.Exists("id:processing") {
		t.Fatal("what went is not said to be processed")
	}
}

// TestFailure says why the indexes do not load, and loads them on Retry.
func TestFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET "+root, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET "+root, func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	app.Press("id:retry")
	app.WaitFor("id:no-indexes", 5*time.Second)
}

// TestGone says on an open index's page that it was deleted elsewhere.
func TestGone(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:index >> text:"+tickets, 5*time.Second)
	if err := vectorize.NewClient(s.Session()).Delete(t.Context(), account, tickets); err != nil {
		t.Fatal(err)
	}
	app.Press("id:index >> text:" + tickets)
	app.WaitFor("text:/has been deleted/", 5*time.Second)
}

// TestGoneWhileWriting stops waiting for a write of an index that was deleted elsewhere.
func TestGoneWhileWriting(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, products, "")
	app.WaitFor("id:delete-property-category", 5*time.Second)
	app.Press("id:delete-property-category")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:processing", 5*time.Second)
	if err := vectorize.NewClient(s.Session()).Delete(t.Context(), account, products); err != nil {
		t.Fatal(err)
	}
	app.WaitForGone("id:processing", 10*time.Second)
	app.WaitFor("text:/has been deleted/", 5*time.Second)
}

// TestWriteGoesOn leaves an index's page before its write is taken in, and finds it followed again there.
func TestWriteGoesOn(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, products, "")
	app.WaitFor("id:delete-property-category", 5*time.Second)
	app.Press("id:delete-property-category")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:processing", 5*time.Second)
	app.Press("label:Back")
	app.WaitForGone("id:index-page", 5*time.Second)
	open(t, app, products, "")
	app.WaitForGone("id:property-category", 10*time.Second)
	app.WaitForGone("id:processing", 10*time.Second)
}

// TestPhone goes through an index in a narrow window.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, products, "vectors")
	app.Press("label:Select " + lamp)
	app.WaitFor("id:delete-vectors", 5*time.Second)
	app.Press("id:clear-selection")
	app.WaitFor("id:search", 5*time.Second)
	app.Press("id:vector >> text:" + lamp)
	app.WaitFor("id:find-similar", 5*time.Second)
	app.Press("id:find-similar")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:match")) == 10 })
	app.Press("id:tab-overview")
	app.WaitFor("id:add-property", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("id:create", 5*time.Second)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	pages := func(t *testing.T, app *nsgotest.App, prefix string) {
		app.WaitFor("id:index", 5*time.Second)
		shot(app, prefix+"indexes")
		app.Press("id:create")
		app.WaitFor("id:index-name", 5*time.Second)
		app.Type("id:index-name", "acme-faces")
		shot(app, prefix+"create")
		app.Press("id:index-form-cancel")
		open(t, app, products, "")
		app.WaitFor("id:property-category", 5*time.Second)
		shot(app, prefix+"overview")
		app.Press("id:add-property")
		app.WaitFor("id:property-name", 5*time.Second)
		shot(app, prefix+"add-property")
		app.Press("id:property-form-cancel")
		app.WaitForGone("id:property-form", 5*time.Second)
		app.Press("id:tab-vectors")
		app.WaitFor("id:count", 5*time.Second)
		app.Type("id:search", "lamp")
		shot(app, prefix+"vectors")
		app.Press("id:vector >> text:" + lamp)
		app.WaitFor("id:find-similar", 5*time.Second)
		shot(app, prefix+"vector")
		app.Press("id:find-similar")
		app.WaitFor("id:results", 5*time.Second)
		shot(app, prefix+"query")
	}
	t.Run("wide", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		pages(t, app, "wide-")
	})
	t.Run("phone", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		pages(t, app, "phone-")
		app.ScrollIntoView("id:match >> text:AC-1043/clamp-mount/3")
		shot(app, "phone-results")
	})
	t.Run("chinese", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Locale = "zh-Hans" })
		app.WaitFor("text:创建索引", 5*time.Second)
		pages(t, app, "chinese-")
	})
	t.Run("dark", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Dark = true })
		pages(t, app, "dark-")
	})
	t.Run("writing", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, docs, "vectors")
		app.Press("label:Select en/guides/install#0")
		app.Press("label:Select en/guides/install#1")
		app.WaitFor("id:selected", 5*time.Second)
		shot(app, "selected")
		app.Press("id:delete-vectors")
		app.WaitFor("id:confirm-action", 5*time.Second)
		shot(app, "delete-vectors")
		app.Press("id:confirm-action")
		app.WaitFor("id:processing", 5*time.Second)
		app.Screenshot("processing")
		choose(app, "more", "delete-index")
		app.WaitFor("id:confirm-name", 5*time.Second)
		shot(app, "delete-index")
	})
	t.Run("import", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, products, "query")
		shot(app, "no-query")
		app.Type("id:query-vector", "[0.1, 0.2]")
		app.Type("id:query-filter", "{")
		shot(app, "query-problems")
		good, err := vectorize.Encode(vectors(3)...)
		if err != nil {
			t.Fatal(err)
		}
		file(t, app, "new-products.ndjson", string(good), false)
		app.Press("id:add-vectors")
		app.WaitFor("id:import-count", 5*time.Second)
		shot(app, "import")
		app.Press("id:import-form-cancel")
		app.WaitForGone("id:import-form", 5*time.Second)
		file(t, app, "embeddings.jsonl", `{"id":"a","values":[1]}`, false)
		app.Press("id:add-vectors")
		app.WaitFor("id:import-problem", 5*time.Second)
		shot(app, "import-problem")
	})
	t.Run("empty", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		open(t, app, tickets, "")
		shot(app, "empty-overview")
		app.Press("id:tab-vectors")
		app.WaitFor("id:no-vectors", 5*time.Second)
		shot(app, "empty-vectors")
	})
}
