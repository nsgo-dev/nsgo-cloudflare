package pages

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// domainText is the word for a domain's status.
func domainText(cx *core.Scope, status string) string {
	switch status {
	case "active":
		return locales.DomainActive(cx)
	case "pending":
		return locales.DomainPending(cx)
	case "initializing":
		return locales.DomainInitializing(cx)
	case "deactivated":
		return locales.DomainDeactivated(cx)
	case "blocked":
		return locales.DomainBlocked(cx)
	case "error":
		return locales.DomainError(cx)
	default:
		return status
	}
}

func domainBadge(cx *core.Scope, status func() string) core.Node {
	return ui.Badge{TextFunc: func() string { return domainText(cx, status()) }, VariantFunc: func() ui.BadgeVariant {
		switch status() {
		case "active":
			return ui.BadgeSuccess
		case "pending", "initializing":
			return ui.BadgeWarn
		case "blocked", "error":
			return ui.BadgeDanger
		}
		return ui.BadgeNeutral
	}}
}

func (p *projectPage) domainsTab(cx *core.Scope, get func() Project) core.Node {
	name, adding := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	add := func() core.Node {
		return ui.Button{Text: locales.AddDomain(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, TestID: "add-domain", OnPress: func() {
			name.Set("")
			adding.Set(true)
		}}
	}
	query := core.NewSignal(cx, "")
	host := func() string { return input.Host(name.Get()) }
	form := kit.Form{Open: adding, Title: locales.AddDomain(cx), Action: locales.AddDomain(cx), TestID: "domain-form",
		Reload: p.domainsChanged,
		Fields: []core.Node{kit.TextField(locales.DomainName(cx), name, ui.Input{Placeholder: "www.example.com", KeyboardType: core.KeyboardURL, AutoFocus: true, TestID: "domain-name"})},
		Valid:  func() bool { return strings.Contains(host(), ".") },
		Submit: func() func(ctx context.Context) error {
			host := core.Untracked(cx, host)
			return func(ctx context.Context) error {
				_, err := p.client.AddDomain(ctx, p.AccountID, p.name, host)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.DomainAdded(p.cx))
			p.domainsChanged()
			// What is left to do, the DNS record, stands in the domain's dialog.
			p.shown.Set(core.Untracked(cx, host))
			p.showing.Set(true)
		}}
	table := kit.Async[[]Domain]{Resource: p.domains, IsEmpty: func(l []Domain) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Globe, Title: locales.NoDomains(cx), Action: add(), TestID: "no-domains"},
		Then: func(cx *core.Scope, list func() []Domain) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, ""), core.Spacer(), add()),
				kit.Table[Domain]{TestID: "domain", Label: locales.Domains(cx), Key: func(d Domain) string { return d.Name },
					Rows: func() []Domain {
						return slices.DeleteFunc(slices.Clone(list()), func(d Domain) bool { return !kit.Matches(query.Get(), d.Name) })
					},
					OnOpen: func(d Domain) {
						p.shown.Set(d.Name)
						p.showing.Set(true)
					},
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoDomainMatch(cx)},
					Columns: []kit.Column[Domain]{
						{Title: locales.Name(cx), Flex: 3, Text: func(d Domain) string { return d.Name }},
						{Title: locales.Created(cx), Width: 96, Wide: true, Text: func(d Domain) string { return kit.Ago(cx, d.Created) }},
						{Title: locales.Status(cx), Width: 104, Trailing: true, Text: func(d Domain) string { return domainText(cx, d.Status) }, Cell: func(cx *core.Scope, row func() Domain) core.Node {
							return domainBadge(cx, func() string { return row().Status })
						}},
					}})
		}}
	return core.VStack(ui.FillRest, table, form, core.Dynamic(func(cx *core.Scope) core.Node { return p.domainInfo(cx, p.shown.Get(), get) }))
}

// domainsChanged loads what an added or removed domain changes.
func (p *projectPage) domainsChanged() {
	p.domains.Refetch()
	p.project.Refetch()
	p.projects.Refetch()
}

// domainInfo is the dialog of the domain name: how it stands, and the DNS records it needs.
func (p *projectPage) domainInfo(cx *core.Scope, name string, project func() Project) core.Node {
	task := kit.NewTask(cx)
	get := core.NewMemo(cx, func() Domain {
		list, _ := p.domains.Get()
		for _, d := range list {
			if d.Name == name {
				return d
			}
		}
		return Domain{Name: name}
	}).Get
	record := func(label string, text func() string) core.Node {
		return core.Show{When: func() bool { return text() != "" }, Then: func(cx *core.Scope) core.Node {
			return detail(label, detailHash(text), kit.CopyButton(cx, label, text))
		}}
	}
	active := func() bool { return get().Status == "active" }
	return kit.Info{Open: p.showing, Title: name, TestID: "domain-info",
		Danger: ui.Button{Text: locales.RemoveDomain(cx), Variant: ui.ButtonDanger, TestID: "domain-delete", OnPress: func() {
			p.showing.Set(false)
			p.confirm.Ask(locales.RemoveDomainTitle(p.cx), locales.RemoveDomainText(p.cx, name), locales.RemoveDomain(p.cx),
				func(ctx context.Context) error { return p.client.DeleteDomain(ctx, p.AccountID, p.name, name) },
				func() {
					kit.Notify(p.cx, locales.DomainRemoved(p.cx))
					p.domainsChanged()
				})
		}},
		Children: []core.Node{ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Status(cx), Control: core.Show{When: func() bool { return get().Status != "" }, Then: func(cx *core.Scope) core.Node {
				return domainBadge(cx, func() string { return get().Status })
			}}},
			core.Show{When: func() bool { return get().Problem != "" }, Then: func(cx *core.Scope) core.Node {
				return detail(locales.Problem(cx), detailText(func() string { return get().Problem }))
			}},
			record(locales.Cname(cx), func() string { return project().Subdomain }),
			record(locales.TxtName(cx), func() string { return get().TXTName }),
			record(locales.TxtValue(cx), func() string { return get().TXTValue }),
		}},
			core.Show{When: func() bool { return get().Status != "" && !active() }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.CheckAgain(cx), Icon: lucide.RotateCcw, Variant: ui.ButtonSecondary, Busy: task.Busy, TestID: "domain-retry", OnPress: func() {
					var changed Domain
					task.RunQuiet(func(ctx context.Context) (err error) {
						changed, err = p.client.RetryDomain(ctx, p.AccountID, p.name, name)
						return err
					}, func() {
						list, _ := now(p.cx, p.domains)
						list = slices.Clone(list)
						for i := range list {
							if list[i].Name == name {
								list[i] = changed
							}
						}
						kit.Settle(p.cx, p.domains, list)
					})
				}}
			}},
			core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return kit.Explain(cx, task.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
			}},
		}}
}

// variableForm is the state of the dialog that adds or changes a variable, and of the environment its tab shows.
type variableForm struct {
	env  *core.Signal[Environment]
	open *core.Signal[bool]
	// editing is what the dialog changes, without a name for a new one.
	editing     *core.Signal[Variable]
	name, value *core.Signal[string]
	secret      *core.Signal[bool]
}

func newVariableForm(cx *core.Scope) variableForm {
	f := variableForm{env: core.NewSignal(cx, Production), open: core.NewSignal(cx, false), editing: core.NewSignal(cx, Variable{}), name: core.NewSignal(cx, ""),
		value: core.NewSignal(cx, ""), secret: core.NewSignal(cx, false)}
	cx.Effect(func() {
		// A secret that was typed does not outlive the dialog.
		if !f.open.Get() {
			f.value.Set("")
		}
	})
	return f
}

func (f variableForm) edit(v Variable) {
	f.editing.Set(v)
	f.name.Set(v.Name)
	f.value.Set(v.Value)
	f.secret.Set(v.Secret)
	f.open.Set(true)
}

func (p *projectPage) variablesTab(cx *core.Scope, get func() Project) core.Node {
	f := p.variable
	config := func() Config { return get().Configs[f.env.Get()] }
	add := func() core.Node {
		return ui.Button{TextFunc: func() string {
			if config().FromFile {
				return locales.AddSecret(cx)
			}
			return locales.AddVariable(cx)
		}, Icon: lucide.Plus, Variant: ui.ButtonSecondary, TestID: "add-variable", OnPress: func() { f.edit(Variable{Secret: core.Untracked(cx, config).FromFile}) }}
	}
	shown := func(v Variable) string {
		if v.Secret {
			return locales.Encrypted(cx)
		}
		return strings.ReplaceAll(v.Value, "\n", " ")
	}
	table := kit.Table[Variable]{TestID: "variable", Label: locales.Variables(cx), Rows: func() []Variable { return config().Variables }, Key: func(v Variable) string { return v.Name },
		OnOpen: f.edit, Empty: kit.Blank{Icon: lucide.Variable, Title: locales.NoVariables(cx), TestID: "no-variables"},
		Columns: []kit.Column[Variable]{
			{Title: locales.VariableName(cx), Flex: 2, Text: func(v Variable) string { return v.Name }},
			{Title: locales.Value(cx), Flex: 3, Text: shown, Cell: func(cx *core.Scope, row func() Variable) core.Node {
				return core.HStack(core.Style{Gap: 6, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
					core.Show{When: func() bool { return row().Secret }, Then: func(*core.Scope) core.Node {
						return core.Icon{SVGFunc: lucide.Lock, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: ui.ColorFaint}}
					}},
					core.Text{ContentFunc: func() string { return shown(row()) }, MaxLines: 1, Style: core.Style{FontSize: 12, LineHeight: 16, Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}})
			}},
		}}
	return core.VStack(ui.FillRest,
		kit.Bar(ui.Tabs[Environment]{Label: locales.Environment(cx), Value: f.env.Get, OnChange: f.env.Set, TestID: "variable-environment",
			Options: []ui.Option[Environment]{{Value: Production, Label: locales.Production(cx)}, {Value: Preview, Label: locales.Preview(cx)}}}, core.Spacer(), add()),
		table, p.variableDialog(cx, config))
}

func (p *projectPage) variableDialog(cx *core.Scope, config func() Config) core.Node {
	f := p.variable
	// A memo, so that loading the project again leaves an open dialog and its focus alone.
	file := core.NewMemo(cx, func() bool { return config().FromFile })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		v, fromFile := f.editing.Get(), file.Get()
		if fromFile && v.Name != "" && !v.Secret {
			return kit.Info{Open: f.open, Title: v.Name, Text: locales.FromFile(cx), TestID: "variable-info", Children: []core.Node{ui.FormSection{Children: []core.Node{
				detail(locales.Value(cx), detailCode(func() string { return v.Value }), kit.CopyButton(cx, locales.Value(cx), func() string { return v.Value })),
			}}}}
		}
		title, label := v.Name, locales.Value(cx)
		if v.Secret && v.Name != "" {
			label = locales.NewValue(cx)
		}
		var fields []core.Node
		if v.Name == "" {
			title = locales.AddVariable(cx)
			if fromFile {
				title = locales.AddSecret(cx)
			}
			fields = append(fields, kit.TextField(locales.VariableName(cx), f.name, ui.Input{AutoFocus: true, TestID: "variable-name"}))
		}
		// Several lines, so that a pasted key keeps its line breaks.
		fields = append(fields, kit.TextField(label, f.value, ui.Input{Multiline: true, TestID: "variable-value", Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MaxHeight: core.Pt(200)}}))
		if !v.Secret {
			fields = append(fields, core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.Encrypt(cx), Style: ui.TypeBody},
				ui.Switch{Label: locales.Encrypt(cx), Checked: f.secret.Get, OnChange: f.secret.Set, TestID: "variable-secret"}))
		}
		form := kit.Form{Open: f.open, Title: title, TestID: "variable-form", Fields: fields,
			Reload: p.project.Refetch,
			Valid:  func() bool { return strings.TrimSpace(f.name.Get()) != "" && (f.value.Get() != "" || !f.secret.Get()) },
			Submit: p.submitVariable,
			Done: func() {
				kit.Notify(p.cx, locales.VariableSaved(p.cx))
				p.project.Refetch()
			}}
		if v.Name != "" {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "variable-delete", OnPress: func() { p.deleteVariable(v) }}
		}
		return form
	})
}

func (p *projectPage) submitVariable() func(ctx context.Context) error {
	f := p.variable
	env, old := f.env.GetUntracked(), f.editing.GetUntracked()
	adding := old.Name == ""
	v := Variable{Name: strings.TrimSpace(f.name.GetUntracked()), Value: kit.Breaks(old.Value, f.value.GetUntracked()), Secret: f.secret.GetUntracked()}
	exists := errors.New(locales.VariableExists(p.cx, v.Name))
	return func(ctx context.Context) error {
		if !adding {
			return p.client.SetVariable(ctx, p.AccountID, p.name, env, v)
		}
		err := p.client.AddVariable(ctx, p.AccountID, p.name, env, v)
		if errors.Is(err, ErrVariableExists) {
			return exists
		}
		return err
	}
}

func (p *projectPage) deleteVariable(v Variable) {
	env := p.variable.env.GetUntracked()
	p.variable.open.Set(false)
	text := locales.DeleteVariableText(p.cx)
	if v.Secret {
		text = locales.DeleteSecretText(p.cx)
	}
	p.confirm.Ask(locales.DeleteVariableTitle(p.cx, v.Name), text, kit.DeleteLabel(p.cx),
		func(ctx context.Context) error {
			return p.client.DeleteVariable(ctx, p.AccountID, p.name, env, v.Name)
		},
		func() {
			kit.Notify(p.cx, locales.VariableDeleted(p.cx))
			p.project.Refetch()
		})
}

func (p *projectPage) settingsTab(cx *core.Scope, get func() Project) core.Node {
	open := core.NewSignal(cx, false)
	command, output, root := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	cache := core.NewSignal(cx, false)
	edit := func() {
		b := core.Untracked(cx, get).Build
		command.Set(b.Command)
		output.Set(b.Output)
		root.Set(b.Root)
		cache.Set(b.Cache)
		open.Set(true)
	}
	form := kit.Form{Open: open, Title: locales.EditBuild(cx), TestID: "build-form",
		Fields: []core.Node{
			kit.TextField(locales.Command(cx), command, ui.Input{TestID: "build-command", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			kit.TextField(locales.Output(cx), output, ui.Input{TestID: "build-output", Disabled: func() bool { return get().Configs[Production].FromFile }, Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			kit.TextField(locales.Root(cx), root, ui.Input{TestID: "build-root", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.Cache(cx), Style: ui.TypeBody},
				ui.Switch{Label: locales.Cache(cx), Checked: cache.Get, OnChange: cache.Set, TestID: "build-cache"}),
		},
		Submit: func() func(ctx context.Context) error {
			b := BuildSettings{Command: strings.TrimSpace(command.GetUntracked()), Output: strings.TrimSpace(output.GetUntracked()), Root: strings.TrimSpace(root.GetUntracked()), Cache: cache.GetUntracked()}
			return func(ctx context.Context) error { return p.client.SetBuild(ctx, p.AccountID, p.name, b) }
		},
		Done: func() {
			kit.Notify(p.cx, locales.BuildSaved(p.cx))
			p.project.Refetch()
		}}
	setting := func(title, id string, value func(BuildSettings) string) core.Node {
		return kit.Row(ui.FormRow{Title: title, TestID: id, OnPress: edit, Value: func() string {
			if v := value(get().Build); v != "" {
				return v
			}
			return locales.None(cx)
		}})
	}
	git := func() bool { return get().Source != nil }
	return core.Group{kit.Scroll(
		ui.FormSection{Title: locales.Project(cx), Children: []core.Node{
			detail(locales.Host(cx), detailText(func() string { return get().Subdomain }), kit.CopyButton(cx, locales.Host(cx), func() string { return get().Subdomain })),
			detail(locales.From(cx), detailText(func() string { return sourceText(cx, get()) })),
			core.Show{When: git, Then: func(cx *core.Scope) core.Node {
				return detail(locales.ProductionBranch(cx), detailText(func() string { return get().ProductionBranch }))
			}},
			detail(locales.Created(cx), detailText(func() string { return kit.Time(cx, get().Created) })),
		}},
		core.Show{When: git, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.Build(cx), Children: []core.Node{
				setting(locales.Command(cx), "command", func(b BuildSettings) string { return b.Command }),
				setting(locales.Output(cx), "output", func(b BuildSettings) string { return b.Output }),
				setting(locales.Root(cx), "root", func(b BuildSettings) string { return b.Root }),
				setting(locales.Cache(cx), "cache", func(b BuildSettings) string {
					if b.Cache {
						return locales.CacheOn(cx)
					}
					return locales.CacheOff(cx)
				}),
			}}
		}},
		ui.FormSection{Children: []core.Node{
			core.Show{When: git, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.ClearCache(cx), Variant: ui.FormRowAccent, TestID: "clear-cache", Disabled: p.task.Busy, OnPress: func() {
					p.task.Run(func(ctx context.Context) error { return p.client.PurgeBuildCache(ctx, p.AccountID, p.name) },
						func() { kit.Notify(p.cx, locales.CacheCleared(p.cx)) })
				}}
			}},
			ui.FormRow{Title: locales.DeleteProject(cx), Variant: ui.FormRowDanger, TestID: "delete-project", OnPress: func() {
				p.confirm.AskTyped(p.name, locales.DeleteProjectTitle(p.cx, p.name), locales.DeleteProjectText(p.cx, core.Untracked(cx, get).host()), kit.DeleteLabel(p.cx),
					func(ctx context.Context) error { return p.client.DeleteProject(ctx, p.AccountID, p.name) },
					func() {
						kit.Notify(p.cx, locales.ProjectDeleted(p.cx))
						p.projects.Refetch()
						p.nav.Pop(1)
					})
			}},
		}},
	), form}
}
