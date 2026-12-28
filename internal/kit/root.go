// Package kit is what the service views share: pages, tables, loading and failure states, dialogs that change something, and how values read. It is internal so the views can grow without breaking apps, which import the views.
package kit

import (
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// ReadOnlyKey says that the views inside are for looking alone, as those of a session that is read-only: New shows nothing, a Form and a Confirm that asks for a name send nothing.
var ReadOnlyKey = core.NewKey("nsgo-cloudflare read-only", false)

var toasterKey = core.NewKey[*ui.Toaster]("nsgo-cloudflare toaster", nil)

// minutesKey has the count of minutes a view has shown, whose change writes its relative times anew.
var minutesKey = core.NewKey[*core.Signal[int]]("nsgo-cloudflare minutes", nil)

// minutes counts for as long as cx lives.
func minutes(cx *core.Scope) *core.Signal[int] {
	n := core.NewSignal(cx, 0)
	var next func()
	next = func() {
		cx.AfterFunc(time.Minute, func() {
			n.Set(n.GetUntracked() + 1)
			next()
		})
	}
	next()
	return n
}

// wordingKey has the language of the words a view was built with.
var wordingKey = core.NewKey[*wording]("nsgo-cloudflare wording", nil)

// wording follows the app's language, but waits while building the view again would take what the user is at: another language must not cost a secret typed in a dialog, or one that Cloudflare shows only once.
type wording struct {
	cx       *core.Scope
	language *core.Signal[string]
	// held counts what keeps the view as it is, and freed changes when one of them ends.
	held  int
	freed *core.Signal[int]
}

func newWording(cx *core.Scope) *wording {
	w := &wording{cx: cx, language: core.NewSignal(cx, core.Untracked(cx, cx.Env().Language)), freed: core.NewSignal(cx, 0)}
	cx.Effect(func() {
		w.freed.Get()
		cx.Env().Language()
		// A dialog whose own words are built anew lets go for a moment.
		cx.Post(func() {
			if w.held == 0 {
				w.language.Set(core.Untracked(cx, cx.Env().Language))
			}
		})
	})
	return w
}

// keepWords leaves the view as it was built while lost holds, whatever the language becomes.
func keepWords(cx *core.Scope, lost func() bool) {
	w := wordingKey.Use(cx)
	if w == nil {
		return
	}
	lost = core.NewMemo(cx, lost).Get
	cx.Effect(func() {
		if !lost() {
			return
		}
		w.held++
		cx.Cleanup(func() {
			w.held--
			// What closes may open something else at once, as a form that shows the secret it made.
			w.cx.Post(func() { w.freed.Set(w.freed.GetUntracked() + 1) })
		})
	})
}

// Root is what every exported view renders through. It shows toasts over build's content unless a view above already does, so a view works alone in an app and nested in the console alike, and builds again when the language changes, since pages read their words as they are built. That waits for a dialog to close, and for a page to have nothing unsaved.
func Root(cx *core.Scope, build func(cx *core.Scope) core.Node) core.Node {
	words := wordingKey.Use(cx)
	if words == nil {
		words = newWording(cx)
		wordingKey.Provide(cx, words)
	}
	lastKey.Provide(cx, &last{})
	if CommandsKey.Use(cx) == nil {
		CommandsKey.Provide(cx, NewCommands(cx))
	}
	if memoryKey.Use(cx) == nil {
		ProvideMemory(cx)
	}
	content := core.Dynamic(func(cx *core.Scope) core.Node {
		words.language.Get()
		// Only the language rebuilds the view: what build itself reads is taken once, as in any component.
		return core.Untracked(cx, func() core.Node { return build(cx) })
	})
	if toasterKey.Use(cx) != nil {
		return content
	}
	toaster := ui.NewToaster(cx)
	toasterKey.Provide(cx, toaster)
	minutesKey.Provide(cx, minutes(cx))
	narrow := core.NewMemo(cx, func() bool { return cx.Env().Window().Width < ui.CompactWidth })
	return core.View{Style: ui.FillRest, Children: []core.Node{content, core.Dynamic(func(cx *core.Scope) core.Node {
		toasts := ui.Toasts{Toaster: toaster, CloseLabel: locales.Close(cx)}
		if narrow.Get() {
			toasts.Inset = underHeader(cx)
		}
		return toasts
	})}}
}

// underHeader is the room that toasts leave above them for a page's header. In a narrow window they are as wide as it is, and lay over its title and the way back.
func underHeader(cx *core.Scope) core.Points {
	const padding, gap = 16, 8
	header := core.Points(44)
	if core.Untracked(cx, cx.Env().OS) == core.OSAndroid {
		// The system's own is higher there.
		header = 64
	}
	return header + gap - padding
}

// Notify says that something is done.
func Notify(cx *core.Scope, title string) {
	if t := toasterKey.Use(cx); t != nil {
		t.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: title})
	}
}

// Offer is Notify with action, a button that runs do, such as one that takes back what is done. It stays a little longer, to be read and pressed. do may run after the page that offers it is gone.
func Offer(cx *core.Scope, title, action string, do func()) {
	if t := toasterKey.Use(cx); t != nil {
		t.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: title, Action: action, OnAction: do, Duration: 10 * time.Second})
	}
}

// Fail shows why something the user asked for did not happen. A request the app gave up on says nothing.
func Fail(cx *core.Scope, err error) {
	if err == nil || session.KindOf(err) == session.KindCanceled {
		return
	}
	if t := toasterKey.Use(cx); t != nil {
		t.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.Failed(cx), Description: Explain(cx, err)})
	}
}

// whole is d in full hours, minutes or seconds, whichever is the largest it fills, rounded up: a request sent any earlier is refused again.
func whole(d time.Duration) time.Duration {
	for _, unit := range []time.Duration{time.Hour, time.Minute} {
		if d >= unit {
			return (d + unit - 1).Truncate(unit)
		}
	}
	return (d + time.Second - 1).Truncate(time.Second)
}

// Explain is err in the user's language where its kind is known, and in Cloudflare's own words otherwise.
func Explain(cx *core.Scope, err error) string {
	detail := session.Message(err)
	switch session.KindOf(err) {
	case session.KindSignedOut:
		// Cloudflare refuses a valid token this way too when it lacks the permission, as Workers AI does, where signing in again would change nothing.
		if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == session.CodeAuthentication }) {
			return locales.Refused(cx, detail)
		}
		return locales.SignedOut(cx)
	case session.KindForbidden:
		return locales.Forbidden(cx, detail)
	case session.KindOffline:
		if lost(err) {
			return locales.Unanswered(cx, detail)
		}
		return locales.Offline(cx, detail)
	case session.KindRateLimited:
		e, _ := session.AsAPIError(err)
		if !slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Message != "" }) {
			detail = ""
		}
		if e.RetryAfter > 0 {
			return Sentences(locales.RateLimitedFor(cx, Length(cx, whole(e.RetryAfter))), detail)
		}
		if detail != "" {
			// There are limits by the day and by the account too, which waiting a moment does not help.
			return locales.RateLimitedBecause(cx, detail)
		}
		return locales.RateLimited(cx)
	case session.KindReadOnly:
		return locales.ReadOnly(cx)
	}
	return detail
}
