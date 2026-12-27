package access

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// methodsView is the table of the login methods.
func (p *page) methodsView(cx *core.Scope) core.Node {
	return kit.Async[[]LoginMethod]{Resource: p.methods, IsEmpty: func(l []LoginMethod) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.LogIn, Title: locales.NoMethods(cx), TestID: "no-login-methods"},
		Then: func(cx *core.Scope, get func() []LoginMethod) core.Node {
			texts := func(m LoginMethod) []string { return []string{m.Name, methodType(cx, m.Type), m.ClientID} }
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterMethods(cx))),
				kit.Table[LoginMethod]{TestID: "login-method", Label: locales.Methods(cx), Rows: filtered(p, get, texts), Key: func(m LoginMethod) string { return m.ID }, OnOpen: func(m LoginMethod) { p.nav.Push(route{method: &m}) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[LoginMethod]{
						{Title: locales.Name(cx), Flex: 2, Text: func(m LoginMethod) string { return methodName(cx, m) }},
						{Title: locales.Type(cx), Flex: 2, Text: func(m LoginMethod) string { return methodType(cx, m.Type) }},
						{Title: locales.ClientId(cx), Flex: 3, Mono: true, Wide: true, Text: func(m LoginMethod) string { return m.ClientID }},
					}})
		}}
}

// methodScreen is the page of a login method: a form for what UpdateLoginMethod takes, otherwise what there is to know.
func (p *page) methodScreen(cx *core.Scope, m *LoginMethod) base.NavPage {
	p.want(tabApps, tabPolicies, tabGroups, tabMethods, tabSettings)
	if m.ID == "" || m.Editable() {
		return newMethodForm(p, cx, m).screen(cx)
	}
	rows := []core.Node{ui.FormRow{Title: locales.Type(cx), Value: func() string { return methodType(cx, m.Type) }}}
	if m.ClientID != "" {
		rows = append(rows, long(cx, locales.ClientId(cx), m.ClientID))
	}
	rows = append(rows, core.Show{When: func() bool { return len(p.usedIn(m.ID)) > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.FormRow{Title: locales.UsedIn(cx), DetailFunc: func() string { return strings.Join(p.usedIn(m.ID), ", ") }, TestID: "method-users"}
	}})
	why := locales.MethodElsewhere(cx)
	var actions []core.Node
	if m.ReadOnly {
		why = locales.MethodLocked(cx)
	} else {
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: func() { p.removeMethod(m) }, TestID: "form-delete"})
	}
	sections := []core.Node{core.Text{Content: why, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "read-only"}}
	if !m.ReadOnly {
		sections = append(sections, kit.DashboardButton(cx, kit.DashZeroTrust.In(p.AccountID)))
	}
	sections = append(sections, ui.FormSection{Children: rows})
	if list := m.Settings(); len(list) > 0 {
		sections = append(sections, keptCard(cx, list))
	}
	return kit.Page{Title: methodName(cx, *m), Body: kit.Scroll(sections...), Back: func() { p.nav.Pop(1) }, Actions: actions, TestID: "method-page"}.Screen(cx)
}

// removeMethod asks to delete the login method whose page is in the stack.
func (p *page) removeMethod(m *LoginMethod) {
	text := locales.DeleteMethodText(p.cx)
	if names := core.Untracked(p.cx, func() []string { return p.usedIn(m.ID) }); len(names) > 0 {
		text = locales.DeleteMethodUsed(p.cx, strings.Join(names, ", "))
	}
	p.confirm.Ask(locales.DeleteTitle(p.cx, methodName(p.cx, *m)), text, kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteLoginMethod(ctx, p.AccountID, m.ID) }, func() {
		kit.Notify(p.cx, locales.Deleted(p.cx))
		p.methods.Refetch()
		p.nav.Remove(func(r route) bool { return r.method == m })
	})
}

// usedIn names the applications, policies and groups about the login method, service token or list id.
func (p *page) usedIn(id string) []string {
	about := func(r Rules) bool {
		return slices.ContainsFunc(slices.Concat(r.Include, r.Require, r.Exclude), func(r Rule) bool { return r.names(id) })
	}
	var names []string
	policies, _ := p.policies.Get()
	apps, _ := p.apps.Get()
	for _, a := range apps {
		// A reusable policy stands for itself.
		own := slices.ContainsFunc(a.Policies, func(o Policy) bool {
			return about(o.Rules) && !slices.ContainsFunc(policies, func(r Policy) bool { return r.ID == o.ID })
		})
		if own || slices.Contains(a.LoginMethods, id) {
			names = append(names, a.Label())
		}
	}
	for _, o := range policies {
		if about(o.Rules) {
			names = append(names, o.Name)
		}
	}
	groups, _ := p.groups.Get()
	for _, g := range groups {
		if about(g.Rules) {
			names = append(names, g.Name)
		}
	}
	return names
}

// methodForm is the page that adds and edits a login method.
type methodForm struct {
	form
	old LoginMethod

	kind, name, clientID, secret  *core.Signal[string]
	auth, token, keys, emailClaim *core.Signal[string]
	pkce                          *core.Signal[bool]
	claims, scopes                *kit.Tags
}

func newMethodForm(p *page, cx *core.Scope, m *LoginMethod) *methodForm {
	text := func(of string) *core.Signal[string] { return core.NewSignal(cx, of) }
	list := func(of []string) *kit.Tags {
		return kit.NewTags(cx, of, func(tags, before []string) []string { return cleaned(tags, before, strings.TrimSpace) })
	}
	f := &methodForm{form: form{page: p, cx: cx, title: locales.AddMethod(cx), testID: "method-form", reload: p.methods.Refetch}, old: *m, kind: text(m.Type), name: text(m.Name), clientID: text(m.ClientID), secret: text(""),
		auth: text(m.AuthURL), token: text(m.TokenURL), keys: text(m.KeysURL), emailClaim: text(m.EmailClaim), pkce: core.NewSignal(cx, m.PKCE), claims: list(m.Claims), scopes: list(m.Scopes)}
	if m.ID != "" {
		f.title = locales.EditMethod(cx)
		f.remove = func() { p.removeMethod(m) }
	}
	f.changed = func() bool { return !sameMethod(f.next(), f.old) || f.secret.Get() != "" }
	f.valid = func() bool {
		next := f.next()
		if next.Name == "" && f.old.Name != "" || next.Type != OneTimePIN && next.ClientID == "" || f.secretNeeded() && f.typedSecret() == "" {
			return false
		}
		// What was there already is not this form's to judge.
		good := func(v, was string) bool { return isURL(v) || f.old.ID != "" && v == was }
		return next.Type != OpenID || good(next.AuthURL, f.old.AuthURL) && good(next.TokenURL, f.old.TokenURL) && good(next.KeysURL, f.old.KeysURL)
	}
	f.save = f.request
	return f
}

// next is the login method the fields describe.
func (f *methodForm) next() LoginMethod {
	m := f.old
	m.Type, m.Name = f.kind.Get(), typed(f.name.Get(), m.Name)
	if m.Type == OneTimePIN {
		return m
	}
	m.ClientID = typed(f.clientID.Get(), m.ClientID)
	if m.Type == OpenID {
		m.AuthURL, m.TokenURL, m.KeysURL, m.EmailClaim = typed(f.auth.Get(), m.AuthURL), typed(f.token.Get(), m.TokenURL), typed(f.keys.Get(), m.KeysURL), typed(f.emailClaim.Get(), m.EmailClaim)
		m.PKCE, m.Claims, m.Scopes = f.pkce.Get(), f.claims.Get(), f.scopes.Get()
	}
	return m
}

func isURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && !strings.ContainsAny(text, " \t")
}

func (f *methodForm) typedSecret() string { return strings.TrimSpace(f.secret.Get()) }

// secretNeeded reports whether the client secret has to be typed.
func (f *methodForm) secretNeeded() bool {
	next := f.next()
	return next.Type != OneTimePIN && (f.old.ID == "" || SecretNeeded(f.old, next))
}

// sameSet reports whether a and b hold the same, in whatever order.
func sameSet(a, b []string) bool {
	words := func(list []string) []string { return slices.Compact(slices.Sorted(slices.Values(list))) }
	return slices.Equal(words(a), words(b))
}

func sameMethod(a, b LoginMethod) bool {
	return a.Name == b.Name && a.Type == b.Type && a.ClientID == b.ClientID && a.AuthURL == b.AuthURL && a.TokenURL == b.TokenURL && a.KeysURL == b.KeysURL && a.PKCE == b.PKCE && a.EmailClaim == b.EmailClaim &&
		sameSet(a.Claims, b.Claims) && sameSet(a.Scopes, b.Scopes)
}

// mergeMethod puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func mergeMethod(now *LoginMethod, old, next LoginMethod) bool {
	list := func(now *[]string, old, next []string) bool {
		if sameSet(next, old) || sameSet(next, *now) {
			return true
		}
		if !sameSet(*now, old) {
			return false
		}
		*now = next
		return true
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.ClientID, old.ClientID, next.ClientID) && set(&now.AuthURL, old.AuthURL, next.AuthURL) && set(&now.TokenURL, old.TokenURL, next.TokenURL) && set(&now.KeysURL, old.KeysURL, next.KeysURL) &&
		set(&now.PKCE, old.PKCE, next.PKCE) && set(&now.EmailClaim, old.EmailClaim, next.EmailClaim) && list(&now.Claims, old.Claims, next.Claims) && list(&now.Scopes, old.Scopes, next.Scopes)
}

func (f *methodForm) request() (func(ctx context.Context) error, func()) {
	next, secret, changed := core.Untracked(f.cx, f.next), "", locales.Changed(f.cx)
	if next.Type != OneTimePIN {
		secret = core.Untracked(f.cx, f.typedSecret)
	}
	if f.old.ID == "" {
		next.Name = cmp.Or(next.Name, methodType(f.cx, next.Type))
	}
	var saved LoginMethod
	return func(ctx context.Context) (err error) {
			if f.old.ID == "" {
				saved, err = f.client.CreateLoginMethod(ctx, f.AccountID, next, secret)
				return err
			}
			saved, err = f.client.UpdateLoginMethod(ctx, f.AccountID, f.old.ID, secret, func(now *LoginMethod) error {
				// A secret that was typed is for the client and the server the form shows, not for others set meanwhile.
				if !mergeMethod(now, f.old, next) || secret != "" && (now.ClientID != next.ClientID || now.TokenURL != next.TokenURL) {
					return errors.New(changed)
				}
				return nil
			})
			return err
		}, func() {
			kit.Put(f.page.cx, f.methods, saved, func(m LoginMethod) string { return m.ID })
			f.methods.Refetch()
		}
}

func (f *methodForm) screen(cx *core.Scope) base.NavPage {
	var fields []core.Node
	if f.old.ID == "" {
		types := func() []ui.Option[string] {
			var list []ui.Option[string]
			there, _ := f.methods.Get()
			for _, kind := range []string{Google, GitHub, OpenID, OneTimePIN} {
				// There is one mailbox to send a code to, whatever the method is called.
				if kind != OneTimePIN || !slices.ContainsFunc(there, func(m LoginMethod) bool { return m.Type == OneTimePIN }) {
					list = append(list, ui.Option[string]{Value: kind, Label: methodType(cx, kind), TestID: "type-" + kind})
				}
			}
			return list
		}
		fields = append(fields, kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{OptionsFunc: types, Value: f.kind.Get, OnChange: f.kind.Set, Label: locales.Type(cx), Style: selectStyle, TestID: "method-type"}})
	} else {
		fields = append(fields, core.Text{Content: methodType(cx, f.old.Type), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "method-type"})
	}
	fields = append(fields,
		core.Show{When: func() bool { return f.old.ID != "" && len(f.usedIn(f.old.ID)) > 0 }, Then: func(cx *core.Scope) core.Node {
			return kit.Field{Label: locales.UsedIn(cx), Control: core.Text{ContentFunc: func() string { return strings.Join(f.usedIn(f.old.ID), ", ") }, Style: ui.TypeBody, TestID: "method-users"}}
		}},
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", PlaceholderFunc: func() string { return methodType(cx, f.kind.Get()) }, TestID: "method-name"}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.kind.Get() {
			case OneTimePIN:
				return core.Group{}
			case OpenID:
				return core.VStack(core.Style{Gap: 20}, f.credentials(cx), f.openID(cx))
			}
			return f.credentials(cx)
		}))
	if list := f.old.Settings(); len(list) > 0 {
		fields = append(fields, kept(cx, list))
	}
	return f.form.screen(cx, fields...)
}

// credentials are what Access and the provider know each other by.
func (f *methodForm) credentials(cx *core.Scope) core.Node {
	callback := func() string { o, _ := f.org.Get(); return o.Callback() }
	fields := []core.Node{
		kit.Field{Label: locales.RedirectUrl(cx), Control: core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 10, Right: 4, Top: 4, Bottom: 4}, MinHeight: core.Pt(36), Background: ui.ColorInset, CornerRadius: ui.RadiusControl},
			core.Text{ContentFunc: func() string {
				if err := f.org.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return callback()
			}, Selectable: core.SelectableOn, TestID: "callback", Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			core.Show{When: func() bool { return callback() != "" }, Then: func(cx *core.Scope) core.Node { return kit.CopyButton(cx, locales.RedirectUrl(cx), callback) }})},
		kit.TextField(locales.ClientId(cx), f.clientID, ui.Input{TestID: "method-client-id"}),
	}
	if !f.old.public() {
		fields = append(fields, kit.TextField(locales.ClientSecret(cx), f.secret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "method-secret", PlaceholderFunc: func() string {
			switch {
			case f.old.ID == "":
				return ""
			case f.secretNeeded():
				return locales.SecretAgain(cx)
			}
			return locales.SecretStays(cx)
		}}))
	}
	if f.old.ID == "" && f.kind.GetUntracked() == GitHub {
		fields = append(fields, core.HStack(core.Style{Gap: 12, Wrap: core.Wrap},
			core.Text{Content: locales.FinishGithub(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1)}), TestID: "finish-github"},
			kit.DashboardButton(cx, kit.DashZeroTrust.In(f.AccountID))))
	}
	return core.VStack(core.Style{Gap: 20}, fields...)
}

func (f *methodForm) openID(cx *core.Scope) core.Node {
	address := func(label string, value *core.Signal[string], hint, testID string) core.Node {
		field := kit.TextField(label, value, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: hint, TestID: testID, Invalid: func() bool { v := strings.TrimSpace(value.Get()); return v != "" && !isURL(v) }})
		field.Rule = locales.BadUrl(cx)
		return field
	}
	words := func(label string, value *kit.Tags, hint, testID string) core.Node {
		return kit.Field{Label: label, Control: value.Input(ui.TagInput{Label: label, Placeholder: hint, Style: core.Style{Width: core.Pct(100)}, TestID: testID, RemoveLabel: func(v string) string { return locales.Remove(cx, v) }})}
	}
	return core.VStack(core.Style{Gap: 20},
		address(locales.AuthUrl(cx), f.auth, "https://id.example.com/authorize", "method-auth-url"),
		address(locales.TokenUrl(cx), f.token, "https://id.example.com/token", "method-token-url"),
		address(locales.KeysUrl(cx), f.keys, "https://id.example.com/jwks.json", "method-keys-url"),
		toggle(f.pkce, locales.Pkce(cx), "method-pkce"),
		words(locales.Scopes(cx), f.scopes, "openid, email", "method-scopes"),
		kit.TextField(locales.EmailClaim(cx), f.emailClaim, ui.Input{Placeholder: "email", TestID: "method-email-claim"}),
		words(locales.Claims(cx), f.claims, "groups", "method-claims"))
}
