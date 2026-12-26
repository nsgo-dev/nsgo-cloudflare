package gateway_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
)

// TestMatch reads expressions of the forms Cloudflare's guides and dashboard write, and writes each as today's.
func TestMatch(t *testing.T) {
	for in, want := range map[string]string{
		``:                               ``,
		`any(dns.domains[*] == "a.com")`: `any(domains[*] == "a.com")`,
		`any(domains[*] in {"a.com" "b.com"}) and not(any(security_categories[*] in {80 117}))`: `any(domains[*] in {"a.com" "b.com"}) and not(any(security_categories[*] in {80 117}))`,
		`dns.fqdn == "a.com" or host in {"b.com"}`:                                              `host == "a.com" or host == "b.com"`,
		`((any(app.ids[*] in {505})) && (not dns.location in {"x" "y"}))`:                       `any(app.ids[*] in {505}) and not(dns.location in {"x" "y"})`,
		`any(domains[*] in $0f0f) and (host in $aa-bb and any(app.type.ids[*] in {25}))`:        `any(domains[*] in $0f0f) and host in $aa-bb and any(app.type.ids[*] in {25})`,
		`!(!(host == "a\"b\\c"))`:             `host == "a\"b\\c"`,
		"any(content_categories[*]\n in {1})": `any(content_categories[*] in {1})`,
	} {
		m, ok := gateway.ParseMatch(in)
		if got := m.Expression(); !ok || got != want {
			t.Errorf("%s reads as %s, %v", in, got, ok)
		}
		if again, ok := gateway.ParseMatch(m.Expression()); !ok || !again.Same(m) {
			t.Errorf("%s does not read back", m.Expression())
		}
	}
	for _, in := range []string{
		`host`, `host ==`, `host == "a`, `host == 5`, `host != "a.com"`, `host matches ".*"`, `any(domains[*] matches ".*\\.zip$")`, `any(domains[*] == "a.com"`, `any(domains == "a.com")`, `domains[*] == "a.com"`, `any(host[*] == "a.com")`,
		`host == "a" and host == "b" or host == "c"`, `(host == "a" or host == "b") and host == "c"`, `not(host == "a" or host == "b")`, `host == "a" host == "b"`, `host in {}`, `any(app.ids[*] in {"a"})`, `any(app.ids[*] in $x)`, `any(app.ids[*] in {1..5})`, `"host" == "a"`,
		`dns.query_rtype == "TXT"`, `host == "\x41"`, `host == r"a"`, `and`, `(`, `any(`, `not`, `host in $`, `host == "a" and`,
	} {
		if m, ok := gateway.ParseMatch(in); ok {
			t.Errorf("%s reads as %+v", in, m)
		}
	}
}

func TestMatchSame(t *testing.T) {
	read := func(s string) gateway.Match {
		m, ok := gateway.ParseMatch(s)
		if !ok {
			t.Fatalf("%s does not read", s)
		}
		return m
	}
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{`any(domains[*] in {"a.com" "b.com"}) and host == "c.com"`, `dns.fqdn == "c.com" and any(dns.domains[*] in {"b.com" "a.com"})`, true},
		{`any(domains[*] in $aa-bb)`, `any(domains[*] in $aabb)`, true},
		{`dns.location in {"aa-bb"}`, `dns.location == "aabb"`, true},
		{`host == "a.com" and host == "b.com"`, `host == "a.com" or host == "b.com"`, false},
		{`host == "a.com"`, `not(host == "a.com")`, false},
		{`host == "a.com"`, `any(domains[*] == "a.com")`, false},
	} {
		if read(c.a).Same(read(c.b)) != c.same {
			t.Errorf("%s and %s: not %v", c.a, c.b, c.same)
		}
	}
}
