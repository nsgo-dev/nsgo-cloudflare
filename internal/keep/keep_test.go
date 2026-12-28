package keep_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
)

func TestObjectAccessorsAndSettings(t *testing.T) {
	raw := []byte(`{
		"plain": "hello",
		"escaped": "line1\n\"quoted\"\\end",
		"num_not_str": 42,
		"flag_true": true,
		"flag_false": false,
		"flag_str": "true",
		"at": "2026-12-01T09:30:00Z",
		"at_frac": "2026-12-01T09:30:00.123456Z",
		"zero_num": 0,
		"empty_str": "",
		"null_val": null,
		"str_list": ["a", "b\"c"],
		"mixed_list": [{"k": "v"}, 7, false],
		"nested": {"keep": "yes", "drop": null, "off": false}
	}`)
	var o keep.Object
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	if o.Text("plain") != "hello" || o.Text("escaped") != "line1\n\"quoted\"\\end" || o.Text("num_not_str") != "" || o.Text("missing") != "" {
		t.Fatalf("Text mismatch: plain=%q escaped=%q num=%q", o.Text("plain"), o.Text("escaped"), o.Text("num_not_str"))
	}
	if !o.Flag("flag_true") || o.Flag("flag_false") || o.Flag("flag_str") || o.Flag("missing") {
		t.Fatalf("Flag mismatch")
	}
	wantAt := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	if !o.Time("at").Equal(wantAt) || !o.Time("at_frac").Equal(wantAt.Add(123456*time.Microsecond)) || !o.Time("num_not_str").IsZero() {
		t.Fatalf("Time mismatch: at=%v frac=%v", o.Time("at"), o.Time("at_frac"))
	}
	if o.Object("nested").Text("keep") != "yes" || o.Object("plain") != nil {
		t.Fatalf("Object mismatch")
	}
	w := o.Writable("plain")
	if _, has := w["plain"]; has {
		t.Fatal("Writable kept excluded key")
	}
	if _, has := w["null_val"]; has {
		t.Fatal("Writable kept top-level null")
	}
	if _, has := w.Object("nested")["drop"]; has {
		t.Fatal("Writable kept nested null")
	}
	got := o.Settings("", "plain", "escaped", "at", "at_frac")
	want := []keep.Setting{
		{Name: "flag_str", Value: "true"},
		{Name: "flag_true", Value: "true"},
		{Name: "mixed_list[0].k", Value: "v"},
		{Name: "mixed_list[1]", Value: "7"},
		{Name: "nested.keep", Value: "yes"},
		{Name: "num_not_str", Value: "42"},
		{Name: "str_list", Value: "a, b\"c"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Settings = %#v, want %#v", got, want)
	}
}
