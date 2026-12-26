package tokens

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists the user's API tokens and an account's, shows what each may do, and makes, changes, rolls and deletes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the token with this ID, the user's own or the account's, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the lists when it is zero, the page of token, the form that edits it or makes a new one, or the choice of a form's permissions.
type route struct {
	owner Owner
	token Token
	edit  bool
	// saved receives what an edited token then is.
	saved func(Token)
	form  *form
}

// listing is an owner's tokens, or that the session may not see them.
type listing struct {
	tokens []Token
	locked bool
}

// issued is a value just made, which only the dialog that shows it holds.
type issued struct {
	title, value string
	// loose is whether the restriction to addresses asked for is missing from what Cloudflare made.
	loose bool
}

// page is the view's state: the lists, and the dialogs its pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	// account is whether the account's tokens show rather than the user's; seen is whether they ever did.
	account, seen *core.Signal[bool]
	mine, theirs  *core.Resource[listing]
	// own is the ID of the token this app signs in with.
	own     *core.Resource[string]
	query   *core.Signal[string]
	task    *kit.Task
	confirm *kit.Confirm

	open  *core.Signal[bool]
	value *core.Signal[issued]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), account: core.NewSignal(cx, false), seen: core.NewSignal(cx, false), query: core.NewSignal(cx, ""),
		task: kit.NewTask(cx), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), value: core.NewSignal(cx, issued{})}
	load := func(ctx context.Context, owner Owner) (listing, error) {
		list, err := p.client.List(ctx, owner)
		if locked(err) {
			return listing{locked: true}, nil
		}
		return listing{tokens: list}, err
	}
	p.mine = kit.NewResource(cx, v.Session, "user", nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (listing, error) { return load(ctx, User) })
	p.theirs = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, p.seen.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (listing, error) {
		return load(ctx, Owner{v.AccountID})
	})
	p.own = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (string, error) {
		return p.client.Own(ctx, v.AccountID)
	})
	kit.Hold(cx, p.open.Get)
	at := kit.Arrive(cx, v.Item)
	// Looking for all there are would load what no tab asked for yet.
	at.Lists = nil
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) { return p.find(at.Item) }, func(r route) kit.Item { return kit.Item{ID: r.token.ID, Name: r.token.Name} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.form != nil:
				return r.form.picker(cx)
			case r.edit:
				return newForm(p, cx, r).screen(cx)
			case r.token.ID != "":
				return newDetail(p, cx, r).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.lists(cx)
		}),
		p.issuedDialog(cx), p.confirm,
	}}
}

// codeUnauthorized is Cloudflare's code for a request that credentials it knows may not make.
const codeUnauthorized = 9109

// locked reports whether err says that the session is good, but not for managing these tokens.
func locked(err error) bool {
	switch session.KindOf(err) {
	case session.KindForbidden:
		return true
	case session.KindSignedOut:
		e, ok := session.AsAPIError(err)
		return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool {
			return p.Code == session.CodeAuthentication || p.Code == codeUnauthorized
		})
	}
	return false
}

// find looks for the token id among the user's own, then among the account's, whose tab then shows.
func (p *page) find(id string) (all []route, known bool, err error) {
	if p.mine.Loading() {
		return nil, false, nil
	}
	is := func(t Token) bool { return t.ID == id }
	list, _ := p.mine.Get()
	owner, known := User, slices.ContainsFunc(list.tokens, is)
	if !known {
		p.seen.Set(true)
		list, _ = p.theirs.Get()
		owner = Owner{p.AccountID}
		// Only one that neither list has is gone. While the user's own cannot be read, their tab shows why.
		if state := p.theirs.State(); p.mine.State() == core.ResourceReady {
			known, err = state == core.ResourceReady || state == core.ResourceErrored, p.theirs.Err()
		}
		if slices.ContainsFunc(list.tokens, is) {
			p.account.Set(true)
		}
	}
	for _, t := range list.tokens {
		all = append(all, route{owner: owner, token: t})
	}
	return all, known, err
}

// shown is the resource of the tab in front, and who owns its tokens.
func (p *page) shown() (*core.Resource[listing], Owner) {
	if p.account.Get() {
		return p.theirs, Owner{p.AccountID}
	}
	return p.mine, User
}

func (p *page) refetch(owner Owner) {
	if owner == User {
		p.mine.Refetch()
	} else {
		p.theirs.Refetch()
	}
}

// put is kit.Put for the tokens of owner.
func (p *page) put(owner Owner, saved Token) {
	list := p.mine
	if owner != User {
		list = p.theirs
	}
	now := core.Untracked(p.cx, func() listing { l, _ := list.Get(); return l })
	if i := slices.IndexFunc(now.tokens, func(o Token) bool { return o.ID == saved.ID }); i >= 0 {
		now.tokens = slices.Clone(now.tokens)
		now.tokens[i] = saved
		list.Mutate(now)
	}
}

// dashboard is the address of owner's tokens in Cloudflare's dashboard.
func dashboard(owner Owner) string {
	if owner == User {
		return kit.DashMyTokens.In("")
	}
	return kit.DashTokens.In(owner.AccountID)
}

func (p *page) lists(cx *core.Scope) base.NavPage {
	tabs := ui.Tabs[bool]{Variant: ui.TabsUnderline, Value: p.account.Get, Label: locales.Title(cx), TestID: "tabs", OnChange: func(account bool) {
		if account {
			p.seen.Set(true)
		}
		p.account.Set(account)
	}, Options: []ui.Option[bool]{{Value: false, Label: locales.Mine(cx)}, {Value: true, Label: locales.Theirs(cx)}}}
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{tabs}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			resource, owner := p.shown()
			return p.list(cx, resource, owner)
		}))
	loading := func() bool { r, _ := p.shown(); return r.Loading() }
	refresh := func() {
		p.own.Refetch()
		p.refetch(core.Untracked(cx, func() Owner { _, o := p.shown(); return o }))
	}
	blocked := func() bool {
		r, _ := p.shown()
		l, ok := r.Get()
		return !ok || l.locked
	}
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, Disabled: blocked, TestID: "add", OnPress: func() {
		p.nav.Push(route{owner: core.Untracked(cx, func() Owner { _, o := p.shown(); return o }), edit: true})
	}})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		resource, owner := p.shown()
		return kit.DashboardMenu(cx, dashboard(owner), kit.ExportItem(cx, "api-tokens", resource, []string{"name", "status", "expires", "last_used", "created", "modified", "creator", "id"}, func() []Token { return p.matching(resource) }, func(t Token) []string {
			return []string{t.Name, string(t.State(time.Now())), sheet.Time(t.Expires), sheet.Time(t.LastUsed), sheet.Time(t.Created), sheet.Time(t.Modified), t.Creator, t.ID}
		}))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "tokens", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// matching are the tokens of resource that match the filter.
func (p *page) matching(resource *core.Resource[listing]) []Token {
	l, _ := resource.Get()
	return kit.Filter(l.tokens, p.query.Get(), func(m kit.Matcher, t Token) bool { return m.Match(t.Name, t.ID, t.Suffix, t.Creator) })
}

// expiry puts a token that never expires after those that do.
func expiry(t Token) time.Time {
	if t.Expires.IsZero() {
		return time.Unix(1<<40, 0)
	}
	return t.Expires
}

func (p *page) list(cx *core.Scope, resource *core.Resource[listing], owner Owner) core.Node {
	// Under a name on a phone, a time says what it is, for want of the column's title.
	narrow := func() bool { return cx.Env().Window().Width < kit.CompactWidth }
	return kit.Async[listing]{Resource: resource, Locked: func(l listing) bool { return l.locked }, IsEmpty: func(l listing) bool { return !l.locked && len(l.tokens) == 0 },
		Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() listing) core.Node {
			table := func(cx *core.Scope) core.Node {
				return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
					kit.Table[Token]{TestID: "token", Label: locales.Title(cx), Rows: func() []Token { return p.matching(resource) }, Key: func(t Token) string { return t.ID }, Name: func(t Token) string {
						if own, _ := p.own.Get(); own != "" && own == t.ID {
							return t.Name + ", " + locales.ThisApp(cx)
						}
						return t.Name
					},
						OnOpen: func(t Token) { p.nav.Push(route{owner: owner, token: t}) },
						Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
						Columns: []kit.Column[Token]{
							{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(t Token) string { return t.Name }), Text: func(t Token) string { return t.Name }, Cell: func(cx *core.Scope, row func() Token) core.Node {
								return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
									core.Text{ContentFunc: func() string { return row().Name }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
									p.ownBadge(func() string { return row().ID }))
							}},
							{Title: locales.LastUsed(cx), Flex: 2, Compare: kit.ByTime(func(t Token) time.Time { return t.LastUsed }), Text: func(t Token) string {
								switch {
								case t.LastUsed.IsZero() && narrow():
									return locales.NeverUsed(cx)
								case t.LastUsed.IsZero():
									return locales.Never(cx)
								case narrow():
									return locales.Used(cx, kit.Ago(cx, t.LastUsed))
								}
								return kit.Ago(cx, t.LastUsed)
							}},
							{Title: locales.Expires(cx), Flex: 2, Compare: kit.ByTime(expiry), Text: func(t Token) string {
								switch day := date(cx, t.Expires); {
								case !narrow() && day == "":
									return locales.NoExpiry(cx)
								case !narrow() || day == "":
									return day
								case t.State(time.Now()) == Expired:
									return locales.ExpiredOn(cx, day)
								default:
									return locales.ExpiresOn(cx, day)
								}
							}},
							{Title: locales.Status(cx), Width: 88, Trailing: true, Text: func(t Token) string { return statusText(cx, t.State(time.Now())) }, Cell: func(cx *core.Scope, row func() Token) core.Node {
								return statusBadge(cx, row)
							}},
						}})
			}
			// Another load may lock or unlock the list.
			return core.Show{When: func() bool { return get().locked }, Then: func(cx *core.Scope) core.Node { return lockedNote(cx, owner) }, Else: table}
		}}
}

// lockedNote says what a session needs to manage owner's tokens.
func lockedNote(cx *core.Scope, owner Owner) core.Node {
	text := locales.LockedMine(cx)
	if owner != User {
		text = locales.LockedTheirs(cx)
	}
	return core.View{TestID: "locked", Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Padding: core.All(kit.Gutter * 2)}, Children: []core.Node{
		core.Icon{SVGFunc: lucide.LockKeyhole, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), Color: ui.ColorFaint}},
		core.Text{Content: locales.LockedTitle(cx), Style: ui.TypeTitle.Merge(core.Style{TextAlign: core.TextAlignCenter})},
		core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(420)})},
		kit.EditToken(cx),
	}}
}

// date writes t's day in the user's zone; a time never set is empty.
func date(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return i18n.FormatDate(cx.Env().Language(), t.Local(), i18n.DateOptions{Skeleton: "yMMMd"})
}

func statusText(cx *core.Scope, s Status) string {
	switch s {
	case Active:
		return locales.Active(cx)
	case Disabled:
		return locales.Disabled(cx)
	case Expired:
		return locales.Expired(cx)
	}
	return string(s)
}

func statusBadge(cx *core.Scope, token func() Token) core.Node {
	state := func() Status { return token().State(time.Now()) }
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return statusText(cx, state()) }, TestID: "status", VariantFunc: func() ui.BadgeVariant {
		switch state() {
		case Active:
			return ui.BadgeSuccess
		case Expired:
			return ui.BadgeWarn
		}
		return ui.BadgeNeutral
	}}}}
}

// ownBadge marks the token this app signs in with.
func (p *page) ownBadge(id func() string) core.Node {
	return core.Show{When: func() bool { own, _ := p.own.Get(); return own != "" && own == id() }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{Text: locales.ThisApp(cx), Variant: ui.BadgeAccent, TestID: "own"}}}
	}}
}

// warn adds to text what becomes of this app when the token id stops working as it is.
func (p *page) warn(text, id string) string {
	switch own, known := p.owns(id); {
	case !known:
		return kit.Sentences(text, locales.OwnUnknown(p.cx))
	case own:
		return kit.Sentences(text, locales.OwnWarning(p.cx))
	}
	return text
}

// owns reports whether this app signs in with the token id, and whether that is known.
func (p *page) owns(id string) (own, known bool) {
	core.Untracked(p.cx, func() struct{} {
		mine, ok := p.own.Get()
		own, known = ok && mine == id, ok && p.own.State() != core.ResourceErrored
		return struct{}{}
	})
	return own && known, known
}

// show opens the dialog with a value Cloudflare gives this once.
func (p *page) show(v issued) {
	p.value.Set(v)
	p.open.Set(true)
}

// valueWait is how long to wait for a value Cloudflare gives once.
const valueWait = time.Minute

// seenThrough is ctx for a request that answers such a value: closing what asked for it does not cut the request off, since Cloudflare may have carried it out and the value would then be lost.
func seenThrough(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), valueWait)
}

// valueExpiry is how long a copied value stays on the clipboard.
const valueExpiry = 5 * time.Minute

// issuedDialog shows a new value until the user is done with it, and forgets it then. Nothing but its button closes it.
func (p *page) issuedDialog(cx *core.Scope) core.Node {
	cx.Effect(func() {
		if !p.open.Get() {
			p.value.Set(issued{})
		}
	})
	kit.Covers(cx, p.open.Get)
	return ui.Dialog{Open: p.open.Get, OnOpenChange: func(open bool, _ base.Reason) { p.open.Set(open) }, NoCloseOnBackdropPress: true, NoCloseOnEscape: true, TestID: "value-dialog",
		TitleFunc: func() string { return p.value.Get().title }, Description: locales.OnlyOnce(cx),
		Children: []core.Node{core.VStack(core.Style{Gap: 12},
			core.HStack(core.Style{Gap: 8, Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Edges{Top: 8, Right: 6, Bottom: 8, Left: 12}},
				core.Text{ContentFunc: func() string { return p.value.Get().value }, Label: locales.Value(cx), Selectable: core.SelectableOn, TestID: "value", Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				ui.IconButton{Icon: lucide.Copy, Label: locales.Copy(cx), TestID: "copy-value", OnPress: func() {
					cx.SetClipboard(p.value.GetUntracked().value, core.ClipboardOptions{Sensitive: true, Expire: valueExpiry})
					kit.Notify(cx, locales.Copied(cx))
				}}),
			core.Show{When: func() bool { return p.value.Get().loose }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.Unrestricted(cx), Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "loose"}
			}})},
		Footer: []core.Node{ui.Button{Text: locales.Done(cx), OnPress: func() { p.open.Set(false) }, TestID: "value-done"}}}
}

// mask is how a token's value starts and ends, as far as Cloudflare says.
func mask(t Token) string {
	if t.Suffix == "" {
		return ""
	}
	return strings.TrimPrefix(t.Prefix+"_", "_") + "…" + t.Suffix
}
