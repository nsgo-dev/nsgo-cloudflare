package pages

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// everything is the rule that includes all there is.
const everything = "*"

// gitForm is the dialogs of what a push to the project's repository starts, and of the branch that production is.
type gitForm struct {
	*projectPage
	get func() Project

	naming *core.Signal[bool]
	branch *core.Signal[string]

	open *core.Signal[bool]
	// was is what the dialog opened with.
	was                                  *core.Signal[GitSettings]
	production, comments                 *core.Signal[bool]
	previews                             *core.Signal[PreviewSetting]
	branches, noBranches, paths, noPaths *core.Signal[string]
}

func newGitForm(p *projectPage, cx *core.Scope, get func() Project) *gitForm {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	return &gitForm{projectPage: p, get: get, naming: core.NewSignal(cx, false), branch: text(), open: core.NewSignal(cx, false), was: core.NewSignalFunc(cx, GitSettings{}, nil), production: core.NewSignal(cx, false), comments: core.NewSignal(cx, false),
		previews: core.NewSignal(cx, AllPreviews), branches: text(), noBranches: text(), paths: text(), noPaths: text()}
}

// settings are those of the project's repository, none without one.
func (f *gitForm) settings() GitSettings {
	if s := f.get().Source; s != nil {
		return s.Git
	}
	return GitSettings{}
}

func (f *gitForm) edit() {
	was := core.Untracked(f.cx, f.settings)
	f.was.Set(was)
	f.production.Set(was.Production)
	f.comments.Set(was.Comments)
	f.previews.Set(was.Previews)
	for text, rules := range map[*core.Signal[string]][]string{f.branches: was.BranchIncludes, f.noBranches: was.BranchExcludes, f.paths: was.PathIncludes, f.noPaths: was.PathExcludes} {
		text.Set(strings.Join(rules, "\n"))
	}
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

// filled is what the fields say. A list of includes that was emptied, or is first asked for and left empty, includes everything, where Cloudflare would find nothing to deploy.
func (f *gitForm) filled() GitSettings {
	was := f.was.Get()
	custom := f.previews.Get() == SomePreviews && was.Previews != SomePreviews
	includes := func(text *core.Signal[string], was []string, asked bool) []string {
		list := rules(text.Get())
		if len(list) == 0 && (len(was) > 0 || asked) {
			return []string{everything}
		}
		return list
	}
	return GitSettings{Production: f.production.Get(), Comments: f.comments.Get(), Previews: f.previews.Get(), BranchIncludes: includes(f.branches, was.BranchIncludes, custom), BranchExcludes: rules(f.noBranches.Get()),
		PathIncludes: includes(f.paths, was.PathIncludes, false), PathExcludes: rules(f.noPaths.Get())}
}

func (g GitSettings) equal(o GitSettings) bool {
	return g.Production == o.Production && g.Comments == o.Comments && g.Previews == o.Previews && slices.Equal(g.BranchIncludes, o.BranchIncludes) && slices.Equal(g.BranchExcludes, o.BranchExcludes) &&
		slices.Equal(g.PathIncludes, o.PathIncludes) && slices.Equal(g.PathExcludes, o.PathExcludes)
}

func (f *gitForm) changed() bool { return !f.filled().equal(f.was.Get()) }

// misplaced reports whether a rule of text has a * where Cloudflare does not take it for one.
func misplaced(text string) bool {
	return slices.ContainsFunc(rules(text), func(rule string) bool {
		return len(rule) > 2 && strings.Contains(rule[1:len(rule)-1], everything)
	})
}

func (f *gitForm) valid() bool {
	custom := f.previews.Get() == SomePreviews
	return f.changed() && !misplaced(f.paths.Get()) && !misplaced(f.noPaths.Get()) && (!custom || !misplaced(f.branches.Get()) && !misplaced(f.noBranches.Get()))
}

// rulesText is what include and exclude leave, all being the word for no rule.
func rulesText(cx *core.Scope, all string, include, exclude []string) string {
	text := all
	if len(include) > 0 && !slices.Contains(include, everything) {
		text = strings.Join(include, ", ")
	}
	if len(exclude) > 0 {
		text = locales.Except(cx, text, strings.Join(exclude, ", "))
	}
	return text
}

func previewsText(cx *core.Scope, s PreviewSetting) string {
	switch s {
	case NoPreviews:
		return locales.SettingOff(cx)
	case SomePreviews:
		return locales.SomeBranches(cx)
	}
	return locales.AllBranches(cx)
}

func (f *gitForm) section(cx *core.Scope) core.Node {
	git := func() bool { return f.get().Source != nil }
	row := func(title, id string, value, detail func() string) core.Node {
		return kit.Row(ui.FormRow{Title: title, TestID: id, OnPress: f.edit, Value: value, DetailFunc: detail})
	}
	flag := func(on func() bool) func() string {
		return func() string { return onOff(cx, on()) }
	}
	return ui.FormSection{TitleFunc: func() string {
		if git() {
			return "Git"
		}
		return ""
	}, Children: []core.Node{
		kit.Row(ui.FormRow{Title: locales.ProductionBranch(cx), TestID: "production-branch", Value: func() string { return f.get().ProductionBranch }, OnPress: func() {
			f.branch.Set(core.Untracked(cx, f.get).ProductionBranch)
			f.naming.Set(true)
		}}),
		core.Show{When: git, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				row(locales.ProductionPushes(cx), "production-pushes", flag(func() bool { return f.settings().Production }), nil),
				// The rules stand under the title, since they can be long.
				row(locales.PreviewPushes(cx), "preview-pushes", func() string {
					if s := f.settings().Previews; s != SomePreviews {
						return previewsText(cx, s)
					}
					return ""
				}, func() string {
					if g := f.settings(); g.Previews == SomePreviews {
						return rulesText(cx, locales.AllBranches(cx), g.BranchIncludes, g.BranchExcludes)
					}
					return ""
				}),
				row(locales.WatchedPaths(cx), "watched-paths", nil, func() string {
					g := f.settings()
					return rulesText(cx, locales.AllPaths(cx), g.PathIncludes, g.PathExcludes)
				}),
				row(locales.PrComments(cx), "pr-comments", flag(func() bool { return f.settings().Comments }), nil),
			}
		}},
	}}
}

func onOff(cx *core.Scope, on bool) string {
	if on {
		return locales.SettingOn(cx)
	}
	return locales.SettingOff(cx)
}

// switched is a switch of a form behind its label.
func switched(label string, on *core.Signal[bool], id string) core.Node {
	return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1)})},
		ui.Switch{Label: label, Checked: on.Get, OnChange: on.Set, TestID: id})
}

func (f *gitForm) dialogs(cx *core.Scope) core.Node {
	list := func(label string, text *core.Signal[string], placeholder, id string) core.Node {
		field := kit.TextField(label, text, ui.Input{Multiline: true, Placeholder: placeholder, TestID: id, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(56), MaxHeight: core.Pt(140)},
			Invalid: func() bool { return misplaced(text.Get()) }})
		field.Rule = locales.StarRule(cx)
		return field
	}
	previews := make([]ui.Option[PreviewSetting], 0, 3)
	for _, s := range []PreviewSetting{AllPreviews, NoPreviews, SomePreviews} {
		previews = append(previews, ui.Option[PreviewSetting]{Value: s, Label: previewsText(cx, s), TestID: "previews-" + string(s)})
	}
	saved := func() {
		kit.Notify(f.cx, locales.VariableSaved(f.cx))
		f.project.Refetch()
		f.projects.Refetch()
	}
	return core.Group{
		kit.Form{Open: f.naming, Title: locales.ProductionBranch(cx), TestID: "branch-form", Reload: f.project.Refetch,
			Fields: []core.Node{kit.TextField(locales.Branch(cx), f.branch, ui.Input{Placeholder: "main", AutoFocus: true, TestID: "branch-name", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}})},
			Valid:  func() bool { b := strings.TrimSpace(f.branch.Get()); return b != "" && b != f.get().ProductionBranch },
			Submit: func() func(ctx context.Context) error {
				branch := strings.TrimSpace(f.branch.GetUntracked())
				return func(ctx context.Context) error {
					return f.client.SetProductionBranch(ctx, f.AccountID, f.name, branch)
				}
			}, Done: saved},
		kit.Form{Open: f.open, Title: locales.EditGit(cx), TestID: "git-form", Reload: f.project.Refetch, Unsaved: f.changed, Valid: f.valid,
			Fields: []core.Node{scrolled(cx,
				switched(locales.ProductionPushes(cx), f.production, "git-production"),
				kit.Field{Label: locales.PreviewPushes(cx), Control: ui.Select[PreviewSetting]{Label: locales.PreviewPushes(cx), Options: previews, Value: f.previews.Get, OnChange: f.previews.Set, TestID: "git-previews", Style: core.Style{Width: core.Pct(100)}}},
				core.Show{When: func() bool { return f.previews.Get() == SomePreviews }, Then: func(cx *core.Scope) core.Node {
					return core.VStack(core.Style{Gap: 14}, list(locales.BranchIncludes(cx), f.branches, everything, "git-branches"), list(locales.BranchExcludes(cx), f.noBranches, "dependabot/*", "git-no-branches"))
				}},
				list(locales.PathIncludes(cx), f.paths, everything, "git-paths"), list(locales.PathExcludes(cx), f.noPaths, "docs/*", "git-no-paths"),
				switched(locales.PrComments(cx), f.comments, "git-comments"))},
			Submit: func() func(ctx context.Context) error {
				g := core.Untracked(cx, f.filled)
				return func(ctx context.Context) error { return f.client.SetGit(ctx, f.AccountID, f.name, g) }
			}, Done: saved},
	}
}

// scrolled is the fields of a form too long for a phone.
func scrolled(cx *core.Scope, children ...core.Node) core.Node {
	return core.Scroll{StyleFunc: func() core.Style {
		return core.Style{MaxHeight: core.Pt(max(160, cx.Env().Window().Height-180)), FlexShrink: core.Shrink(1)}
	}, Children: []core.Node{core.VStack(core.Style{Gap: 14}, children...)}}
}
