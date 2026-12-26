package kv_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// all are the entries of a file, or what is wrong with it.
func all(file string) (list []kv.Entry, err error) {
	for e, err := range kv.ReadJSON(strings.NewReader(file)) {
		if err != nil {
			return list, err
		}
		list = append(list, e)
	}
	return list, nil
}

func each(entries ...kv.Entry) iter.Seq2[kv.Entry, error] {
	return func(yield func(kv.Entry, error) bool) {
		for _, e := range entries {
			if !yield(e, nil) {
				return
			}
		}
	}
}

func TestReadJSON(t *testing.T) {
	list, err := all("\ufeff" + ` [
		{"key": "a", "value": "1", "expiration": 1900000000, "metadata": {"v": [1, 2]}, "more": true},
		{"key": "b", "value": "AP8=", "base64": true, "expiration": 1900000000, "expiration_ttl": 3600},
		{"key": "c", "value": "AP8", "base64": true, "metadata": null, "expiration": 0}
	] `)
	if err != nil || len(list) != 3 {
		t.Fatalf("%+v, %v", list, err)
	}
	if a := list[0]; a.Name != "a" || string(a.Value) != "1" || a.Expires.Unix() != 1900000000 || string(a.Metadata) != `{"v":[1,2]}` {
		t.Errorf("a = %+v", a)
	}
	if b := list[1]; !bytes.Equal(b.Value, []byte{0, 0xff}) || b.TTL != time.Hour || !b.Expires.IsZero() {
		t.Errorf("b = %+v", b)
	}
	if c := list[2]; !bytes.Equal(c.Value, []byte{0, 0xff}) || c.Metadata != nil || !c.Expires.IsZero() {
		t.Errorf("c = %+v", c)
	}
	if list, err := all("[]"); err != nil || len(list) != 0 {
		t.Errorf("an empty list = %+v, %v", list, err)
	}
	long := strings.Repeat("x", 1100)
	for file, want := range map[string]kv.PairError{
		"":                       {Problem: kv.NotList},
		"key,value":              {Problem: kv.NotList},
		`{"key":"a"}`:            {Problem: kv.NotList},
		`[] []`:                  {Problem: kv.NotList},
		`["a"]`:                  {N: 1, Problem: kv.NotPair},
		`[{"key":"a"}]`:          {N: 1, Problem: kv.NotPair},
		`[{"key":1,"value":""}]`: {N: 1, Problem: kv.NotPair},
		`[{"key":"a","value":"1"},{"key":"b","value":{}}]`:   {N: 2, Problem: kv.NotPair},
		`[{"key":"a","value":"1"}`:                           {N: 2, Problem: kv.NotPair},
		`[{"key":"a","value":"1"`:                            {N: 1, Problem: kv.NotPair},
		`[{"key":"..","value":"1"}]`:                         {N: 1, Key: "..", Problem: kv.BadKey},
		`[{"key":"a","value":"!","base64":true}]`:            {N: 1, Key: "a", Problem: kv.BadBase64},
		`[{"key":"a","value":"1","expiration_ttl":30}]`:      {N: 1, Key: "a", Problem: kv.ShortTTL},
		`[{"key":"a","value":"","metadata":"` + long + `"}]`: {N: 1, Key: "a", Problem: kv.LongMetadata},
	} {
		_, err := all(file)
		if bad, ok := errors.AsType[*kv.PairError](err); !ok || *bad != want || bad.Error() == "" {
			t.Errorf("%.60s: %v, want %+v", file, err, want)
		}
	}
	broken := errors.New("the disk is gone")
	for _, err := range kv.ReadJSON(io.MultiReader(strings.NewReader(`[{"key":"a","value":"1"},`), failing{broken})) {
		if err != nil && !errors.Is(err, broken) {
			t.Errorf("a file that cannot be read is called %v", err)
		}
	}
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// TestRoundTrip exports what KV can hold and imports it into another namespace, where it is the same.
func TestRoundTrip(t *testing.T) {
	s := cftest.Demo()
	c, ctx, a := kv.NewClient(s.Session()), t.Context(), cftest.AccountID
	from, err := c.CreateNamespace(ctx, a, "from")
	if err != nil {
		t.Fatal(err)
	}
	to, err := c.CreateNamespace(ctx, a, "to")
	if err != nil {
		t.Fatal(err)
	}
	every := make([]byte, 256)
	for i := range every {
		every[i] = byte(i)
	}
	expires := time.Unix(time.Now().Add(48*time.Hour).Unix(), 0)
	entries := []kv.Entry{
		{Key: kv.Key{Name: "bytes", Metadata: json.RawMessage(`{"type":"image/x-icon"}`), Expires: expires}, Value: every},
		{Key: kv.Key{Name: "empty"}, Value: nil},
		{Key: kv.Key{Name: "json", Metadata: json.RawMessage(`[1,"b"]`)}, Value: []byte(`{"a":"<b>&\u2028"}`)},
		{Key: kv.Key{Name: "mark"}, Value: []byte("a \ufffd that was there")},
		{Key: kv.Key{Name: "text", Expires: expires}, Value: []byte("こんにちは\r\n\x00")},
	}
	for i := range 230 {
		entries = append(entries, kv.Entry{Key: kv.Key{Name: fmt.Sprintf("z/%03d", i)}, Value: fmt.Append(nil, i)})
	}
	if w, err := c.PutAll(ctx, a, from.ID, each(entries...), nil); err != nil || len(w.Keys) != len(entries) || len(w.Failed)+len(w.Expired) > 0 {
		t.Fatalf("PutAll = %d keys, %v", len(w.Keys), err)
	}
	var file bytes.Buffer
	var progress []int
	before := len(s.Requests())
	n, err := c.Export(ctx, a, from.ID, c.All(ctx, a, from.ID, ""), &file, func(n int) { progress = append(progress, n) })
	if err != nil || n != len(entries) || !slices.Equal(progress, []int{100, 200, 235}) {
		t.Fatalf("Export = %d, %v, %v", n, progress, err)
	}
	// A page of keys, three of a hundred values, and one for each of the two that are not told apart from text by those.
	if asked := s.Requests()[before:]; len(asked) != 6 {
		t.Errorf("Export asked %d times: %v", len(asked), asked)
	}
	if lines := strings.Count(file.String(), "\n"); lines != len(entries)+2 || strings.Contains(file.String(), `\u003c`) {
		t.Errorf("the file has %d lines", lines)
	}
	if _, err := c.PutAll(ctx, a, to.ID, kv.ReadJSON(&file), nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range entries {
		got, err := c.Get(ctx, a, to.ID, want.Name)
		if err != nil || !bytes.Equal(got.Value, want.Value) || string(got.Metadata) != string(want.Metadata) || !got.Expires.Equal(want.Expires) {
			t.Fatalf("%s is %+v, %v", want.Name, got, err)
		}
	}
	file.Reset()
	if n, err := c.Export(ctx, a, to.ID, c.All(ctx, a, to.ID, "nothing"), &file, nil); err != nil || n != 0 || file.String() != "[]\n" {
		t.Fatalf("an export of nothing is %q, %v", file.String(), err)
	}
}

// TestPutAll sends a thousand keys at a time, leaves out those that expire too soon, and tells what Cloudflare could not write.
func TestPutAll(t *testing.T) {
	s := cftest.Demo()
	c, a := kv.NewClient(s.Session()), cftest.AccountID
	ns := namespace(t, c, "feature-flags")
	var sizes []int
	s.Handle("PUT /accounts/{account}/storage/kv/namespaces/{ns}/bulk", func(r *cftest.Request) cftest.Response {
		var pairs []struct{ Key string }
		r.Decode(&pairs)
		sizes = append(sizes, len(pairs))
		return cftest.Result(map[string]any{"successful_key_count": len(pairs) - 1, "unsuccessful_keys": []string{pairs[0].Key}})
	})
	entries := make([]kv.Entry, 2500)
	for i := range entries {
		entries[i] = kv.Entry{Key: kv.Key{Name: fmt.Sprintf("k%04d", i)}, Value: []byte("v")}
	}
	entries[7].Expires = time.Now().Add(-time.Hour)
	entries[8].TTL = time.Minute
	told := 0
	w, err := c.PutAll(t.Context(), a, ns, each(entries...), func(w kv.Written) { told += len(w.Keys) + len(w.Failed) + len(w.Expired) })
	if err != nil || !slices.Equal(sizes, []int{1000, 1000, 499}) || told != 2500 || len(w.Keys) != 2496 || !slices.Equal(w.Expired, []string{"k0007"}) || !slices.Equal(w.Failed, []string{"k0000", "k1001", "k2001"}) {
		t.Fatalf("PutAll = %d keys, %v, %v, %v; sent %v, told of %d", len(w.Keys), w.Failed, w.Expired, err, sizes, told)
	}
	if w.Keys[6].Name != "k0008" || w.Keys[6].Expires.IsZero() {
		t.Errorf("a key with a TTL is listed as %+v", w.Keys[6])
	}

	sizes = nil
	large := bytes.Repeat([]byte("x"), 20<<20)
	if _, err := c.PutAll(t.Context(), a, ns, each(kv.Entry{Key: kv.Key{Name: "a"}, Value: large}, kv.Entry{Key: kv.Key{Name: "b"}, Value: large}, kv.Entry{Key: kv.Key{Name: "c"}, Value: large}), nil); err != nil || !slices.Equal(sizes, []int{2, 1}) {
		t.Errorf("large values went in %v, %v", sizes, err)
	}

	s.Handle("PUT /accounts/{account}/storage/kv/namespaces/{ns}/bulk", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if w, err := c.PutAll(t.Context(), a, ns, each(entries[0]), nil); session.KindOf(err) != session.KindForbidden || len(w.Keys) != 0 {
		t.Errorf("a refusal gives %+v, %v", w, err)
	}
	if _, err := c.PutAll(t.Context(), a, ns, each(kv.Entry{Key: kv.Key{Name: ".."}}), nil); !errors.Is(err, kv.ErrKeyName) {
		t.Errorf("a key KV cannot hold gives %v", err)
	}
}

// TestExisting finds keys with the fewest requests of either way.
func TestExisting(t *testing.T) {
	s := cftest.Demo()
	c, ctx, a := kv.NewClient(s.Session()), t.Context(), cftest.AccountID
	sessions, cache := namespace(t, c, "sessions"), namespace(t, c, "acme-api-cache")
	page, err := c.List(ctx, a, sessions, kv.Query{})
	if err != nil {
		t.Fatal(err)
	}
	first, last := page.Keys[0].Name, page.Keys[999].Name
	var many []string
	for k, err := range c.All(ctx, a, sessions, "session:") {
		if err != nil {
			t.Fatal(err)
		}
		many = append(many, k.Name)
	}
	if len(many) != 1240 {
		t.Fatalf("All has %d keys", len(many))
	}
	for _, one := range []struct {
		namespace   string
		names, want []string
		asked       int
	}{
		{sessions, nil, nil, 0},
		{sessions, []string{"session:zz"}, nil, 1},
		{sessions, []string{first, "session:", first}, []string{first}, 1},
		{sessions, []string{"a", last, first, many[1239]}, []string{first, last, many[1239]}, 2},
		{sessions, many, many, 2},
		{cache, []string{"挨拶/こんにちは", "挨拶/さようなら"}, []string{"挨拶/こんにちは"}, 1},
	} {
		before := len(s.Requests())
		got, err := c.Existing(ctx, a, one.namespace, one.names)
		if asked := len(s.Requests()) - before; err != nil || !slices.Equal(got, one.want) || asked != one.asked {
			t.Errorf("Existing(%.80q) = %.80q, %v after %d requests, want %d", one.names, got, err, asked, one.asked)
		}
	}
	// A single key is not worth listing pages for.
	before := len(s.Requests())
	if got, err := c.Existing(ctx, a, sessions, []string{many[1239], "x"}); err != nil || !slices.Equal(got, []string{many[1239]}) || len(s.Requests())-before > 3 {
		t.Errorf("Existing = %q, %v after %d requests", got, err, len(s.Requests())-before)
	}
}

// TestExportExpiry keeps a key's expiry that only the list told of.
func TestExportExpiry(t *testing.T) {
	s := cftest.Demo()
	c := kv.NewClient(s.Session())
	s.Handle("POST /accounts/{account}/storage/kv/namespaces/{ns}/bulk/get", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"values": map[string]any{"a": map[string]any{"value": "1", "metadata": nil}}})
	})
	until := time.Unix(1_900_000_000, 0)
	var file bytes.Buffer
	_, err := c.Export(t.Context(), cftest.AccountID, "ns", func(yield func(kv.Key, error) bool) { yield(kv.Key{Name: "a", Expires: until}, nil) }, &file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := all(file.String()); err != nil || len(list) != 1 || !list[0].Expires.Equal(until) {
		t.Fatalf("the file has %+v, %v", list, err)
	}
}

// TestExportAlone reads each value by itself when Cloudflare refuses them together, and leaves out a key that went in the meantime.
func TestExportAlone(t *testing.T) {
	s := cftest.Demo()
	c, ctx, a := kv.NewClient(s.Session()), t.Context(), cftest.AccountID
	ns := namespace(t, c, "feature-flags")
	refuse := func(status, code int) {
		s.Handle("POST /accounts/{account}/storage/kv/namespaces/{ns}/bulk/get", func(*cftest.Request) cftest.Response { return cftest.Refuse(status, code, "no") })
	}
	keys := func(yield func(kv.Key, error) bool) {
		_ = yield(kv.Key{Name: "gone"}, nil) && yield(kv.Key{Name: "checkout/new-flow", Metadata: json.RawMessage(`{"version":7}`)}, nil) && yield(kv.Key{Name: "banner"}, nil)
	}
	refuse(http.StatusBadRequest, 10021)
	var file bytes.Buffer
	if n, err := c.Export(ctx, a, ns, keys, &file, nil); err != nil || n != 2 {
		t.Fatalf("Export = %d, %v", n, err)
	}
	list, err := all(file.String())
	if err != nil || len(list) != 2 || string(list[0].Metadata) != `{"version":7}` || string(list[1].Value) != "Maintenance on Sunday, 02:00 UTC" || list[1].Expires.IsZero() {
		t.Fatalf("the file has %+v, %v", list, err)
	}
	refuse(http.StatusForbidden, 10000)
	if _, err := c.Export(ctx, a, ns, keys, io.Discard, nil); session.KindOf(err) != session.KindForbidden {
		t.Fatalf("without the permission Export = %v", err)
	}
}
