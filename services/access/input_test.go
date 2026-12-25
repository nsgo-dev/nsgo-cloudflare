package access

import "testing"

// TestWide takes the values of rules as input methods and DNS files write them.
func TestWide(t *testing.T) {
	for _, c := range []struct{ kind, typed, want string }{
		{Email, " Ana＠example．com ", "ana@example.com"}, {EmailDomain, "@Example.com.", "example.com"}, {EmailDomain, "bücher.example", "xn--bcher-kva.example"}, {Country, "ｄｅ", "DE"}, {IP, "２０３．０．１１３．０／２４", "203.0.113.0/24"},
	} {
		if got := cleanValue(c.kind, c.typed); got != c.want {
			t.Errorf("%s %q reads as %q", c.kind, c.typed, got)
		}
	}
}
