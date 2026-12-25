// Package input reads what people type and paste into fields: names of hosts, numbers, and either from an input method that writes them in its wide forms. It has no UI, so that a service's Client can use it.
package input

import (
	"bytes"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Narrow is s with the full-width letters, digits, signs and spaces of Chinese and Japanese input methods as those of ASCII.
func Narrow(s string) string {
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
	if strings.Count(s, ":") == 1 {
		s, _, _ = strings.Cut(s, ":")
	} else if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	return strings.ToLower(strings.TrimSuffix(ASCII(s), "."))
}

// dots are the full stops that input methods write between the parts of a name.
var dots = strings.NewReplacer("。", ".", "｡", ".", "．", ".")

// ASCII is a domain name with the parts that are not ASCII in lower case and Punycode, which is how Cloudflare gives the names of records, and with its other parts as they are, among them the wildcards and underscores of DNS.
func ASCII(name string) string {
	parts := strings.Split(dots.Replace(name), ".")
	for i, part := range parts {
		if strings.IndexFunc(part, func(r rune) bool { return r > '~' }) >= 0 {
			parts[i] = punycode(strings.ToLower(part))
		}
	}
	return strings.Join(parts, ".")
}

// punycode is one part of a name as net/http writes it in a request's Host header: the standard library has Punycode, but no function for it.
func punycode(part string) string {
	var b bytes.Buffer
	if (&http.Request{Method: http.MethodGet, Host: part, URL: &url.URL{Path: "/"}}).Write(&b) != nil {
		return part
	}
	_, host, _ := strings.Cut(b.String(), "\r\nHost: ")
	if host, _, _ = strings.Cut(host, "\r\n"); !strings.HasPrefix(host, "xn--") {
		return part
	}
	return host
}
