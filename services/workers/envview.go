package workers

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// envForm is the dialog that takes the text of a .env file, pasted or from a file, and says which of its names are secrets.
type envForm struct {
	*scriptPage
	open *core.Signal[bool]
	text *core.Signal[string]
	// plain has the names that become variables rather than secrets.
	plain   *core.Signal[map[string]bool]
	reading *kit.Task
}

func newEnvForm(s *scriptPage, cx *core.Scope) *envForm {
	f := &envForm{scriptPage: s, open: core.NewSignal(cx, false), text: core.NewSignal(cx, ""), plain: core.NewSignalFunc(cx, map[string]bool{}, nil), reading: kit.NewTask(cx)}
	// The values go with the dialog.
	cx.Effect(func() {
		if !f.open.Get() {
			f.reading.Stop()
			f.text.Set("")
			f.plain.Set(map[string]bool{})
		}
	})
	return f
}

// had is the binding of that name the script has now.
func (f *envForm) had(name string) Binding {
	v, _ := f.settings.Get()
	if i := slices.IndexFunc(v.Bindings, func(b Binding) bool { return b.Name == name }); i >= 0 {
		return v.Bindings[i]
	}
	return Binding{}
}

// all is what the text sets. A secret stays one, since its value would be lost.
func (f *envForm) all() ([]Variable, error) {
	all, err := ParseEnv(f.text.Get())
	for i, v := range all {
		all[i].Secret = !f.plain.Get()[v.Name] || f.had(v.Name).Type == "secret_text"
	}
	return all, err
}

func (f *envForm) names() []string {
	all, _ := f.all()
	names := make([]string, len(all))
	for i, v := range all {
		names[i] = v.Name
	}
	return names
}

// blocked reports whether the name belongs to something that a text cannot take the place of.
func (f *envForm) blocked(name string) bool {
	switch f.had(name).Type {
	case "", "plain_text", "json", "secret_text":
		return false
	}
	return true
}

func (f *envForm) choose() {
	f.cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
		kit.Fail(f.page.cx, err)
		if len(files) == 0 {
			return
		}
		const most = 1 << 20
		var text []byte
		large := errors.New(locales.TooLarge(f.cx))
		f.reading.Run(func(ctx context.Context) error {
			if files[0].Temporary {
				defer os.Remove(files[0].Path)
			}
			r, err := files[0].Open()
			if err != nil {
				return err
			}
			defer r.Close()
			if text, err = io.ReadAll(io.LimitReader(r, most+1)); err == nil && len(text) > most {
				err = large
			}
			// A form that closed meanwhile is not to open with the values.
			return cmp.Or(err, ctx.Err())
		}, func() {
			if f.open.GetUntracked() {
				f.text.Set(string(text))
			}
		})
	})
}

func (f *envForm) dialog(cx *core.Scope) core.Node {
	invalid := func() bool { _, err := f.all(); return err != nil }
	field := kit.TextField(".env", f.text, ui.Input{Multiline: true, AutoFocus: true, Placeholder: "API_TOKEN=…", TestID: "env-text", Invalid: invalid, Style: core.Style{MinHeight: core.Pt(120), MaxHeight: core.Pt(200), FontFamily: ui.Mono, FontSize: 12}})
	return kit.Form{Open: f.open, Title: locales.ImportEnv(cx), Action: locales.SaveAndDeploy(cx), TestID: "env-form", Reload: f.changed,
		Fields: []core.Node{
			field,
			core.HStack(core.Style{}, ui.Button{Text: locales.ChooseFile(cx), Icon: lucide.FileInput, Variant: ui.ButtonSecondary, Busy: f.reading.Busy, OnPress: f.choose, TestID: "env-file"}),
			core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
				return core.Text{Role: core.RoleAlert, TestID: "env-problem", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), ContentFunc: func() string {
					_, err := f.all()
					if e, ok := errors.AsType[*EnvError](err); ok {
						return locales.EnvLine(cx, e.Line)
					}
					return ""
				}}
			}},
			core.Show{When: func() bool { return len(f.names()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return scrolled(ui.FormSection{TestID: "env-names", Children: []core.Node{core.Each(f.names, func(name string) string { return name }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
					return f.row(cx, item)
				})}})
			}},
			f.caution(cx, func() bool {
				all, _ := f.all()
				return slices.ContainsFunc(all, func(v Variable) bool { return !v.Secret })
			}),
		},
		Valid: func() bool {
			names := f.names()
			return len(names) > 0 && !invalid() && !slices.ContainsFunc(names, f.blocked)
		},
		Submit: func() func(ctx context.Context) error {
			all := core.Untracked(cx, func() []Variable { all, _ := f.all(); return all })
			explain, taken := f.explainer(), errors.New(locales.NamesTaken(f.cx))
			return func(ctx context.Context) error {
				err := f.client.SetVariables(ctx, f.AccountID, f.name, all)
				if errors.Is(err, ErrBindingExists) || errors.Is(err, ErrSecretExists) {
					return taken
				}
				return explain(err)
			}
		},
		Done: func() {
			kit.Notify(f.page.cx, locales.EnvSaved(f.cx))
			f.changed()
		}}
}

// row is a name of the text, what it replaces, and whether it is a secret.
func (f *envForm) row(cx *core.Scope, name func() string) core.Node {
	return ui.FormRow{TitleFunc: name, TitleMaxLines: 1, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "env-name",
		DetailFunc: func() string {
			had := f.had(name())
			switch {
			case had.Type == "":
				return ""
			case f.blocked(name()):
				return locales.TakenBy(cx, typeName(cx, had.Type))
			}
			return locales.Replaces(cx, typeName(cx, had.Type))
		},
		Control: core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter}, core.Text{Content: locales.TypeSecret(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
			ui.Switch{LabelFunc: func() string { return locales.SecretNamed(cx, name()) }, TestID: "env-secret", Disabled: func() bool { return f.had(name()).Type == "secret_text" },
				Checked: func() bool { return !f.plain.Get()[name()] || f.had(name()).Type == "secret_text" },
				OnChange: func(secret bool) {
					plain := maps.Clone(f.plain.GetUntracked())
					plain[name()] = !secret
					f.plain.Set(plain)
				}})}
}

// button opens the dialog from beside the search of a narrow window.
func (f *envForm) button(cx *core.Scope) core.Node {
	return ui.IconButton{Icon: lucide.FileInput, Label: locales.ImportEnv(cx), OnPress: func() { f.open.Set(true) }, TestID: "import-env"}
}
