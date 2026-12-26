package lists

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
)

// Problem is why a line is not an item.
type Problem uint8

// The problems.
const (
	// BadValue is something else than the list's kind: an address or a range Cloudflare takes, a hostname, a number, or a URL to redirect from, which has no port, query or fragment.
	BadValue Problem = iota
	// BadTarget is no whole URL to redirect to.
	BadTarget
	// BadStatus is none of Statuses.
	BadStatus
	// BadFlag is neither TRUE nor FALSE.
	BadFlag
	// LongComment is longer than MaxText.
	LongComment
	// BadQuotes is a quotation mark that CSV does not allow there.
	BadQuotes
	// NotText is a file in another encoding than UTF-8.
	NotText
)

// LineError is the first line of a text that is not an item.
type LineError struct {
	// Line counts from 1, and is 0 for a problem of the whole text.
	Line    int
	Problem Problem
	// Text is the part of the line that is wrong.
	Text string
}

func (e *LineError) Error() string {
	switch e.Problem {
	case NotText:
		return "the text is not UTF-8"
	case BadQuotes:
		return fmt.Sprintf("line %d: a quotation mark is not where CSV allows it", e.Line)
	}
	return fmt.Sprintf("line %d: %q cannot be on the list", e.Line, e.Text)
}

// Parse reads items for a list of kind from the CSV that Cloudflare's dashboard imports, an item on each line: "value,comment", or for redirects "source,target,status,keep query,subdomains,subpaths,keep path", all but the first two of which may be left out. What follows the first comma is the comment even when it could be a value itself. A value that comes again replaces the one before. An error is a *LineError.
func Parse(kind Kind, text string) ([]Item, error) {
	if !utf8.ValidString(text) {
		return nil, &LineError{Problem: NotText}
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	r.FieldsPerRecord, r.TrimLeadingSpace = -1, true
	var items []Item
	at := map[string]int{}
	for {
		fields, err := r.Read()
		if err == io.EOF {
			return items, nil
		}
		if bad, ok := errors.AsType[*csv.ParseError](err); ok {
			return nil, &LineError{Line: bad.StartLine, Problem: BadQuotes}
		} else if err != nil {
			return nil, err
		}
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		if !slices.ContainsFunc(fields, func(f string) bool { return f != "" }) {
			continue
		}
		read := listed
		if kind == Redirects {
			read = redirected
		}
		item, wrong := read(kind, fields)
		if wrong != nil {
			wrong.Line, _ = r.FieldPos(0)
			return nil, wrong
		}
		if i, ok := at[item.Value]; ok {
			items[i] = item
			continue
		}
		at[item.Value] = len(items)
		items = append(items, item)
	}
}

// listed reads a line of a value and its comment, whose own commas need no quotation marks.
func listed(kind Kind, fields []string) (Item, *LineError) {
	// The comma of a Chinese or Japanese input method is no separator to CSV.
	if value, comment, ok := strings.Cut(fields[0], "，"); ok {
		fields = append([]string{strings.TrimSpace(value), strings.TrimSpace(comment)}, fields[1:]...)
	}
	fields = slices.DeleteFunc(fields, func(f string) bool { return f == "" })
	value, ok := Value(kind, fields[0])
	if !ok {
		return Item{}, &LineError{Problem: BadValue, Text: fields[0]}
	}
	item := Item{Value: value, Comment: strings.Join(fields[1:], ", ")}
	if utf8.RuneCountInString(item.Comment) > MaxText {
		return Item{}, &LineError{Problem: LongComment, Text: item.Comment}
	}
	return item, nil
}

// redirected reads a line of a redirect. What it leaves out is off, as in Cloudflare's own import, also what is on by default elsewhere.
func redirected(kind Kind, fields []string) (Item, *LineError) {
	fields = append(fields, make([]string, max(0, 7-len(fields)))...)
	value, ok := Value(kind, fields[0])
	if !ok {
		return Item{}, &LineError{Problem: BadValue, Text: fields[0]}
	}
	if !validTarget(fields[1]) {
		return Item{}, &LineError{Problem: BadTarget, Text: fields[1]}
	}
	item := Item{Value: value, Redirect: Redirect{Target: fields[1], Status: Statuses[0]}}
	to := &item.Redirect
	if fields[2] != "" {
		if n, ok := input.Number(fields[2]); ok && slices.Contains(Statuses, n) {
			to.Status = n
		} else {
			return Item{}, &LineError{Problem: BadStatus, Text: fields[2]}
		}
	}
	for i, flag := range []*bool{&to.KeepQuery, &to.Subdomains, &to.Subpaths, &to.KeepPath} {
		switch f := fields[3+i]; {
		case strings.EqualFold(f, "true"):
			*flag = true
		case f != "" && !strings.EqualFold(f, "false"):
			return Item{}, &LineError{Problem: BadFlag, Text: f}
		}
	}
	return item, nil
}

// Value is what someone typed as the Value of an item of kind, and whether it can be one.
func Value(kind Kind, typed string) (string, bool) {
	typed = strings.TrimSpace(typed)
	switch kind {
	case IPs:
		return address(input.Narrow(typed))
	case Hostnames:
		host := input.Host(typed)
		return host, validHost(host)
	case ASNs:
		number := strings.TrimSpace(input.Narrow(typed))
		if len(number) > 2 && strings.EqualFold(number[:2], "AS") {
			number = number[2:]
		}
		n, err := strconv.ParseUint(number, 10, 32)
		return strconv.FormatUint(n, 10), err == nil
	case Redirects:
		return source(typed)
	}
	return typed, typed != ""
}

// address is an IP address or a range that Cloudflare takes: /8 and longer of IPv4, /12 and longer of IPv6.
func address(typed string) (string, bool) {
	typed = strings.TrimSpace(typed)
	if ip, err := netip.ParseAddr(typed); err == nil {
		return ip.String(), ip.Zone() == ""
	}
	p, err := netip.ParsePrefix(typed)
	if err != nil {
		return "", false
	}
	return p.String(), p.Addr().Is4() && p.Bits() >= 8 || p.Addr().Is6() && p.Bits() >= 12
}

// validHost reports whether host is a whole domain name in ASCII, whose first part may be "*".
func validHost(host string) bool {
	parts := strings.Split(strings.TrimPrefix(host, "*."), ".")
	if len(parts) < 2 || len(host) > 253 {
		return false
	}
	return !slices.ContainsFunc(parts, func(part string) bool {
		return part == "" || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' || strings.IndexFunc(part, func(r rune) bool {
			return r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z')
		}) >= 0
	})
}

// source is a URL a redirect can start from: a host with a path, and "http" or "https" before it when only that one is meant.
func source(typed string) (string, bool) {
	whole := typed
	if !strings.Contains(typed, "://") {
		whole = "https://" + typed
	}
	u, err := url.Parse(whole)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Port() != "" || strings.ContainsAny(typed, "?#") {
		return "", false
	}
	host := strings.ToLower(input.ASCII(u.Host))
	if !validHost(host) || strings.HasPrefix(host, "*") {
		return "", false
	}
	return strings.Replace(typed, u.Host, host, 1), true
}

// validTarget reports whether target is a whole URL, of a website or, as for "magnet:", without a host.
func validTarget(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" {
		return false
	}
	// "example.com:8080/x" reads as a scheme too.
	return u.Host != "" || u.Scheme != "http" && u.Scheme != "https" && !strings.Contains(u.Scheme, ".")
}
