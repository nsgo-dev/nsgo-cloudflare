package kit_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestExplainRateLimited says which limit was reached where Cloudflare does: waiting a moment is no advice for one that counts by the day.
func TestExplainRateLimited(t *testing.T) {
	const why = "You have reached your daily limit of 5 snapshots"
	for want, problems := range map[string][]session.Problem{
		"Too many requests. Wait a moment, then try again.":                     nil,
		"Too many requests. Wait a moment, then try again. " + why + " (10429)": {{Code: 10429, Message: why}},
	} {
		var got string
		start(t, func(cx *core.Scope) core.Node {
			got = kit.Explain(cx, &session.APIError{Status: http.StatusTooManyRequests, Problems: problems})
			return core.Text{Content: got}
		})
		if got != want {
			t.Errorf("Explain = %q, want %q", got, want)
		}
	}
}

// TestExplainLost tells a change that may have been made, which the user must not blindly make again, from one that never left.
func TestExplainLost(t *testing.T) {
	const rules, lost = "https://cloudflare.invalid/client/v4/zones/1/rules", "It may have been done all the same."
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
	for _, c := range []struct {
		err  url.Error
		want bool
	}{
		{url.Error{Op: "Post", URL: rules, Err: io.ErrUnexpectedEOF}, true},
		{url.Error{Op: "DELETE", URL: rules, Err: io.EOF}, true},
		{url.Error{Op: "Post", URL: rules, Err: refused}, false},
		{url.Error{Op: "Get", URL: rules, Err: io.ErrUnexpectedEOF}, false},
		{url.Error{Op: "Post", URL: "https://cloudflare.invalid/client/v4/graphql", Err: io.ErrUnexpectedEOF}, false},
		{url.Error{Op: "Post", URL: "https://cloudflare.invalid/client/v4/accounts/a/workers/observability/telemetry/query", Err: io.ErrUnexpectedEOF}, false},
	} {
		var got string
		start(t, func(cx *core.Scope) core.Node {
			got = kit.Explain(cx, &c.err)
			return core.Text{Content: got}
		})
		if strings.Contains(got, lost) != c.want {
			t.Errorf("%s %s, %v: %q", c.err.Op, c.err.URL, c.err.Err, got)
		}
	}
}
