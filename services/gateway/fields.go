package gateway

import (
	"net/url"
	"slices"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
)

// Setting is something Cloudflare keeps that no field here holds, with its value as JSON unless it is a string.
type Setting = keep.Setting

type fields = keep.Object

func byName[T any](list []T, name func(T) string) []T {
	slices.SortStableFunc(list, func(a, b T) int { return input.CompareFold(name(a), name(b)) })
	return list
}

func path(accountID, kind string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/gateway/" + kind
	for _, part := range id {
		p += "/" + url.PathEscape(part)
	}
	return p
}
