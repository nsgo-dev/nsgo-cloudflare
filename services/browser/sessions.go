package browser

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser/locales"
)

func (p *page) loadSessions(cx *core.Scope) {
	p.sessions = kit.NewResource(cx, p.Session, p.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (SessionPage, error) {
		return p.client.Sessions(ctx, p.AccountID, nil)
	})
	cx.Effect(func() {
		if p.sessions.Loading() {
			p.lists++
			p.more.Stop()
			p.more.Reset()
		}
	})
}

func (p *page) sessionText(cx *core.Scope, s Session) (string, ui.BadgeVariant) {
	switch {
	case !s.Open():
		return locales.Closed(cx), ui.BadgeNeutral
	case slices.Contains(p.closing.Get(), s.ID):
		return locales.Closing(cx), ui.BadgeWarn
	case s.Connected:
		return locales.Connected(cx), ui.BadgeSuccess
	}
	return locales.Idle(cx), ui.BadgeAccent
}

// reasonText is why a session ended, in Cloudflare's own word where that is none of those known.
func reasonText(cx *core.Scope, reason string) string {
	switch reason {
	case "NormalClosure":
		return locales.ReasonNormal(cx)
	case "BrowserIdle":
		return locales.ReasonIdle(cx)
	case "ChromiumCrashed":
		return locales.ReasonCrashed(cx)
	}
	return reason
}

func (p *page) sessionList(cx *core.Scope) core.Node {
	// The open ones are what takes up the account's browsers.
	rows := func() []Session {
		l, _ := p.sessions.Get()
		q := p.query.Get()
		all := slices.DeleteFunc(slices.Clone(l.Sessions), func(s Session) bool { return !kit.Matches(q, s.ID, s.Reason, reasonText(cx, s.Reason)) })
		slices.SortStableFunc(all, func(a, b Session) int {
			if a.Open() != b.Open() {
				if a.Open() {
					return -1
				}
				return 1
			}
			return b.Started.Compare(a.Started)
		})
		return all
	}
	can := func(s Session) bool { return s.Open() && !slices.Contains(p.closing.Get(), s.ID) }
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.SearchSessions(cx))),
		kit.Async[SessionPage]{Resource: p.sessions, IsEmpty: func(l SessionPage) bool { return len(l.Sessions) == 0 }, Empty: kit.Blank{Icon: lucide.AppWindow, Title: locales.NoSessions(cx), TestID: "no-sessions"}, Then: func(cx *core.Scope, _ func() SessionPage) core.Node {
			return kit.Table[Session]{TestID: "session", Label: locales.Sessions(cx), Rows: rows, Key: func(s Session) string { return s.ID }, OnLoadMore: p.moreSessions,
				Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
				Columns: []kit.Column[Session]{
					{Title: "ID", Flex: 3, Mono: true, Text: func(s Session) string { return s.ID }},
					{Title: locales.Started(cx), Width: 120, Text: func(s Session) string { return kit.Ago(cx, s.Started) }},
					{Title: locales.Lasted(cx), Width: 110, Text: func(s Session) string {
						if s.Open() || s.Started.IsZero() {
							return ""
						}
						return length(cx, s.Ended.Sub(s.Started))
					}},
					{Title: locales.Reason(cx), Flex: 2, Text: func(s Session) string { return reasonText(cx, s.Reason) }},
					{Title: locales.State(cx), Width: 100, Trailing: true, Text: func(s Session) string { text, _ := p.sessionText(cx, s); return text }, Cell: func(cx *core.Scope, row func() Session) core.Node {
						return ui.Badge{TextFunc: func() string { text, _ := p.sessionText(cx, row()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := p.sessionText(cx, row()); return v }, TestID: "state"}
					}},
					{Width: 28, Trailing: true, Blank: func(s Session) bool { return !can(s) }, Cell: func(cx *core.Scope, row func() Session) core.Node {
						return core.Show{When: func() bool { return can(row()) }, Then: func(cx *core.Scope) core.Node {
							return ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.CloseSession(cx) + ": " + row().ID }, TestID: "close-session", OnPress: func() { p.closeSession(core.Untracked(cx, row)) }}
						}}
					}},
				}}
		}},
		kit.Trouble(cx, p.more.Err, p.moreSessions))
}

// closesIn is how long Cloudflare is given to close a session before the list looks again.
const closesIn = 3 * time.Second

func (p *page) closeSession(s Session) {
	p.confirm.Ask(locales.CloseTitle(p.cx), locales.CloseText(p.cx), locales.CloseSession(p.cx), func(ctx context.Context) error { return p.client.CloseSession(ctx, p.AccountID, s.ID) }, func() {
		p.closing.Set(append(slices.Clone(p.closing.GetUntracked()), s.ID))
		// The question's own scope is about to go, and a timer with it.
		p.cx.Run(func() { p.cx.AfterFunc(closesIn, p.sessions.Refetch) })
	})
}

// moreSessions adds the sessions after the last ones.
func (p *page) moreSessions() {
	now := core.Untracked(p.cx, func() SessionPage { l, _ := p.sessions.Get(); return l })
	if !now.More || core.Untracked(p.cx, p.sessions.Loading) {
		return
	}
	list := p.lists
	var next SessionPage
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.Sessions(ctx, p.AccountID, now.Sessions)
		return err
	}, func() {
		// A refresh has begun a new list meanwhile.
		if p.lists == list {
			p.sessions.Mutate(SessionPage{Sessions: slices.Concat(now.Sessions, next.Sessions), More: next.More})
		}
	})
}
