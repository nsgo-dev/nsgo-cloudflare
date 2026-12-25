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

// Root is what every exported view renders through. It shows toasts over build's content unless a view above already does, so a view works alone in an app and nested in the console alike, and builds again when the language changes, since pages read their words as they are built.
func Root(cx *core.Scope, build func(cx *core.Scope) core.Node) core.Node {
	content := core.Dynamic(func(cx *core.Scope) core.Node {
		cx.Env().Language()
		// Only the language rebuilds the view: what build itself reads is taken once, as in any component.
		return core.Untracked(cx, func() core.Node { return build(cx) })
	})
	if toasterKey.Use(cx) != nil {
		return content
	}
	toaster := ui.NewToaster(cx)
	toasterKey.Provide(cx, toaster)
	minutesKey.Provide(cx, minutes(cx))
	return core.View{Style: ui.FillRest, Children: []core.Node{content, ui.Toasts{Toaster: toaster, CloseLabel: locales.Close(cx)}}}
}

// Notify says that something is done.
func Notify(cx *core.Scope, title string) {
	if t := toasterKey.Use(cx); t != nil {
		t.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: title})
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
		// There are limits by the day and by the account too, which waiting a moment does not help.
		if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Message != "" }) {
			return locales.RateLimitedBecause(cx, detail)
		}
		return locales.RateLimited(cx)
	}
	return detail
}
