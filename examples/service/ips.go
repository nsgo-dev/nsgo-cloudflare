package main

import (
	"context"
	"net/http"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Ranges are the addresses Cloudflare reaches an origin from.
type Ranges struct {
	IPv4, IPv6 []string
}

// Client reads them. It knows no UI, so a program without one can use it, and a test needs no window.
type Client struct{ session *session.Session }

// Ranges returns the addresses of now. Cloudflare changes them now and then.
func (c Client) Ranges(ctx context.Context) (Ranges, error) {
	var out struct {
		IPv4 []string `json:"ipv4_cidrs"`
		IPv6 []string `json:"ipv6_cidrs"`
	}
	err := c.session.JSON(ctx, http.MethodGet, "ips", nil, nil, &out)
	return Ranges{out.IPv4, out.IPv6}, err
}
