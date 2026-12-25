package kit_test

import (
	"net/http"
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
