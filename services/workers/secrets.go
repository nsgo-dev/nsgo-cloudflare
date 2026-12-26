package workers

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// secretForm is the dialog that writes a secret: a new one, or a new value for old.
type secretForm struct {
	open        *core.Signal[bool]
	old         *core.Signal[string]
	name, value *core.Signal[string]
	// lines takes a value of several lines, such as a private key, which a masked field cannot.
	lines *core.Signal[bool]
}

// secretList is the names of the script's secrets, whose values Cloudflare never gives back.
func (s *scriptPage) secretList(cx *core.Scope) core.Node {
	f := &secretForm{open: core.NewSignal(cx, false), old: core.NewSignal(cx, ""), name: core.NewSignal(cx, ""), value: core.NewSignal(cx, ""), lines: core.NewSignal(cx, false)}
	edit := func(name string) {
		f.old.Set(name)
		f.name.Set(name)
		f.value.Set("")
		f.lines.Set(false)
		f.open.Set(true)
	}
	// The value goes with the dialog.
	cx.Effect(func() {
		if !f.open.Get() {
			f.value.Set("")
		}
	})
	add := func() core.Node {
		return kit.New(ui.Button{Text: locales.AddSecret(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, OnPress: func() { edit("") }, TestID: "add-secret"})
	}
	env := newEnvForm(s, cx)
	query := core.NewSignal(cx, "")
	return core.Group{
		kit.Async[[]Secret]{Resource: s.secrets, IsEmpty: func(l []Secret) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.NoSecrets(cx), Action: core.HStack(core.Style{Gap: 8}, add(), env.button(cx)), TestID: "no-secrets"},
			Then: func(cx *core.Scope, get func() []Secret) core.Node {
				return core.VStack(ui.FillRest,
					kit.Bar(kit.Search(cx, query, locales.SearchSecrets(cx)),
						// In a narrow window the field takes what is free.
						core.Show{When: func() bool { return cx.Env().Window().Width >= kit.CompactWidth }, Then: func(*core.Scope) core.Node { return core.Spacer() }}, env.button(cx), add()),
					kit.Table[Secret]{TestID: "secret", Label: locales.Secrets(cx), Key: func(v Secret) string { return v.Name },
						Rows: func() []Secret {
							return slices.DeleteFunc(slices.Clone(get()), func(v Secret) bool { return !kit.Matches(query.Get(), v.Name) })
						},
						Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
						Columns: []kit.Column[Secret]{
							{Title: locales.Name(cx), Flex: 2, Text: func(v Secret) string { return v.Name }},
							{Title: locales.Type(cx), Flex: 1, Text: func(v Secret) string { return typeName(cx, v.Type) }},
							{Title: "", Width: 72, Trailing: true, End: true, Cell: func(cx *core.Scope, row func() Secret) core.Node {
								return core.HStack(core.Style{Gap: 2},
									// A Web Crypto key is made of more than a text.
									core.Show{When: func() bool { return row().Type == "secret_text" }, Then: func(cx *core.Scope) core.Node {
										return ui.IconButton{Icon: lucide.Pencil, LabelFunc: func() string { return locales.ReplaceNamed(cx, row().Name) }, OnPress: func() { edit(row().Name) }, TestID: "replace-secret"}
									}},
									ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteNamed(cx, row().Name) }, TestID: "delete-secret", OnPress: func() {
										name := row().Name
										s.confirm.Ask(locales.DeleteSecretTitle(s.cx, name), locales.DeleteSecretText(s.cx), kit.DeleteLabel(s.cx),
											func(ctx context.Context) error { return s.client.DeleteSecret(ctx, s.AccountID, s.name, name) },
											func() {
												kit.Notify(s.page.cx, locales.SecretDeleted(s.cx))
												s.changed()
											})
									}})
							}},
						}})
			}},
		s.secretDialog(cx, f), env.dialog(cx),
	}
}

func (s *scriptPage) secretDialog(cx *core.Scope, f *secretForm) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		title, name := locales.AddSecret(cx), core.Node(kit.TextField(locales.Name(cx), f.name, ui.Input{Placeholder: "API_TOKEN", AutoFocus: true, TestID: "secret-name"}))
		if old := f.old.Get(); old != "" {
			title, name = locales.ReplaceNamed(cx, old), nil
		}
		fields := secretValue(cx, f.value, f.lines)
		if name != nil {
			fields = append([]core.Node{name}, fields...)
		}
		return kit.Form{Open: f.open, Title: title, Action: locales.SaveAndDeploy(cx), Fields: fields, TestID: "secret-form",
			Reload: s.changed,
			Valid:  func() bool { return strings.TrimSpace(f.name.Get()) != "" && f.value.Get() != "" },
			Submit: func() func(ctx context.Context) error {
				name, value := strings.TrimSpace(f.name.GetUntracked()), f.value.GetUntracked()
				if f.old.GetUntracked() != "" {
					return func(ctx context.Context) error { return s.client.PutSecret(ctx, s.AccountID, s.name, name, value) }
				}
				exists := errors.New(locales.SecretExists(s.cx, name))
				return func(ctx context.Context) error {
					err := s.client.AddSecret(ctx, s.AccountID, s.name, name, value)
					if errors.Is(err, ErrSecretExists) {
						return exists
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(s.page.cx, locales.SecretSaved(s.cx))
				s.changed()
			}}
	})
}

// secretValue is the fields of a secret's value, hidden unless it has several lines.
func secretValue(cx *core.Scope, value *core.Signal[string], lines *core.Signal[bool]) []core.Node {
	return []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			in := ui.Input{Masked: true, TestID: "secret-value"}
			if lines.Get() {
				in = ui.Input{Multiline: true, TestID: "secret-value", Style: core.Style{MinHeight: core.Pt(96), FontFamily: ui.Mono, FontSize: 12}}
			}
			return kit.TextField(locales.Value(cx), value, in)
		}),
		core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.Lines(cx), Style: ui.TypeBody},
			ui.Switch{Label: locales.Lines(cx), Checked: lines.Get, OnChange: lines.Set, TestID: "secret-lines"}),
	}
}
