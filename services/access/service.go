package access

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// secretExpiry is how long a copied secret stays on the clipboard.
const secretExpiry = 5 * time.Minute

// soon is how close a token's end has to be to stand out.
const soon = 30 * 24 * time.Hour

// lifetimes are how long the form lets a token last, and keeps how long an old secret may live beside the new one.
var (
	lifetimes = []string{"2160h", "8760h", "17520h", "43800h", "87600h", Forever}
	keeps     = []string{"1h", "24h", "168h"}
)

// tokensTab is the account's service tokens, with the dialogs that make secrets.
type tokensTab struct {
	p *page
	// sent says that a dialog's request went out, whose effect shows in the list even when the dialog closed before the answer.
	sent                 bool
	creating             *core.Signal[bool]
	name, lifetime, keep *core.Signal[string]
	// rotating is the token the rotation dialog is about.
	rotating *core.Signal[bool]
	about    *core.Signal[ServiceToken]
	made     *core.Signal[Secret]
	showing  *core.Signal[bool]
}

func newTokensTab(p *page) *tokensTab {
	flag := func() *core.Signal[bool] { return core.NewSignal(p.cx, false) }
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	s := &tokensTab{p: p, creating: flag(), rotating: flag(), showing: flag(), name: text(), lifetime: text(), keep: text(), about: core.NewSignal(p.cx, ServiceToken{}), made: core.NewSignal(p.cx, Secret{})}
	p.cx.Effect(func() {
		if !s.creating.Get() && !s.rotating.Get() && s.sent {
			s.sent = false
			p.tokens.Refetch()
		}
	})
	// The secret on screen is the only copy there is.
	kit.Hold(p.cx, s.showing.Get)
	return s
}

func (s *tokensTab) create() {
	s.name.Set("")
	s.lifetime.Set("8760h")
	s.creating.Set(true)
}

func (s *tokensTab) rotate(t ServiceToken) {
	s.about.Set(t)
	s.keep.Set("")
	s.rotating.Set(true)
}

// reveal shows a new secret, once.
func (s *tokensTab) reveal(made Secret) {
	s.made.Set(made)
	s.showing.Set(true)
}

// validity is when a token stops working in a few words, and the badge they deserve when that is news.
func validity(cx *core.Scope, t ServiceToken) (text string, badge ui.BadgeVariant, news bool) {
	left := time.Until(t.Expires)
	switch {
	case t.Disabled && !t.Leaked.IsZero():
		return locales.Leaked(cx), ui.BadgeDanger, true
	case t.Disabled:
		return locales.Disabled(cx), ui.BadgeNeutral, true
	case t.Expires.IsZero():
		return locales.Never(cx), ui.BadgeNeutral, false
	case left <= 0:
		return locales.Expired(cx), ui.BadgeDanger, true
	}
	return kit.FromNow(cx, t.Expires), ui.BadgeWarn, left < soon
}

func validityCell(cx *core.Scope, get func() ServiceToken) core.Node {
	text := func() string { t, _, _ := validity(cx, get()); return t }
	return core.Show{When: func() bool { _, _, news := validity(cx, get()); return news }, Then: func(cx *core.Scope) core.Node {
		return ui.Badge{TextFunc: text, VariantFunc: func() ui.BadgeVariant { _, v, _ := validity(cx, get()); return v }}
	}, Else: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: text, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}
	}}
}

func (s *tokensTab) view(cx *core.Scope) core.Node {
	p := s.p
	return kit.Async[[]ServiceToken]{Resource: p.tokens, IsEmpty: func(l []ServiceToken) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.NoTokens(cx), TestID: "no-tokens"},
		Then: func(cx *core.Scope, get func() []ServiceToken) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterTokens(cx))),
				kit.Table[ServiceToken]{TestID: "token", Label: locales.Tokens(cx), Rows: filtered(p, get, func(t ServiceToken) []string { return []string{t.Name, t.ClientID} }), Key: func(t ServiceToken) string { return t.ID }, OnOpen: func(t ServiceToken) { p.nav.Push(route{token: &t}) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[ServiceToken]{
						{Title: locales.Name(cx), Flex: 2, Text: func(t ServiceToken) string { return t.Name }},
						{Title: locales.ClientId(cx), Flex: 3, Mono: true, Wide: true, Text: func(t ServiceToken) string { return t.ClientID }},
						{Title: locales.Used(cx), Width: 110, Wide: true, Text: func(t ServiceToken) string { return usedText(cx, t) }},
						{Title: locales.Expires(cx), Width: 120, Trailing: true, Text: func(t ServiceToken) string { text, _, _ := validity(cx, t); return text }, Cell: func(cx *core.Scope, row func() ServiceToken) core.Node { return validityCell(cx, row) }},
					}})
		}}
}

func usedText(cx *core.Scope, t ServiceToken) string {
	if t.Used.IsZero() {
		return locales.NeverUsed(cx)
	}
	return kit.Ago(cx, t.Used)
}

// users names the policies and groups whose rules name the token id, which keep it from being deleted.
func (s *tokensTab) users(id string) []string {
	uses := func(r Rules) bool {
		return slices.ContainsFunc(slices.Concat(r.Include, r.Require, r.Exclude), func(r Rule) bool { return r.Kind == WithToken && r.Value == id })
	}
	var names []string
	policies, _ := s.p.policies.Get()
	for _, o := range policies {
		if uses(o.Rules) {
			names = append(names, o.Name)
		}
	}
	groups, _ := s.p.groups.Get()
	for _, g := range groups {
		if uses(g.Rules) {
			names = append(names, g.Name)
		}
	}
	return names
}

// screen is the page of a service token.
func (s *tokensTab) screen(cx *core.Scope, first ServiceToken) base.NavPage {
	p, pageCx := s.p, s.p.cx
	p.want(tabTokens, tabPolicies, tabGroups)
	now := core.NewMemo(cx, func() ServiceToken {
		list, _ := p.tokens.Get()
		if i := slices.IndexFunc(list, func(t ServiceToken) bool { return t.ID == first.ID }); i >= 0 {
			return list[i]
		}
		return first
	})
	enable := func(on bool) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.client.EnableToken(ctx, p.AccountID, first.ID, on)
			return err
		}
	}
	open := core.NewSignal(cx, false)
	menu := kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Rotate(cx), Icon: lucide.RotateCw, TestID: "rotate", OnSelect: func() { s.rotate(now.GetUntracked()) }},
		core.Show{When: func() bool { return !now.Get().Disabled }, Then: func(cx *core.Scope) core.Node {
			return ui.MenuItem{Text: locales.Disable(cx), Icon: lucide.Ban, TestID: "disable", OnSelect: func() {
				p.confirm.Ask(locales.DisableTitle(pageCx, now.GetUntracked().Name), locales.DisableText(pageCx), locales.DisableShort(pageCx), enable(false), p.tokens.Refetch)
			}}
		}},
		ui.MenuItem{Text: locales.DeleteToken(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			t, inUse := now.GetUntracked(), locales.TokenInUse(pageCx)
			p.confirm.Ask(locales.DeleteTitle(pageCx, t.Name), locales.DeleteTokenText(pageCx), kit.DeleteLabel(pageCx), func(ctx context.Context) error {
				err := p.client.DeleteToken(ctx, p.AccountID, t.ID)
				if InUse(err) {
					return errors.New(inUse)
				}
				return err
			}, func() {
				kit.Notify(pageCx, locales.Deleted(pageCx))
				p.tokens.Refetch()
				p.nav.Pop(1)
			})
		}})
	// next is what the token needs: another secret, to be let in again, or more time.
	next := core.NewMemo(cx, func() string {
		switch t := now.Get(); {
		case t.Disabled && !t.Leaked.IsZero():
			return "rotate"
		case t.Disabled:
			return "enable"
		case !t.Expires.IsZero():
			return "renew"
		}
		return ""
	})
	task := kit.NewTask(cx)
	main := core.Dynamic(func(cx *core.Scope) core.Node {
		switch next.Get() {
		case "rotate":
			return ui.Button{Text: locales.Rotate(cx), TestID: "rotate-now", OnPress: func() { s.rotate(now.GetUntracked()) }}
		case "enable":
			return ui.Button{Text: locales.Enable(cx), Busy: task.Busy, TestID: "enable", OnPress: func() { task.Run(enable(true), p.tokens.Refetch) }}
		case "renew":
			return ui.Button{Text: locales.Renew(cx), Variant: ui.ButtonSecondary, Busy: task.Busy, TestID: "renew", OnPress: func() {
				task.Run(func(ctx context.Context) error {
					_, err := p.client.RefreshToken(ctx, p.AccountID, first.ID)
					return err
				}, func() {
					kit.Notify(pageCx, locales.Renewed(pageCx))
					p.tokens.Refetch()
				})
			}}
		}
		return core.Group{}
	})
	body := core.Dynamic(func(cx *core.Scope) core.Node {
		t := now.Get()
		var top []core.Node
		if t.Disabled && !t.Leaked.IsZero() {
			top = append(top, core.Text{Content: locales.LeakedText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "leaked"})
		}
		state := locales.Expires(cx)
		if t.Disabled {
			state = locales.Status(cx)
		}
		rows := []core.Node{ui.FormRow{Title: state, Control: validityCell(cx, now.Get), TestID: "validity"}}
		add := func(title, value string) {
			if value != "" {
				rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
			}
		}
		add(locales.ExpiresAt(cx), kit.Time(cx, t.Expires))
		if t.Duration != Forever {
			add(locales.Lifetime(cx), durationText(cx, t.Duration))
		}
		rows = append(rows, long(cx, locales.ClientId(cx), t.ClientID))
		add(locales.Used(cx), usedText(cx, t))
		add(locales.Created(cx), kit.Time(cx, t.Created))
		if names := s.users(t.ID); len(names) > 0 {
			rows = append(rows, ui.FormRow{Title: locales.UsedIn(cx), Detail: strings.Join(names, ", "), TestID: "token-users"})
		}
		return kit.Scroll(append(top, ui.FormSection{Children: rows})...)
	})
	return kit.Page{TitleFunc: func() string { return now.Get().Name }, Body: body, Back: func() { p.nav.Pop(1) }, TestID: "token-page", Actions: []core.Node{menu, main}}.Screen(cx)
}

func (s *tokensTab) dialogs(cx *core.Scope) core.Node {
	var made Secret
	create := kit.Form{Open: s.creating, Title: locales.AddToken(cx), Action: locales.Create(cx), TestID: "token-form",
		Valid: func() bool { return strings.TrimSpace(s.name.Get()) != "" },
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			kit.TextField(locales.Name(cx), s.name, ui.Input{AutoFocus: true, TestID: "token-name"}),
			kit.Field{Label: locales.Lifetime(cx), Control: ui.Select[string]{Options: durations(cx, lifetimes, ""), Value: s.lifetime.Get, OnChange: s.lifetime.Set, Label: locales.Lifetime(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "token-lifetime"}})},
		Submit: func() func(ctx context.Context) error {
			name, lifetime := strings.TrimSpace(s.name.GetUntracked()), s.lifetime.GetUntracked()
			s.sent = true
			return func(ctx context.Context) (err error) {
				made, err = s.p.client.CreateToken(ctx, s.p.AccountID, name, lifetime)
				return err
			}
		},
		Done: func() {
			s.reveal(made)
			made = Secret{}
		}}
	leaked := func() bool { return !s.about.Get().Leaked.IsZero() }
	options := []ui.Option[string]{{Value: "", Label: locales.AtOnce(cx)}}
	for _, k := range keeps {
		length, _ := time.ParseDuration(k)
		options = append(options, ui.Option[string]{Value: k, Label: locales.After(cx, kit.Length(cx, length))})
	}
	var changed Secret
	rotate := kit.Form{Open: s.rotating, Title: locales.Rotate(cx), Action: locales.RotateShort(cx), TestID: "rotate-form",
		Fields: []core.Node{core.Show{When: leaked, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.RotateLeaked(cx), Style: ui.TypeBody}
		}, Else: func(cx *core.Scope) core.Node {
			return kit.Field{Label: locales.OldSecretEnds(cx), Control: ui.Select[string]{Options: options, Value: s.keep.Get, OnChange: s.keep.Set, Label: locales.OldSecretEnds(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "rotate-keep"}}
		}}},
		Submit: func() func(ctx context.Context) error {
			id := s.about.GetUntracked().ID
			keep, _ := time.ParseDuration(s.keep.GetUntracked())
			s.sent = true
			return func(ctx context.Context) (err error) {
				changed, err = s.p.client.RotateToken(ctx, s.p.AccountID, id, keep)
				return err
			}
		},
		Done: func() {
			s.reveal(changed)
			changed = Secret{}
		}}
	return core.Group{create, rotate, s.secret(cx)}
}

// secret is the dialog with a new secret. Only its button closes it, for a stray Escape would lose the secret for good.
func (s *tokensTab) secret(cx *core.Scope) core.Node {
	line := func(label, copyLabel, testID string, text func() string, copy func()) core.Node {
		return kit.Field{Label: label, Control: core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 10, Right: 4, Top: 4, Bottom: 4}, Background: ui.ColorInset, CornerRadius: ui.RadiusControl},
			core.Text{ContentFunc: text, Selectable: core.SelectableOn, TestID: testID, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			ui.IconButton{Icon: lucide.Copy, Label: copyLabel, OnPress: copy, TestID: "copy-" + testID})}
	}
	copied := func() { kit.Notify(s.p.cx, locales.Copied(s.p.cx)) }
	return ui.Dialog{Open: s.showing.Get, OnOpenChange: func(bool, base.Reason) {}, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, NoGrabber: true,
		TitleFunc: func() string { return s.made.Get().Name }, Description: locales.SecretOnce(cx), TestID: "secret-dialog", StyleFunc: kit.DialogWidth(cx, 480),
		Children: []core.Node{core.VStack(core.Style{Gap: 14},
			line(locales.ClientId(cx), locales.CopyClientId(cx), "client-id", func() string { return s.made.Get().ClientID }, func() {
				s.p.cx.SetClipboard(s.made.GetUntracked().ClientID, core.ClipboardOptions{})
				copied()
			}),
			line(locales.ClientSecret(cx), locales.CopySecret(cx), "client-secret", func() string { return s.made.Get().ClientSecret }, func() {
				s.p.cx.SetClipboard(s.made.GetUntracked().ClientSecret, core.ClipboardOptions{Sensitive: true, Expire: secretExpiry})
				copied()
			}))},
		Footer: []core.Node{ui.Button{Text: locales.Done(cx), TestID: "secret-done", OnPress: func() {
			s.showing.Set(false)
			s.made.Set(Secret{})
		}}}}
}
