package kit_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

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

// TestExplainWait says how long Cloudflare asks to wait, rounded up, in both languages.
func TestExplainWait(t *testing.T) {
	for _, c := range []struct {
		locale string
		after  time.Duration
		why    string
		want   string
	}{
		{"en-US", 300 * time.Second, "", "Too many requests. Try again in 5 minutes."},
		{"en-US", 241 * time.Second, "Please wait", "Too many requests. Try again in 5 minutes. Please wait"},
		{"en-US", 1200 * time.Millisecond, "", "Too many requests. Try again in 2 seconds."},
		{"en-US", 90 * time.Minute, "", "Too many requests. Try again in 2 hours."},
		{"zh-Hans", 300 * time.Second, "Please wait", "请求过于频繁，请在5分钟后重试。Please wait"},
	} {
		var got string
		nsgotest.Start(t, func(cx *core.Scope) core.Node {
			got = kit.Explain(cx, &session.APIError{Status: http.StatusTooManyRequests, RetryAfter: c.after, Problems: []session.Problem{{Message: c.why}}})
			return core.Text{Content: got}
		}, nsgotest.Locale(c.locale))
		if got != c.want {
			t.Errorf("Explain = %q, want %q", got, c.want)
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

// speak changes the system's language, as start set it up.
func speak(app *nsgotest.App, locale string) {
	app.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale})
}

// TestLanguageWaits keeps what is typed in a dialog or on a page when the language changes meanwhile, and builds the view in the new one once nothing would be lost.
func TestLanguageWaits(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	built := 0
	var open *core.Signal[bool]
	var typed, note *core.Signal[string]
	app := start(t, func(cx *core.Scope) core.Node {
		built++
		open, typed, note = core.NewSignal(cx, false), core.NewSignal(cx, ""), core.NewSignal(cx, "")
		// A view in another waits with it.
		return kit.Root(cx, func(cx *core.Scope) core.Node {
			return kit.Single(cx, kit.Page{Title: "Page", TestID: "page", Back: func() {}, Unsaved: func() bool { return note.Get() != "" }, Body: core.Group{
				kit.TextField("Note", note, ui.Input{TestID: "note"}),
				kit.Form{Open: open, Title: "Secret", TestID: "form", Fields: []core.Node{kit.TextField("Value", typed, ui.Input{Masked: true, TestID: "value"})},
					Submit: func() func(context.Context) error { return func(context.Context) error { return nil } }},
			}})
		})
	})
	speak(app, "zh-CN")
	app.WaitUntil(wait, func() bool { return built == 2 })

	app.Post(func() { open.Set(true) })
	app.WaitFor("id:form", wait)
	app.Type("id:value", "hush")
	speak(app, "en-US")
	app.Settle()
	if built != 2 || !app.Exists("id:form") || typed.GetUntracked() != "hush" {
		t.Fatalf("built %d times, and the dialog holds %q", built, typed.GetUntracked())
	}
	app.Press("id:form-cancel")
	app.WaitUntil(wait, func() bool { return built == 3 && !app.Exists("id:form") })

	app.Type("id:note", "half a word")
	speak(app, "zh-CN")
	app.Settle()
	if built != 3 || note.GetUntracked() != "half a word" {
		t.Fatalf("built %d times, and the page holds %q", built, note.GetUntracked())
	}
	app.Clear("id:note")
	app.WaitUntil(wait, func() bool { return built == 4 })
}
