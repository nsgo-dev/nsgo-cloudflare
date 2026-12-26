package console_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestExplain says why a request failed in the language of the app, also after that changes.
func TestExplain(t *testing.T) {
	refusal := func(status int, wait time.Duration, message string) error {
		return &session.APIError{Status: status, RetryAfter: wait, Problems: []session.Problem{{Code: 1000, Message: message}}}
	}
	for _, c := range []struct {
		err              error
		english, chinese string
	}{
		{nil, "", ""},
		{session.ErrReadOnly, "Read-only: nothing can be changed here.", "当前为只读，不能更改任何内容。"},
		{refusal(http.StatusUnauthorized, 0, "Invalid API Token"), "Cloudflare did not accept these credentials. Sign in again.", "Cloudflare 不接受当前凭据，请重新登录。"},
		{refusal(http.StatusTooManyRequests, 5*time.Minute, "Please wait"), "Too many requests. Try again in 5 minutes. Please wait (1000)", "请求过于频繁，请在5分钟后重试。Please wait (1000)"},
		{refusal(http.StatusBadRequest, 0, "Name is taken"), "Name is taken (1000)", "Name is taken (1000)"},
	} {
		var got string
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { got = console.Explain(cx, c.err); return got }}
		}, nsgotest.Locale("en-US"))
		if got != c.english {
			t.Errorf("in English: %q, want %q", got, c.english)
		}
		app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"})
		if got != c.chinese {
			t.Errorf("in Chinese: %q, want %q", got, c.chinese)
		}
	}
}
