package kv

import (
	"strings"
	"testing"
)

func TestValue(t *testing.T) {
	const small, wide = `{"a":1,"b":[]}`, "{\n  \"a\": 1,\n  \"b\": []\n}"
	for _, c := range []struct{ name, raw, text, typed, stored string }{
		{"compact JSON is indented", small, wide, wide, small},
		{"and stored compact again", small, wide, `{ "a": 2 }`, `{"a":2}`},
		{"unless it stops being JSON", small, wide, `{ "a": `, `{ "a": `},
		{"JSON with its own layout keeps it", "{ \"a\":1 }\n", "{ \"a\":1 }\n", "{ \"a\":2 }\n", "{ \"a\":2 }\n"},
		{"a number keeps its digits", `{"id":12345678901234567890}`, "{\n  \"id\": 12345678901234567890\n}", `{"id":12345678901234567891}`, `{"id":12345678901234567891}`},
		{"line ends of Windows stay", "a\r\nb\r\n", "a\nb\n", "a\nc\n", "a\r\nc\r\n"},
		{"mixed line ends stay while unchanged", "a\r\nb\n", "a\nb\n", "a\nb\n", "a\r\nb\n"},
		{"and where the edit is not", "a\r\nb\nc", "a\nb\nc", "a\nb\nd", "a\r\nb\nd"},
		{"line ends of old Macs stay", "a\rb", "a\nb", "a\nc", "a\rc"},
		{"empty", "", "", "x", "x"},
	} {
		v := valueOf([]byte(c.raw))
		if v.binary || v.large || v.text != c.text {
			t.Errorf("%s: the editor starts with %q", c.name, v.text)
		}
		if got := string(v.bytes(c.typed)); got != c.stored {
			t.Errorf("%s: %q is stored as %q", c.name, c.typed, got)
		}
	}
	if v := valueOf([]byte{0, 1, 2}); !v.binary || string(v.bytes("")) != "\x00\x01\x02" {
		t.Errorf("bytes are %+v", v)
	}
	if v := valueOf(make([]byte, 0, 1)); v.binary {
		t.Error("an empty value is binary")
	}
}

func TestFileName(t *testing.T) {
	for key, want := range map[string]string{
		"checkout/new-flow": "new-flow", "favicon.ico": "favicon.ico", "a/b/": "b", "..": "value", "/": "value",
		"https://example.com/p?page=2": "p_page=2", "session:1": "session_1", "../../.ssh": "ssh", "挨拶/こんにちは": "こんにちは",
		"docs/invoice\u202egnp.exe": "invoice_gnp.exe", strings.Repeat("k", 300) + ".json": strings.Repeat("k", 195) + ".json",
	} {
		if got := fileName(key); got != want {
			t.Errorf("fileName(%q) = %q, not %q", key, got, want)
		}
	}
}

// TestSameJSON tells long numbers apart by their last digit, and nothing by how it is written.
func TestSameJSON(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{`{"id":12345678901234567}`, `{"id":12345678901234568}`, false}, {`{"a":[1,2.5],"b":null}`, `{ "b": null, "a": [1.0, 25e-1] }`, true}, {`{"id":12345678901234567}`, `{ "id": 12345678901234567 }`, true},
		{"", "", true}, {"", "{}", false}, {`{`, `{`, false}, {`1`, `1 2`, false},
	} {
		if got := sameJSON([]byte(c.a), []byte(c.b)); got != c.same {
			t.Errorf("sameJSON(%s, %s) is %v", c.a, c.b, got)
		}
	}
}
