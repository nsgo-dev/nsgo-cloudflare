package kit

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestUnsure tells a change that never left, which may be made again, from one that Cloudflare may have made.
func TestUnsure(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"no connection", &net.OpError{Op: "dial", Err: errors.New("no route to host")}, false},
		{"a proxy that is not there", &net.OpError{Op: "proxyconnect", Err: errors.New("connection refused")}, false},
		{"a certificate of somebody else", &tls.CertificateVerificationError{Err: errors.New("unknown authority")}, false},
		{"a connection that broke", &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}, true},
		{"a refusal", &session.APIError{Status: http.StatusForbidden}, false},
		{"a gateway without an answer", &session.APIError{Status: http.StatusBadGateway}, true},
	} {
		if got := unsure(&url.Error{Op: "Post", URL: "https://api.cloudflare.com/client/v4/zones", Err: c.err}); got != c.want {
			t.Errorf("%s: unsure is %v", c.name, got)
		}
	}
}
