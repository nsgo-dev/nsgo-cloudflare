package vectorize_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	account  = cftest.AccountID
	docs     = "acme-docs-search"
	products = "product-images"
	tickets  = "support-tickets"
)

func client(t *testing.T) (*vectorize.Client, *cftest.Server, context.Context) {
	t.Helper()
	s := cftest.Demo()
	return vectorize.NewClient(s.Session()), s, t.Context()
}

// settled asks until the index has taken in mutation.
func settled(t *testing.T, c *vectorize.Client, index, mutation string) vectorize.Info {
	t.Helper()
	for range 5 {
		i, err := c.Info(t.Context(), account, index)
		if err != nil {
			t.Fatal(err)
		}
		if i.Mutation == mutation && mutation != "" {
			if i.Processed.IsZero() {
				t.Fatal("taken in at no time")
			}
			return i
		}
	}
	t.Fatalf("%s never took in %q", index, mutation)
	return vectorize.Info{}
}

// vectors are n of the products' size, with IDs new-0 and so on.
func vectors(n int) []vectorize.Vector {
	list := make([]vectorize.Vector, n)
	for i := range list {
		list[i] = vectorize.Vector{ID: fmt.Sprintf("new-%d", i), Values: make([]float32, 32)}
		list[i].Values[i%32] = 1
	}
	return list
}

func encode(t *testing.T, list ...vectorize.Vector) *bytes.Reader {
	t.Helper()
	data, err := vectorize.Encode(list...)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(data)
}

func TestIndexes(t *testing.T) {
	c, s, ctx := client(t)
	list, err := c.Indexes(ctx, account)
	if err != nil || len(list) != 3 || list[0].Name != docs || list[0].Preset != "@cf/baai/bge-base-en-v1.5" || list[0].Dimensions != 768 || list[1].Metric != vectorize.Euclidean {
		t.Fatalf("Indexes = %+v, %v", list, err)
	}
	made, err := c.Create(ctx, account, vectorize.Index{Name: "faces", Description: "Faces", Dimensions: 512, Metric: vectorize.DotProduct})
	if err != nil || made.Dimensions != 512 || made.Metric != vectorize.DotProduct || made.Description != "Faces" || made.Created.IsZero() {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	for i, p := range vectorize.Presets {
		made, err := c.Create(ctx, account, vectorize.Index{Name: fmt.Sprintf("preset-%d", i), Preset: p.Model, Dimensions: 7})
		if err != nil || made.Preset != p.Model || made.Dimensions != p.Dimensions || made.Metric != p.Metric {
			t.Fatalf("Create for %s = %+v, %v", p.Model, made, err)
		}
	}

	// A name that is taken is refused, and asked for only once.
	before := len(s.Requests())
	_, err = c.Create(ctx, account, vectorize.Index{Name: "faces", Dimensions: 512})
	if e, ok := session.AsAPIError(err); !ok || e.Status != http.StatusConflict || len(s.Requests())-before != 1 {
		t.Fatalf("a taken name: %v after %d requests", err, len(s.Requests())-before)
	}
	if _, err = c.Create(ctx, account, vectorize.Index{Name: "tiny", Dimensions: 8}); err == nil || !strings.Contains(err.Error(), "[32, 1536]") {
		t.Fatalf("8 dimensions: %v", err)
	}

	if got, err := c.Get(ctx, account, "faces"); err != nil || got != made {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if err := c.Delete(ctx, account, "faces"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"faces", "never-was"} {
		if err := c.Delete(ctx, account, name); err != nil {
			t.Fatalf("deleting %s, which is gone: %v", name, err)
		}
	}
	if _, err := c.Get(ctx, account, "never-was"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Get of no index: %v", err)
	}
}

func TestCheckName(t *testing.T) {
	c, s, ctx := client(t)
	for _, name := range []string{"ab", "a1", "a-b_c", strings.Repeat("a", 64)} {
		if err := vectorize.CheckName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "a", "1a", "-a", "a-", "a_", "Ab", "a b", "a/b", "né", strings.Repeat("a", 65)} {
		if _, err := c.Create(ctx, account, vectorize.Index{Name: name, Dimensions: 32}); !errors.Is(err, vectorize.ErrName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if sent := s.Requests(); len(sent) > 0 {
		t.Fatalf("names no index can have were sent: %v", sent)
	}
}

func TestMetadataIndexes(t *testing.T) {
	c, _, ctx := client(t)
	list, err := c.MetadataIndexes(ctx, account, products)
	want := []vectorize.MetadataIndex{{Property: "category", Type: vectorize.String}, {Property: "inStock", Type: vectorize.Boolean}, {Property: "price", Type: vectorize.Number}}
	if err != nil || !slices.Equal(list, want) {
		t.Fatalf("MetadataIndexes = %+v, %v", list, err)
	}
	mutation, err := c.AddMetadataIndex(ctx, account, products, vectorize.MetadataIndex{Property: "image.width", Type: vectorize.Number})
	if err != nil {
		t.Fatal(err)
	}
	settled(t, c, products, mutation)
	if list, err = c.MetadataIndexes(ctx, account, products); err != nil || !slices.Contains(list, vectorize.MetadataIndex{Property: "image.width", Type: vectorize.Number}) {
		t.Fatalf("after adding one: %+v, %v", list, err)
	}
	if mutation, err = c.DeleteMetadataIndex(ctx, account, products, "category"); err != nil {
		t.Fatal(err)
	}
	settled(t, c, products, mutation)
	if list, err = c.MetadataIndexes(ctx, account, products); err != nil || len(list) != 3 || list[0].Property != "image.width" {
		t.Fatalf("after deleting one: %+v, %v", list, err)
	}
}

func TestList(t *testing.T) {
	c, _, ctx := client(t)
	first, err := c.List(ctx, account, docs, "")
	if err != nil || len(first.IDs) != vectorize.MaxPage || first.Total != 1320 || first.Cursor == "" || first.Expires.IsZero() {
		t.Fatalf("the first page has %d of %d, cursor %q until %v, %v", len(first.IDs), first.Total, first.Cursor, first.Expires, err)
	}
	// The next page is of the same list, whatever was deleted since.
	mutation, err := c.DeleteVectors(ctx, account, docs, first.IDs...)
	if err != nil {
		t.Fatal(err)
	}
	if i := settled(t, c, docs, mutation); i.Vectors != 320 {
		t.Fatalf("%d vectors are left", i.Vectors)
	}
	last, err := c.List(ctx, account, docs, first.Cursor)
	if err != nil || len(last.IDs) != 320 || last.Cursor != "" || slices.Contains(first.IDs, last.IDs[0]) {
		t.Fatalf("the last page has %d, cursor %q, %v", len(last.IDs), last.Cursor, err)
	}
	if page, err := c.List(ctx, account, tickets, ""); err != nil || len(page.IDs) != 0 || page.Cursor != "" {
		t.Fatalf("an empty index: %+v, %v", page, err)
	}
}

func TestVectors(t *testing.T) {
	c, s, ctx := client(t)
	page, err := c.List(ctx, account, docs, "")
	if err != nil {
		t.Fatal(err)
	}
	ids := append(slices.Clone(page.IDs[:45]), "missing")
	before := len(s.Requests())
	list, err := c.Vectors(ctx, account, docs, ids...)
	if err != nil || len(list) != 45 || len(s.Requests())-before != 3 {
		t.Fatalf("%d vectors, %v after %d requests", len(list), err, len(s.Requests())-before)
	}
	var metadata struct{ Section, URL string }
	if v := list[0]; v.ID != ids[0] || v.Namespace != "en" || len(v.Values) != 768 || json.Unmarshal(v.Metadata, &metadata) != nil || metadata.Section != "guides" || metadata.URL == "" {
		t.Fatalf("the first is %+v", v)
	}
	// What was read can be written again as it was.
	first := list[0]
	if n, err := vectorize.Check(ctx, encode(t, list...), 768); n != 45 || err != nil {
		t.Fatalf("Check = %d, %v", n, err)
	}
	written, err := c.Upsert(ctx, account, docs, encode(t, first), nil)
	if err != nil {
		t.Fatal(err)
	}
	settled(t, c, docs, written.Mutation)
	if again, err := c.Vectors(ctx, account, docs, first.ID); err != nil || !slices.Equal(again[0].Values, first.Values) || !bytes.Equal(again[0].Metadata, first.Metadata) {
		t.Fatalf("written again: %+v, %v", again, err)
	}
}

// TestEncode writes text as it is, for a person who copies it.
func TestEncode(t *testing.T) {
	text, err := vectorize.Encode(vectorize.Vector{ID: "a&b", Values: []float32{1}, Metadata: json.RawMessage(`{"url":"https://example.com/?a=1&b=<2>"}`)})
	if want := `{"id":"a&b","values":[1],"metadata":{"url":"https://example.com/?a=1&b=<2>"}}` + "\n"; err != nil || string(text) != want {
		t.Fatalf("Encode = %s, %v", text, err)
	}
}

// TestDeleteFails says what is on its way out when only some of the requests went through.
func TestDeleteFails(t *testing.T) {
	c, s, ctx := client(t)
	asked := 0
	s.Handle("POST /accounts/{account}/vectorize/v2/indexes/{index}/delete_by_ids", func(*cftest.Request) cftest.Response {
		if asked++; asked == 1 {
			return cftest.Result(map[string]any{"mutationId": "first"})
		}
		return cftest.Refuse(http.StatusBadRequest, 40007, "too many ids in payload")
	})
	if mutation, err := c.DeleteVectors(ctx, account, docs, make([]string, 250)...); mutation != "first" || err == nil || asked != 2 {
		t.Fatalf("DeleteVectors = %q, %v after %d requests", mutation, err, asked)
	}
}

func TestWrites(t *testing.T) {
	c, s, ctx := client(t)
	const lamp = "AC-1042/desk-lamp/1"
	add := vectors(2)
	add[1].ID, add[1].Metadata = lamp, json.RawMessage(`{"price":5}`)

	written, err := c.Insert(ctx, account, products, encode(t, add...), nil)
	if err != nil || written.Vectors != 2 {
		t.Fatalf("Insert = %+v, %v", written, err)
	}
	if i := settled(t, c, products, written.Mutation); i.Vectors != 49 {
		t.Fatalf("%d vectors after inserting one new", i.Vectors)
	}
	if v, err := c.Vectors(ctx, account, products, lamp); err != nil || bytes.Equal(v[0].Metadata, add[1].Metadata) {
		t.Fatalf("Insert replaced a vector: %+v, %v", v, err)
	}
	if written, err = c.Upsert(ctx, account, products, encode(t, add...), nil); err != nil {
		t.Fatal(err)
	}
	settled(t, c, products, written.Mutation)
	if v, err := c.Vectors(ctx, account, products, lamp); err != nil || !bytes.Equal(v[0].Metadata, add[1].Metadata) || !slices.Equal(v[0].Values, add[1].Values) {
		t.Fatalf("Upsert left a vector: %+v, %v", v, err)
	}

	// More than a request takes goes in as many as it needs.
	before := len(s.Requests())
	var counts []int
	written, err = c.Insert(ctx, account, products, encode(t, vectors(vectorize.MaxBatch*2+1)...), func(w vectorize.Written) { counts = append(counts, w.Vectors) })
	if err != nil || written.Vectors != 10001 || !slices.Equal(counts, []int{5000, 10000, 10001}) || len(s.Requests())-before != 3 {
		t.Fatalf("%+v, %v, heard of %v", written, err, counts)
	}

	// One that is refused after others went says how many did.
	bad := vectors(vectorize.MaxBatch + 1)
	bad[vectorize.MaxBatch].Values = []float32{1}
	written, err = c.Insert(ctx, account, products, encode(t, bad...), nil)
	if e, ok := session.AsAPIError(err); !ok || !strings.Contains(e.Error(), "expected 32 dimensions") || written.Vectors != vectorize.MaxBatch || written.Mutation == "" {
		t.Fatalf("%+v, %v", written, err)
	}
	if written, err = c.Insert(ctx, account, products, strings.NewReader("\n \n"), nil); err != nil || written != (vectorize.Written{}) {
		t.Fatalf("nothing to insert: %+v, %v", written, err)
	}
}

func TestCheck(t *testing.T) {
	ctx := t.Context()
	good := `{"id":"a","values":[1,2]}`
	for name, c := range map[string]struct {
		text string
		n    int
		bad  vectorize.LineError
	}{
		"two, with blank lines and a mark": {"\uFEFF" + good + "\r\n\r\n" + good, 2, vectorize.LineError{}},
		"nothing":                          {"", 0, vectorize.LineError{}},
		"no JSON":                          {good + "\n\nid,values", 1, vectorize.LineError{Line: 3, Problem: vectorize.NotVector}},
		"an array":                         {"[" + good + "]", 0, vectorize.LineError{Line: 1, Problem: vectorize.NotVector}},
		"no ID":                            {`{"values":[1,2]}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.NoID, Values: 2}},
		"a long ID":                        {`{"id":"` + strings.Repeat("é", 33) + `","values":[1,2]}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.LongID, Values: 2}},
		"a long namespace":                 {`{"id":"a","namespace":"` + strings.Repeat("n", 65) + `","values":[1,2]}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.LongNamespace, Values: 2}},
		"another size":                     {`{"id":"a","values":[1,2,3]}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.WrongSize, Values: 3}},
		"metadata that is no object":       {`{"id":"a","values":[1,2],"metadata":[1]}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.NotVector, Values: 2}},
		"long metadata":                    {`{"id":"a","values":[1,2],"metadata":{"a":"` + strings.Repeat("x", 10240) + `"}}`, 0, vectorize.LineError{Line: 1, Problem: vectorize.LongMetadata, Values: 2}},
		"a line without end":               {good + "\n" + strings.Repeat("1", 2<<20), 1, vectorize.LineError{Line: 2, Problem: vectorize.NotVector}},
	} {
		n, err := vectorize.Check(ctx, strings.NewReader(c.text), 2)
		bad, _ := errors.AsType[*vectorize.LineError](err)
		if n != c.n || (bad == nil) != (c.bad.Line == 0) || bad != nil && *bad != c.bad {
			t.Errorf("%s: %d, %v", name, n, err)
		}
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := vectorize.Check(stopped, strings.NewReader(good), 2); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}

func TestQuery(t *testing.T) {
	c, _, ctx := client(t)
	const lamp = "AC-1042/desk-lamp/1"
	found, err := c.Query(ctx, account, products, vectorize.Query{ID: lamp})
	if err != nil || len(found) != vectorize.DefaultTopK || found[0].ID != lamp || found[0].Score != 0 || found[0].Metadata != nil || found[0].Values != nil || found[1].Score > found[2].Score {
		t.Fatalf("near a stored one: %+v, %v", found, err)
	}
	stored, err := c.Vectors(ctx, account, products, lamp)
	if err != nil {
		t.Fatal(err)
	}
	found, err = c.Query(ctx, account, products, vectorize.Query{Vector: stored[0].Values, TopK: 50, Values: true, Metadata: vectorize.MetadataAll, Filter: json.RawMessage(`{"category":"lighting","price":{"$lt":20}}`)})
	if err != nil || len(found) != 6 || found[0].ID != lamp || len(found[0].Values) != 32 || !bytes.Equal(found[0].Metadata, stored[0].Metadata) {
		t.Fatalf("near a vector, filtered: %+v, %v", found, err)
	}
	found, err = c.Query(ctx, account, products, vectorize.Query{ID: lamp, Metadata: vectorize.MetadataIndexed, TopK: 1})
	if err != nil || len(found) != 1 || string(found[0].Metadata) != `{"category":"lighting","inStock":true,"price":19}` {
		t.Fatalf("with indexed metadata: %+v, %v", found, err)
	}
	found, err = c.Query(ctx, account, docs, vectorize.Query{ID: "en/guides/install#0", Namespace: "ja", TopK: 100})
	if err != nil || len(found) != 100 || slices.ContainsFunc(found, func(m vectorize.Match) bool { return m.Namespace != "ja" }) {
		t.Fatalf("in a namespace: %d, %v", len(found), err)
	}

	q := vectorize.Query{ID: lamp, TopK: 51, Values: true}
	if _, err := c.Query(ctx, account, products, q); err == nil || q.Most() != 50 {
		t.Fatalf("51 with values: %v", err)
	}
	if q.Values = false; q.Most() != 100 {
		t.Fatalf("Most = %d", q.Most())
	}
	for _, q := range []vectorize.Query{{}, {ID: lamp, Vector: stored[0].Values}} {
		if _, err := c.Query(ctx, account, products, q); err == nil {
			t.Errorf("%+v was sent", q)
		}
	}
	if _, err := c.Query(ctx, account, products, vectorize.Query{Vector: []float32{1}}); err == nil || !strings.Contains(err.Error(), "expected 32 dimensions") {
		t.Fatalf("a short vector: %v", err)
	}
}

// TestListRepeats offers no next page where the cursor leads back to the page it came with.
func TestListRepeats(t *testing.T) {
	c, s, ctx := client(t)
	s.Handle("GET /accounts/{account}/vectorize/v2/indexes/{index}/list", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"count": 0, "isTruncated": true, "nextCursor": "again", "totalCount": 9, "vectors": []any{}})
	})
	first, err := c.List(ctx, account, docs, "")
	if err != nil || first.Cursor != "again" {
		t.Fatalf("the first page is %+v, %v", first, err)
	}
	if next, err := c.List(ctx, account, docs, first.Cursor); err != nil || next.Cursor != "" {
		t.Fatalf("the page after it is %+v, %v", next, err)
	}
}
