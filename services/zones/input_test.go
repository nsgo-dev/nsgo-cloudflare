package zones

import (
	"slices"
	"testing"
)

// TestPurgeLines names hosts and prefixes as Cloudflare has them, whatever was pasted.
func TestPurgeLines(t *testing.T) {
	const pasted = " https://WWW.Example.com:443/Blog/ \r\nbücher.example.com.\n\nshop。example.com\n"
	if p, ok := purgeOf(byHost, pasted); !ok || !slices.Equal(p.Hosts, []string{"www.example.com", "xn--bcher-kva.example.com", "shop.example.com"}) {
		t.Errorf("the hosts are %q, %v", p.Hosts, ok)
	}
	if p, ok := purgeOf(byPrefix, pasted); !ok || !slices.Equal(p.Prefixes, []string{"www.example.com/Blog/", "xn--bcher-kva.example.com", "shop.example.com"}) {
		t.Errorf("the prefixes are %q, %v", p.Prefixes, ok)
	}
}
