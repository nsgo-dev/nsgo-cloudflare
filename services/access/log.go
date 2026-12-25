package access

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// typing is how long the search waits for another key before it asks.
const typing = 300 * time.Millisecond

// loginBatch is the logins of one search as far as they are loaded.
type loginBatch struct {
	query  LoginQuery
	logins []Login
}

// loginsTab is the account's login log.
type loginsTab struct {
	p     *page
	email *core.Signal[string]
	first *core.Resource[loginBatch]
	// older are the pages after the first, of the query they were asked with.
	older *core.Signal[loginBatch]
	ended *core.Signal[bool]
	more  *kit.Task
	open  *core.Signal[bool]
	shown *core.Signal[Login]
}

func newLoginsTab(p *page) *loginsTab {
	cx := p.cx
	l := &loginsTab{p: p, email: core.NewSignal(cx, ""), older: core.NewSignalFunc(cx, loginBatch{}, nil), ended: core.NewSignal(cx, false), more: kit.NewTask(cx), open: core.NewSignal(cx, false), shown: core.NewSignal(cx, Login{})}
	seen := p.when(tabLogins)
	l.first = core.NewResource(cx, func() (string, bool) { _, ok := seen(); return l.email.Get(), ok }, func(ctx context.Context, email string, _ core.ResourceInfo) (loginBatch, error) {
		q := LoginQuery{Email: email, Until: time.Now(), Page: 1}
		list, err := p.client.Logins(ctx, p.AccountID, q)
		return loginBatch{query: q, logins: list}, err
	})
	stop := func() bool { return false }
	cx.Effect(func() {
		q := strings.TrimSpace(p.query.Get())
		stop()
		stop = cx.AfterFunc(typing, func() {
			if p.tab.GetUntracked() == tabLogins {
				l.email.Set(q)
			}
		})
	})
	cx.Effect(func() {
		b, _ := l.first.Get()
		l.older.Set(loginBatch{query: b.query})
		l.ended.Set(len(b.logins) < LoginLimit)
	})
	return l
}

func (l *loginsTab) refresh() { l.first.Refetch() }

// loadMore adds the page after the last one loaded.
func (l *loginsTab) loadMore() {
	b := core.Untracked(l.p.cx, func() loginBatch { b, _ := l.first.Get(); return b })
	if l.ended.GetUntracked() || core.Untracked(l.p.cx, l.first.Loading) || len(b.logins) == 0 {
		return
	}
	older := l.older.GetUntracked()
	q := older.query
	q.Page++
	var next []Login
	l.more.Run(func(ctx context.Context) (err error) {
		next, err = l.p.client.Logins(ctx, l.p.AccountID, q)
		return err
	}, func() {
		// Another search or a refresh came meanwhile.
		if l.older.GetUntracked().query != older.query {
			return
		}
		had := map[string]bool{}
		for _, old := range slices.Concat(b.logins, older.logins) {
			had[old.Key()] = true
		}
		fresh := slices.DeleteFunc(slices.Clone(next), func(n Login) bool { return had[n.Key()] })
		// A page of nothing new is what an API that ignores the page answers.
		l.ended.Set(len(next) < LoginLimit || len(fresh) == 0)
		l.older.Set(loginBatch{query: q, logins: append(slices.Clone(older.logins), fresh...)})
	})
}

// who names the visitor: a program has no address.
func who(cx *core.Scope, l Login) string { return cmp.Or(l.Email, locales.Token(cx)) }

func (l *loginsTab) appName(login Login) string {
	return cmp.Or(named(l.p.apps, func(a App) (string, string) { return a.ID, a.Name }, login.AppID), login.App)
}

func allowedText(cx *core.Scope, l Login) string {
	if l.Allowed {
		return locales.Allowed(cx)
	}
	return locales.Blocked(cx)
}

func (l *loginsTab) view(cx *core.Scope) core.Node {
	rows := func(get func() loginBatch) func() []Login {
		return func() []Login {
			b, older := get(), l.older.Get()
			if older.query.Email != b.query.Email || older.query.Until != b.query.Until {
				return b.logins
			}
			return slices.Concat(b.logins, older.logins)
		}
	}
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if l.email.Get() != "" {
			return l.p.noMatch(cx)
		}
		return kit.Blank{Icon: lucide.LogIn, Title: locales.NoLogins(cx), TestID: "no-logins"}
	})
	return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, l.p.query, locales.FilterLogins(cx))),
		kit.Async[loginBatch]{Resource: l.first, IsEmpty: func(b loginBatch) bool { return len(b.logins) == 0 }, Empty: empty,
			Then: func(cx *core.Scope, get func() loginBatch) core.Node {
				return kit.Table[Login]{TestID: "login", Label: locales.Logins(cx), Rows: rows(get), Key: Login.Key, Name: func(login Login) string { return who(cx, login) }, OnLoadMore: l.loadMore,
					OnOpen: func(login Login) {
						l.shown.Set(login)
						l.open.Set(true)
					},
					Columns: []kit.Column[Login]{
						{Title: locales.Who(cx), Flex: 3, Text: func(login Login) string { return who(cx, login) }},
						{Title: locales.Application(cx), Flex: 2, Text: l.appName},
						{Title: locales.Result(cx), Width: 84, Trailing: true, Text: func(login Login) string { return allowedText(cx, login) }, Cell: func(cx *core.Scope, row func() Login) core.Node {
							return ui.Badge{TextFunc: func() string { return allowedText(cx, row()) }, VariantFunc: func() ui.BadgeVariant {
								if row().Allowed {
									return ui.BadgeSuccess
								}
								return ui.BadgeDanger
							}}
						}},
						{Title: locales.Method(cx), Width: 130, Wide: true, Text: func(login Login) string { return methodType(cx, login.Method) }},
						{Title: locales.IpAddress(cx), Flex: 2, Mono: true, Wide: true, Text: func(login Login) string { return login.IP }},
						{Title: locales.Time(cx), Width: 96, Text: func(login Login) string { return kit.Ago(cx, login.Time) }},
					}}
			}}, l.info(cx))
}

// info shows the whole of a login.
func (l *loginsTab) info(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		login := l.shown.Get()
		var rows []core.Node
		add := func(title, value string, copy bool) {
			switch {
			case value == "":
			case copy:
				rows = append(rows, kit.Value(cx, title, func() string { return value }))
			default:
				rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
			}
		}
		add(locales.Result(cx), allowedText(cx, login), false)
		add(locales.Application(cx), l.appName(login), false)
		add(locales.Address(cx), login.App, true)
		add(locales.Method(cx), methodType(cx, login.Method), false)
		add(locales.IpAddress(cx), login.IP, true)
		add(locales.Time(cx), kit.Time(cx, login.Time), false)
		add("Ray ID", login.Ray, true)
		return kit.Info{Open: l.open, Title: who(cx, login), Children: []core.Node{ui.FormSection{Children: rows}}, TestID: "login-info"}
	})
}
