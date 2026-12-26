package input

import (
	"net/url"
	"strings"
	"testing"
)

func TestHost(t *testing.T) {
	for typed, want := range map[string]string{
		"example.com": "example.com", " WWW.Example.COM.\n": "www.example.com", "https://App.example.com:8443/a?b#c": "app.example.com", "example.com:443": "example.com", "example.com/": "example.com",
		"ｅｘａｍｐｌｅ．ｃｏｍ": "example.com", "example。com": "example.com", "\u3000example.com\u3000": "example.com",
		"bücher.example.com": "xn--bcher-kva.example.com", "BÜCHER.example.com": "xn--bcher-kva.example.com", "例子.example.com": "xn--fsqu00a.example.com", "xn--bcher-kva.example.com": "xn--bcher-kva.example.com",
		"bu\u0308cher.example.com": "xn--bcher-kva.example.com", "straße.example.com": "xn--strae-oqa.example.com", "☃.example.com": "xn--n3h.example.com", "_bücher.example.com": "xn--_bcher-4ya.example.com",
		"*.example.com": "*.example.com", "_dmarc.example.com": "_dmarc.example.com", "2001:db8::1": "2001:db8::1", "[2001:db8::1]:443": "2001:db8::1", "127.0.0.1": "127.0.0.1",
		"": "", ".": "", "a b.com": "a b.com", "ana@example.com": "ana@example.com", "a.com，b.com": "a.com,b.com",
	} {
		if got := Host(typed); got != want {
			t.Errorf("Host(%q) = %q, not %q", typed, got, want)
		}
	}
	if got := ASCII("WWW._x.bücher.*.例子"); got != "WWW._x.xn--bcher-kva.*.xn--fsqu00a" {
		t.Errorf("ASCII = %q", got)
	}
}

func TestAddress(t *testing.T) {
	for typed, want := range map[string]string{
		"https://example.com/a?b=1#c": "https://example.com/a?b=1#c", "https://bücher.example:8443/größe?b=ü": "https://xn--bcher-kva.example:8443/gr%C3%B6%C3%9Fe?b=ü", "http://例子。example/": "http://xn--fsqu00a.example/",
		"http://[2001:db8::1]:80/": "http://[2001:db8::1]:80/", "https://ana:pw@例子.example": "https://ana:pw@xn--fsqu00a.example",
	} {
		if u, err := url.Parse(typed); err != nil || Address(u) != want {
			t.Errorf("Address(%q) = %q, %v, not %q", typed, Address(u), err, want)
		}
	}
}

func TestNumber(t *testing.T) {
	for typed, want := range map[string]int{"10": 10, " 10\n": 10, "１０": 10, "-5": -5, "007": 7} {
		if n, ok := Number(typed); !ok || n != want {
			t.Errorf("Number(%q) = %d, %v", typed, n, ok)
		}
	}
	for _, typed := range []string{"", " ", "1.5", "1e3", "ten", "99999999999999999999"} {
		if _, ok := Number(typed); ok {
			t.Errorf("Number(%q) is one", typed)
		}
	}
}

func TestCompareFold(t *testing.T) {
	pairs := [][2]string{
		{"", ""},
		{"a", ""},
		{"acme", "ACME"},
		{"Alpha", "beta"},
		{"worker-01", "Worker-02"},
		{"worker-10", "worker-2"},
		{"a", "a\u00c9"},
		{"\u00c9cole", "\u00e9cole"},
		{"B\u00fccher", "b\u00fccher"},
		{"a-b", "a_b"},
	}
	for _, p := range pairs {
		for _, pair := range [][2]string{p, {p[1], p[0]}} {
			got := CompareFold(pair[0], pair[1])
			want := strings.Compare(strings.ToLower(pair[0]), strings.ToLower(pair[1]))
			if got != want {
				t.Errorf("CompareFold(%q, %q) = %d, want %d", pair[0], pair[1], got, want)
			}
		}
	}
}
