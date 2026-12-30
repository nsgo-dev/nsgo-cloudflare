// Package input reads what people type and paste into fields: names of hosts, numbers, and either from an input method that writes them in its wide forms. It has no UI, so that a service's Client can use it.
package input

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// Narrow is s with the full-width letters, digits, signs and spaces of Chinese and Japanese input methods as those of ASCII.
func Narrow(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return strings.Map(func(r rune) rune {
				switch {
				case r >= '！' && r <= '～':
					return r - '！' + '!'
				case r == '\u3000' || r == '\u00a0':
					return ' '
				}
				return r
			}, s)
		}
	}
	return s
}

// CompareFold compares a and b by their lowercase forms without allocating for ASCII strings.
func CompareFold(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		ca, cb := a[i], b[i]
		if ca >= 0x80 || cb >= 0x80 {
			return strings.Compare(strings.ToLower(a), strings.ToLower(b))
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// Number reads a whole number, whatever spaces are around it, and reports false for anything else.
func Number(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(Narrow(s)))
	return n, err == nil
}

// Host is the name of a host as typed, or as copied from a browser or a DNS file, the way Cloudflare has it: in lower case and Punycode, without what a URL has around it and without the root's dot. A wildcard stays, and what names no host comes back as it reads, for the caller to refuse.
func Host(s string) string {
	s = strings.TrimSpace(Narrow(s))
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	// An IPv6 address has several colons, and a name one, before its port.
	if i := strings.IndexByte(s, ':'); i >= 0 {
		if strings.IndexByte(s[i+1:], ':') < 0 {
			s = s[:i]
		} else if host, _, err := net.SplitHostPort(s); err == nil {
			s = host
		}
	}
	return strings.ToLower(strings.TrimSuffix(ASCII(s), "."))
}

// dots are the full stops that input methods write between the parts of a name.
var dots = strings.NewReplacer("。", ".", "｡", ".", "．", ".")

// names maps as browsers do, and leaves underscores alone, which records have.
var names = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false))

// ASCII is a domain name with the parts that are not ASCII in lower case and Punycode, which is how Cloudflare gives the names of records, and with its other parts as they are, among them the wildcards and underscores of DNS.
func ASCII(name string) string {
	nonASCII := false
	for i := 0; i < len(name); i++ {
		if name[i] > '~' {
			nonASCII = true
			break
		}
	}
	if !nonASCII {
		return name
	}
	parts := strings.Split(dots.Replace(name), ".")
	for i, part := range parts {
		if strings.IndexFunc(part, func(r rune) bool { return r > '~' }) >= 0 {
			// What is no name stays as it reads, for the caller or Cloudflare to refuse.
			if ascii, err := names.ToASCII(part); err == nil {
				parts[i] = ascii
			}
		}
	}
	return strings.Join(parts, ".")
}

// Address is u as text with its host in Punycode, where u's own String would write what is not ASCII in percent signs.
func Address(u *url.URL) string {
	whole := *u
	whole.Host = strings.Replace(u.Host, u.Hostname(), ASCII(u.Hostname()), 1)
	return whole.String()
}

// IsDomain reports whether s is a domain with a dot in it, in Punycode, in small letters and without a wildcard.
func IsDomain(s string) bool {
	if len(s) > 253 || strings.IndexByte(s, '.') < 0 {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	count := 0
	for l := range strings.SplitSeq(s, ".") {
		count++
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			b := l[i]
			if b != '-' && b != '_' && (b < 'a' || b > 'z') && (b < '0' || b > '9') {
				return false
			}
		}
	}
	return count >= 2
}
