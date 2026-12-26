package workers

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// everything is the path rule that includes all there is.
const everything = "*"

// buildForm is the settings of a script's builds, and the dialogs that change them and their variables.
type buildForm struct {
	*scriptPage
	config func() BuildConfig

	open *core.Signal[bool]
	// was is what the dialog opened with, and preview whether it changes the settings of previews.
	was                                      *core.Signal[BuildConfig]
	preview                                  *core.Signal[bool]
	branch, build, deploy, root, paths, skip *core.Signal[string]
	caching                                  *core.Signal[bool]

	// The other dialog makes a variable, or changes old when that has a name.
	naming      *core.Signal[bool]
	old         *core.Signal[BuildVariable]
	name, value *core.Signal[string]
	secret      *core.Signal[bool]
}

func (s *scriptPage) buildSettings(cx *core.Scope, config func() BuildConfig) core.Node {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	flag := func() *core.Signal[bool] { return core.NewSignal(cx, false) }
	f := &buildForm{scriptPage: s, config: config, open: flag(), was: core.NewSignalFunc(cx, BuildConfig{}, nil), preview: flag(), branch: text(), build: text(), deploy: text(), root: text(), paths: text(), skip: text(), caching: flag(),
		naming: flag(), old: core.NewSignal(cx, BuildVariable{}), name: text(), value: text(), secret: flag()}
	// The value goes with the dialog.
	cx.Effect(func() {
		if !f.naming.Get() {
			f.value.Set("")
		}
	})
	return core.Group{
		kit.Scroll(
			ui.FormSection{Title: locales.Repository(cx), TestID: "repository", Children: []core.Node{
				ui.FormRow{TitleFunc: func() string { return config().Repository }, Value: func() string { return providerName(config().Provider) }},
				kit.Row(ui.FormRow{Title: locales.ProductionBranch(cx), Value: func() string { return config().Branch }, OnPress: func() { f.edit(false) }, TestID: "production-branch"}),
			}},
			f.section(cx, false), f.variables(cx, false),
			ui.FormSection{TestID: "previews", Children: []core.Node{
				ui.FormRow{Title: locales.BuildPreviews(cx), Detail: locales.BuildPreviewsText(cx), Control: ui.Switch{Label: locales.BuildPreviews(cx), TestID: "build-previews", Checked: func() bool { return config().Previews }, Disabled: s.task.Busy, OnChange: f.switchPreviews}},
			}},
			f.section(cx, true), f.variables(cx, true),
		),
		f.dialog(cx), f.variableDialog(cx),
	}
}

// providerName is what a Git host calls itself.
func providerName(provider string) string {
	switch provider {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	}
	return provider
}

// title names a set of settings or, with variables, the variables of one.
func (f *buildForm) title(cx *core.Scope, preview, variables bool) string {
	switch {
	case preview && variables:
		return locales.PreviewVariables(cx)
	case preview:
		return locales.PreviewBuilds(cx)
	case variables:
		return locales.ProductionVariables(cx)
	}
	return locales.ProductionBuilds(cx)
}

func (f *buildForm) section(cx *core.Scope, preview bool) core.Node {
	id := "production-"
	if preview {
		id = "preview-"
	}
	// The commands and the rules stand under their titles, since they can be long.
	row := func(title, name string, value func(BuildSettings) string) core.Node {
		return kit.Row(ui.FormRow{Title: title, TestID: id + name, OnPress: func() { f.edit(preview) }, DetailFunc: func() string {
			if text := value(f.config().of(preview)); text != "" {
				return text
			}
			return locales.NoneSet(cx)
		}})
	}
	return ui.FormSection{Title: f.title(cx, preview, false), TestID: id + "settings", Children: []core.Node{
		row(locales.BuildCommand(cx), "build", func(s BuildSettings) string { return s.BuildCommand }),
		row(locales.DeployCommand(cx), "deploy", func(s BuildSettings) string { return s.DeployCommand }),
		row(locales.RootDirectory(cx), "root", func(s BuildSettings) string { return s.Root }),
		row(locales.WatchedPaths(cx), "paths", func(s BuildSettings) string { return rulesText(cx, s.Includes, s.Excludes) }),
		kit.Row(ui.FormRow{Title: locales.BuildCache(cx), TestID: id + "cache", OnPress: func() { f.edit(preview) }, Value: func() string { return kit.OnOff(cx, f.config().of(preview).Caching) }}),
	}}
}

// rulesText is what include and exclude leave of the repository's paths.
func rulesText(cx *core.Scope, include, exclude []string) string {
	text := locales.AllPaths(cx)
	if len(include) > 0 && !slices.Contains(include, everything) {
		text = strings.Join(include, ", ")
	}
	if len(exclude) > 0 {
		text = locales.Except(cx, text, strings.Join(exclude, ", "))
	}
	return text
}

func (f *buildForm) variables(cx *core.Scope, preview bool) core.Node {
	id := "production"
	if preview {
		id = "preview"
	}
	list := func() []BuildVariable { return f.config().of(preview).Variables }
	return ui.FormSection{Title: f.title(cx, preview, true), TestID: id + "-variables", Children: []core.Node{
		core.Each(list, func(v BuildVariable) string { return v.Name }, func(cx *core.Scope, v func() BuildVariable, _ func() int) core.Node {
			return kit.Row(ui.FormRow{TitleFunc: func() string { return v().Name }, TitleMaxLines: 1, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "build-variable", OnPress: func() { f.editVariable(preview, v()) }, Value: func() string {
				if v().Secret {
					return locales.TypeSecret(cx)
				}
				return strings.ReplaceAll(v().Value, "\n", " ")
			}})
		}),
		ui.FormRow{Title: locales.AddBuildVariable(cx), Variant: ui.FormRowAccent, OnPress: func() { f.editVariable(preview, BuildVariable{}) }, TestID: "add-" + id + "-variable"},
	}}
}

// saved says that the settings changed and loads them as they are now.
func (f *buildForm) saved() {
	kit.Notify(f.page.cx, locales.BuildSettingsSaved(f.cx))
	f.scriptPage.build.config.Refetch()
}

func (f *buildForm) switchPreviews(on bool) {
	was, explain := core.Untracked(f.cx, f.config), f.buildError()
	now := was
	now.Previews = on
	f.task.Run(func(ctx context.Context) error {
		return explain(f.client.SetBuildConfig(ctx, f.AccountID, f.scriptPage.name, was, now))
	}, func() {
		// A change of the settings made meanwhile is not taken back.
		config := core.Untracked(f.cx, f.config)
		config.Previews = on
		kit.Settle(f.cx, f.scriptPage.build.config, &config)
	})
}

func (f *buildForm) edit(preview bool) {
	was := core.Untracked(f.cx, f.config)
	s := was.of(preview)
	f.was.Set(was)
	f.preview.Set(preview)
	f.branch.Set(was.Branch)
	f.build.Set(s.BuildCommand)
	f.deploy.Set(s.DeployCommand)
	f.root.Set(s.Root)
	f.paths.Set(strings.Join(s.Includes, "\n"))
	f.skip.Set(strings.Join(s.Excludes, "\n"))
	f.caching.Set(s.Caching)
	f.open.Set(true)
}

// rules are the lines of text.
func rules(text string) []string {
	var list []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			list = append(list, line)
		}
	}
	return list
}

// misplaced reports whether a rule of text has a * where Cloudflare does not take it for one.
func misplaced(text string) bool {
	return slices.ContainsFunc(rules(text), func(rule string) bool {
		return len(rule) > 2 && strings.Contains(rule[1:len(rule)-1], everything)
	})
}

// filled is what the fields say. Includes that were emptied include everything, where Cloudflare would find nothing to build.
func (f *buildForm) filled() BuildConfig {
	was, preview := f.was.Get(), f.preview.Get()
	now, s := was, was.of(preview)
	s.BuildCommand, s.DeployCommand, s.Root, s.Caching = strings.TrimSpace(f.build.Get()), strings.TrimSpace(f.deploy.Get()), strings.TrimSpace(f.root.Get()), f.caching.Get()
	includes := rules(f.paths.Get())
	if len(includes) == 0 && len(s.Includes) > 0 {
		includes = []string{everything}
	}
	s.Includes, s.Excludes = includes, rules(f.skip.Get())
	if preview {
		now.Preview = s
	} else {
		now.Branch, now.Production = strings.TrimSpace(f.branch.Get()), s
	}
	return now
}

func (f *buildForm) edited() bool {
	was, now, preview := f.was.Get(), f.filled(), f.preview.Get()
	return now.Branch != was.Branch || len(now.of(preview).since(was.of(preview))) > 0
}

func (f *buildForm) dialog(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	list := func(label string, text *core.Signal[string], placeholder, id string) core.Node {
		field := kit.TextField(label, text, ui.Input{Multiline: true, Placeholder: placeholder, TestID: id, Style: mono.Merge(core.Style{MinHeight: core.Pt(56), MaxHeight: core.Pt(140)}), Invalid: func() bool { return misplaced(text.Get()) }})
		field.Rule = locales.StarRule(cx)
		return field
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		preview := f.preview.Get()
		var fields []core.Node
		if !preview {
			fields = append(fields, kit.TextField(locales.ProductionBranch(cx), f.branch, ui.Input{Placeholder: "main", TestID: "build-branch", Style: mono}))
		}
		fields = append(fields,
			kit.TextField(locales.BuildCommand(cx), f.build, ui.Input{Placeholder: "npm run build", TestID: "build-command", Style: mono}),
			kit.TextField(locales.DeployCommand(cx), f.deploy, ui.Input{Placeholder: "npx wrangler deploy", TestID: "build-deploy", Style: mono}),
			kit.TextField(locales.RootDirectory(cx), f.root, ui.Input{Placeholder: "/", TestID: "build-root", Style: mono}),
			list(locales.PathIncludes(cx), f.paths, everything, "build-paths"), list(locales.PathExcludes(cx), f.skip, "docs/*", "build-skip"),
			core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.BuildCache(cx), Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1)})},
				ui.Switch{Label: locales.BuildCache(cx), Checked: f.caching.Get, OnChange: f.caching.Set, TestID: "build-cache"}))
		if preview {
			fields = append(fields, core.Text{Content: locales.NewPreviewsOnly(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		return kit.Form{Open: f.open, Title: f.title(cx, preview, false), TestID: "build-form", Fields: []core.Node{scrolled(fields...)}, Reload: f.scriptPage.build.config.Refetch, Unsaved: f.edited,
			Valid: func() bool {
				return f.edited() && f.filled().Branch != "" && !misplaced(f.paths.Get()) && !misplaced(f.skip.Get())
			},
			Submit: func() func(ctx context.Context) error {
				was, now, explain := f.was.GetUntracked(), core.Untracked(cx, f.filled), f.buildError()
				return func(ctx context.Context) error {
					return explain(f.client.SetBuildConfig(ctx, f.AccountID, f.scriptPage.name, was, now))
				}
			},
			Done: f.saved}
	})
}

func (f *buildForm) editVariable(preview bool, v BuildVariable) {
	f.preview.Set(preview)
	f.old.Set(v)
	f.name.Set(v.Name)
	f.value.Set(kit.Lines(v.Value))
	f.secret.Set(v.Secret)
	f.naming.Set(true)
}

// variableName is what a shell takes for a variable's name.
var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (f *buildForm) variableDialog(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	filled := func() BuildVariable {
		old := f.old.Get()
		return BuildVariable{Name: strings.TrimSpace(f.name.Get()), Value: kit.Breaks(old.Value, f.value.Get()), Secret: f.secret.Get()}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old, preview := f.old.Get(), f.preview.Get()
		title, fields := locales.EditNamed(cx, old.Name), []core.Node{}
		if old.Name == "" {
			title = locales.AddBuildVariable(cx)
			name := kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, Placeholder: "NODE_ENV", TestID: "variable-name", Style: mono, Invalid: func() bool { v := filled(); return v.Name != "" && !variableName.MatchString(v.Name) }})
			name.Rule = locales.VariableNameRule(cx)
			fields = append(fields, name)
		}
		fields = append(fields,
			// A pasted key keeps its line breaks, which a masked field would lose.
			kit.TextField(locales.Value(cx), f.value, ui.Input{Multiline: true, TestID: "variable-value", Style: mono.Merge(core.Style{MaxHeight: core.Pt(200)})}),
			core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.TypeSecret(cx), Style: ui.TypeBody},
				ui.Switch{Label: locales.TypeSecret(cx), Checked: f.secret.Get, OnChange: f.secret.Set, TestID: "variable-secret"}),
			core.Text{ContentFunc: func() string {
				if preview {
					return kit.Sentences(locales.BuildTimeOnly(cx), locales.NewPreviewsOnly(cx))
				}
				return locales.BuildTimeOnly(cx)
			}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
		form := kit.Form{Open: f.naming, Title: title, TestID: "variable-form", Fields: fields, Reload: f.scriptPage.build.config.Refetch,
			Valid: func() bool {
				v := filled()
				// A secret's value is not known, so any that is typed is a new one.
				return variableName.MatchString(v.Name) && v != old && (v.Value != "" || !v.Secret && !old.Secret)
			},
			Submit: func() func(ctx context.Context) error {
				v, explain, exists := core.Untracked(cx, filled), f.buildError(), errors.New(locales.SecretExists(f.cx, strings.TrimSpace(f.name.GetUntracked())))
				save := f.client.SetBuildVariable
				if old.Name == "" {
					save = f.client.AddBuildVariable
				}
				return func(ctx context.Context) error {
					err := save(ctx, f.AccountID, f.scriptPage.name, preview, v)
					if errors.Is(err, ErrVariableExists) {
						return exists
					}
					return explain(err)
				}
			},
			Done: f.saved}
		if old.Name != "" {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "variable-delete", OnPress: func() { f.removeVariable(preview, old.Name) }}
		}
		return form
	})
}

func (f *buildForm) removeVariable(preview bool, name string) {
	f.naming.Set(false)
	explain := f.buildError()
	f.confirm.Ask(locales.DeleteTitle(f.cx, name), locales.DeleteBuildVariableText(f.cx), kit.DeleteLabel(f.cx),
		func(ctx context.Context) error {
			return explain(f.client.DeleteBuildVariable(ctx, f.AccountID, f.scriptPage.name, preview, name))
		}, f.saved)
}
