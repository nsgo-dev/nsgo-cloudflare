package console

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// refusals are the services that Cloudflare refused the session when they were last opened, each of an account. A token may reach one account and not another. Nothing asks for them: what the user opens tells.
type refusals struct {
	session *session.Session
	task    *kit.Task
	cx      *core.Scope
	// of has "account/service" for each.
	of *core.Signal[map[string]bool]
}

func newRefusals(cx *core.Scope, s *session.Session) *refusals {
	return &refusals{session: s, task: kit.NewTask(cx), cx: cx, of: core.NewSignalFunc(cx, map[string]bool{}, nil)}
}

func (r *refusals) has(account, service string) bool { return r.of.Get()[account+"/"+service] }

// grant is for one opening of service. Once any part of it showed it is not refused as a whole, whatever some tab needs besides.
func (r *refusals) grant(account string, service Service) *kit.Grant {
	key, shown := account+"/"+service.ID, false
	return &kit.Grant{Needs: named(service.Permissions), Change: func() { r.change(account) }, Shown: func(refused bool) {
		if refused && shown {
			return
		}
		shown = !refused
		if r.of.GetUntracked()[key] == refused {
			return
		}
		all := map[string]bool{key: refused}
		for k, v := range r.of.GetUntracked() {
			if k != key {
				all[k] = v
			}
		}
		r.of.Set(all)
	}}
}

// change opens the page of Cloudflare's dashboard that has the session's token, once it is known whether the account or the user owns it.
func (r *refusals) change(account string) {
	place := kit.DashMyTokens
	r.task.RunQuiet(func(ctx context.Context) error {
		// Credentials that may not even tell of themselves are a user's as far as anyone knows.
		if c, err := r.session.Credential(ctx, account); err == nil && c.AccountID != "" {
			place = kit.DashTokens
		}
		return ctx.Err()
	}, func() { r.cx.OpenURL(place.In(account), nil) })
}

// refusedMark is a small lock beside a service that was refused.
func refusedMark(cx *core.Scope, s Service, refused func(service string) bool) core.Node {
	return core.Show{When: func() bool { return refused(s.ID) }, Then: func(cx *core.Scope) core.Node {
		return core.Icon{SVGFunc: lucide.Lock, Label: locales.NoPermission(cx), TestID: "refused-" + s.ID, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), FlexShrink: core.NoShrink, Color: ui.ColorFaint}}
	}}
}
