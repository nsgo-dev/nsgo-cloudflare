package access

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// settingsView is what the account's Access has once.
func (p *page) settingsView(cx *core.Scope) core.Node {
	return kit.Async[Organization]{Resource: p.org, Then: func(cx *core.Scope, get func() Organization) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			o := get()
			row := func(title, value string) core.Node {
				return ui.FormRow{Title: title, Value: func() string { return value }}
			}
			session := locales.Standard(cx)
			if o.Session != "" {
				session = durationText(cx, o.Session)
			}
			about := []core.Node{row(locales.Name(cx), o.Name)}
			if o.Domain != "" {
				about = append(about, long(cx, locales.TeamDomain(cx), o.Domain))
			}
			sections := []core.Node{ui.FormSection{Children: append(about, row(locales.GlobalSession(cx), session)), TestID: "organization"},
				kit.Field{Label: locales.LoginPage(cx), Control: loginPreview(cx, func() LoginPage { return o.LoginPage })}}
			if o.LoginPage.Logo != "" {
				sections = append(sections, ui.FormSection{Children: []core.Node{long(cx, locales.LogoUrl(cx), o.LoginPage.Logo)}})
			}
			if list := o.Settings(); len(list) > 0 {
				sections = append(sections, keptCard(cx, list))
			}
			return kit.Scroll(sections...)
		})
	}}
}

// loginPreview shows the words of the login page in its colours.
func loginPreview(cx *core.Scope, get func() LoginPage) core.Node {
	// color is text's, or without one what reads beside beside's, and the theme's where neither says any.
	color := func(text, beside string, otherwise core.Color) core.Color {
		if c, err := core.ParseColor(text); err == nil && isColor(text) {
			return c
		}
		if c, err := core.ParseColor(beside); err == nil && isColor(beside) {
			if c.Dark() {
				return core.RGB(0xffffff)
			}
			return core.RGB(0x000000)
		}
		return otherwise
	}
	line := func(text func() string, style core.Style) core.Node {
		return core.Show{When: func() bool { return text() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: text, Style: style.Merge(core.Style{TextAlign: core.TextAlignCenter}), StyleFunc: func() core.Style { return core.Style{Color: color(get().Text, get().Background, core.ColorText)} }}
		}}
	}
	return core.View{TestID: "login-preview", Style: core.Style{Padding: core.Symmetric(24, 16), Gap: 16, AlignItems: core.AlignCenter, CornerRadius: ui.RadiusControl, BorderWidth: 1, BorderColor: ui.ColorLine},
		StyleFunc: func() core.Style { return core.Style{Background: color(get().Background, get().Text, ui.ColorInset)} },
		Children: []core.Node{
			line(func() string { return cmp.Or(get().Header, locales.NoHeader(cx)) }, ui.TypeTitle),
			line(func() string { return get().Footer }, ui.TypeCaption)}}
}

// isColor reports whether text is a colour written as #rgb or #rrggbb.
func isColor(text string) bool {
	digits, ok := strings.CutPrefix(text, "#")
	return ok && (len(digits) == 3 || len(digits) == 6) && strings.Trim(digits, "0123456789abcdefABCDEF") == ""
}

// settingsForm is the page that edits the organization.
type settingsForm struct {
	form
	old                                  Organization
	name, session                        *core.Signal[string]
	header, footer, logo, background, on *core.Signal[string]
}

func newSettingsForm(p *page, cx *core.Scope, o Organization) *settingsForm {
	text := func(of string) *core.Signal[string] { return core.NewSignal(cx, of) }
	l := o.LoginPage
	f := &settingsForm{form: form{page: p, cx: cx, title: locales.EditSettings(cx), testID: "settings-form", reload: p.org.Refetch}, old: o, name: text(o.Name), session: text(o.Session),
		header: text(l.Header), footer: text(l.Footer), logo: text(l.Logo), background: text(l.Background), on: text(l.Text)}
	f.changed = func() bool {
		n := f.next()
		return n.Name != o.Name || n.Session != o.Session || n.LoginPage != o.LoginPage
	}
	f.valid = func() bool {
		n := f.next()
		return (n.Name != "" || o.Name == "") && !f.badLogo() && !badColor(f.background, l.Background) && !badColor(f.on, l.Text)
	}
	f.save = func() (func(ctx context.Context) error, func()) {
		n, changed := core.Untracked(cx, f.next), locales.Changed(cx)
		return func(ctx context.Context) error {
			_, err := p.client.UpdateOrganization(ctx, p.AccountID, func(now *Organization) error {
				if !mergeOrganization(now, o, n) {
					return errors.New(changed)
				}
				return nil
			})
			return err
		}, p.org.Refetch
	}
	return f
}

// mergeOrganization puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func mergeOrganization(now *Organization, old, next Organization) bool {
	was, is := old.LoginPage.parts(), next.LoginPage.parts()
	for name, v := range now.LoginPage.parts() {
		if !set(v, *was[name], *is[name]) {
			return false
		}
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.Session, old.Session, next.Session)
}

// next is the organization the fields describe.
func (f *settingsForm) next() Organization {
	o := f.old
	o.Name, o.Session, o.LoginPage = typed(f.name.Get(), o.Name), f.session.Get(), f.look()
	return o
}

func (f *settingsForm) look() LoginPage {
	l := f.old.LoginPage
	return LoginPage{Header: typed(f.header.Get(), l.Header), Footer: typed(f.footer.Get(), l.Footer), Logo: typed(f.logo.Get(), l.Logo), Background: typed(f.background.Get(), l.Background), Text: typed(f.on.Get(), l.Text)}
}

func (f *settingsForm) badLogo() bool {
	v := typed(f.logo.Get(), f.old.LoginPage.Logo)
	return v != "" && v != f.old.LoginPage.Logo && !isURL(v)
}

func badColor(value *core.Signal[string], was string) bool {
	v := typed(value.Get(), was)
	return v != "" && v != was && !isColor(v)
}

func (f *settingsForm) screen(cx *core.Scope) base.NavPage {
	color := func(label string, value *core.Signal[string], was, hint, testID string) core.Node {
		field := kit.TextField(label, value, ui.Input{Placeholder: hint, TestID: testID, Invalid: func() bool { return badColor(value, was) }})
		field.Rule = locales.BadColor(cx)
		return field
	}
	logo := kit.TextField(locales.LogoUrl(cx), f.logo, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "https://example.com/logo.png", TestID: "settings-logo", Invalid: f.badLogo})
	logo.Rule = locales.BadUrl(cx)
	return f.form.screen(cx,
		kit.TextField(locales.Name(cx), f.name, ui.Input{TestID: "settings-name"}),
		// The first of the others is to ask at every request, which only an application can.
		kit.Field{Label: locales.GlobalSession(cx), Control: ui.Select[string]{Options: durations(cx, sessions[1:], f.old.Session), Value: f.session.Get, OnChange: f.session.Set, Label: locales.GlobalSession(cx), Placeholder: locales.Standard(cx), Style: selectStyle, TestID: "settings-session"}},
		kit.Field{Label: locales.LoginPage(cx), Control: loginPreview(cx, f.look)},
		kit.TextField(locales.HeaderText(cx), f.header, ui.Input{TestID: "settings-header"}),
		kit.TextField(locales.FooterText(cx), f.footer, ui.Input{TestID: "settings-footer"}),
		logo,
		color(locales.BackgroundColor(cx), f.background, f.old.LoginPage.Background, "#ffffff", "settings-background"),
		color(locales.TextColor(cx), f.on, f.old.LoginPage.Text, "#1f2937", "settings-color"))
}
