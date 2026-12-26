package email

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
)

// matchText is the mail a rule is for, in a line.
func matchText(cx *core.Scope, r Rule, catchAll bool) string {
	if catchAll {
		return locales.EverythingElse(cx)
	}
	var parts []string
	for _, m := range r.Matchers {
		switch {
		case m.Type == MatchLiteral && m.Field == "to":
			parts = append(parts, m.Value)
		case m.Type == MatchAll:
			parts = append(parts, locales.Everything(cx))
		default:
			parts = append(parts, strings.Join(slices.DeleteFunc([]string{m.Type, m.Field, m.Value}, func(s string) bool { return s == "" }), " "))
		}
	}
	return strings.Join(parts, ", ")
}

// actionText is what a rule does, in a line.
func actionText(cx *core.Scope, r Rule) string {
	var parts []string
	for _, a := range r.Actions {
		target := strings.Join(a.Value, ", ")
		switch {
		case a.Type == Drop && target == "":
			parts = append(parts, locales.Drop(cx))
		case a.Type == Forward && target != "":
			parts = append(parts, target)
		case a.Type == Worker && target != "":
			parts = append(parts, locales.ToWorker(cx, target))
		default:
			parts = append(parts, strings.TrimSpace(a.Type+" "+target))
		}
	}
	return strings.Join(parts, ", ")
}

func (p *page) rulesView(cx *core.Scope) core.Node {
	return kit.Async[Rules]{Resource: p.rules, Then: func(cx *core.Scope, get func() Rules) core.Node {
		last := func(r Rule) bool { return r.ID == get().CatchAll.ID }
		shown := func() []Rule {
			q, all := p.query.Get(), get()
			m := kit.NewMatcher(q)
			if m.Empty() {
				return append(slices.Clone(all.List), all.CatchAll)
			}
			var out []Rule
			for _, r := range all.List {
				if m.Match(matchText(cx, r, false), actionText(cx, r), r.Name) {
					out = append(out, r)
				}
			}
			if m.Match(matchText(cx, all.CatchAll, true), actionText(cx, all.CatchAll), all.CatchAll.Name) {
				out = append(out, all.CatchAll)
			}
			return out
		}
		// A rule that is off is written like one that is not there.
		text := func(style core.Style, row func() Rule, write func(Rule) string) core.Node {
			return core.Text{ContentFunc: func() string { return write(row()) }, MaxLines: 1, StyleFunc: func() core.Style {
				if !row().Enabled {
					return style.Merge(core.Style{Color: ui.ColorFaint})
				}
				return style
			}}
		}
		muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
		return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterRules(cx))),
			kit.Table[Rule]{TestID: "rule", Label: locales.Rules(cx), Rows: shown, Key: func(r Rule) string { return r.ID },
				OnOpen: func(r Rule) { p.edit(r, core.Untracked(cx, func() bool { return last(r) })) },
				Acts: func(r Rule) []kit.Act {
					if p.saving.Busy() || r.Source == SourceWrangler {
						return nil
					}
					catchAll := last(r)
					return []kit.Act{kit.Switching(cx, r.Enabled, func(on bool) { p.enable(r, catchAll, on) })}
				},
				Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
				Columns: []kit.Column[Rule]{
					{Title: locales.Address(cx), Flex: 3, Text: func(r Rule) string { return matchText(cx, r, last(r)) }, Cell: func(_ *core.Scope, row func() Rule) core.Node {
						return text(ui.TypeLabel, row, func(r Rule) string { return matchText(cx, r, last(r)) })
					}},
					{Title: locales.Action(cx), Flex: 3, Text: func(r Rule) string { return actionText(cx, r) }, Cell: func(_ *core.Scope, row func() Rule) core.Node {
						return text(muted, row, func(r Rule) string { return actionText(cx, r) })
					}},
					{Title: locales.Name(cx), Flex: 2, Wide: true, Text: func(r Rule) string { return r.Name }},
					{Title: locales.Enabled(cx), Width: 58, Trailing: true, Text: func(r Rule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, matchText(cx, row(), last(row()))) }, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "rule-enabled",
							// A deployment of its Worker would undo it.
							Disabled: func() bool { return p.saving.Busy() || row().Source == SourceWrangler },
							OnChange: func(on bool) {
								r, catchAll := core.Untracked(cx, row), core.Untracked(cx, func() bool { return last(row()) })
								p.enable(r, catchAll, on)
							}}
					}},
				}})
	}}
}

// enable turns a rule on or off.
func (p *page) enable(r Rule, catchAll, on bool) {
	var saved Rule
	p.saving.Run(func(ctx context.Context) (err error) {
		change := func(now *Rule) error { now.Enabled = on; return nil }
		if catchAll {
			saved, err = p.client.UpdateCatchAll(ctx, p.ZoneID, change)
		} else {
			saved, err = p.client.UpdateRule(ctx, p.ZoneID, r.ID, change)
		}
		return err
	}, func() { p.saved(saved, catchAll) })
}

// saved shows what became of a rule, then loads them all again, for one load may have been on its way with the rule as it was.
func (p *page) saved(r Rule, catchAll bool) {
	var all Rules
	var ok bool
	p.cx.Untrack(func() { all, ok = p.rules.Get() })
	if ok {
		if catchAll {
			all.CatchAll = r
		} else {
			all.List = slices.Clone(all.List)
			for i := range all.List {
				if all.List[i].ID == r.ID {
					all.List[i] = r
				}
			}
		}
		p.rules.Mutate(all)
	}
	p.rules.Refetch()
}

// ruleForm is the dialog that adds a rule, or edits old when it has an ID.
type ruleForm struct {
	open                                  *core.Signal[bool]
	old                                   *core.Signal[editing]
	address, kind, target, script, called *core.Signal[string]
}

// editing is a rule in the dialog.
type editing struct {
	Rule
	catchAll bool
}

func newRuleForm(cx *core.Scope) ruleForm {
	return ruleForm{open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, editing{}, nil), address: core.NewSignal(cx, ""), kind: core.NewSignal(cx, Forward), target: core.NewSignal(cx, ""), script: core.NewSignal(cx, ""), called: core.NewSignal(cx, "")}
}

// edit opens the dialog on r, a new rule when it has no ID.
func (p *page) edit(r Rule, catchAll bool) {
	f := &p.rule
	address, kind, target, _ := r.Simple()
	f.address.Set(address)
	f.called.Set(r.Name)
	f.target.Set("")
	f.script.Set("")
	f.kind.Set(kind)
	switch kind {
	case Forward:
		f.target.Set(target)
	case Worker:
		f.script.Set(target)
	}
	f.old.Set(editing{r, catchAll})
	// An address may have been verified since the list was read.
	if p.want(wantAddresses) {
		p.addresses.Refetch()
	}
	if kind == Worker {
		p.want(wantScripts)
	}
	f.open.Set(true)
}

// fullAddress is what the dialog's address stands for: a name alone is one at domain.
func fullAddress(text, domain string) string {
	text = strings.TrimSpace(input.Narrow(text))
	if text != "" && !strings.Contains(text, "@") {
		return text + "@" + domain
	}
	return text
}

// ofDomain reports whether address is one at domain or a subdomain of it.
func ofDomain(address, domain string) bool {
	name, host, ok := strings.Cut(address, "@")
	host, domain = strings.ToLower(host), strings.ToLower(domain)
	return ok && name != "" && !strings.ContainsAny(address, " \t") && (host == domain || strings.HasSuffix(host, "."+domain) && len(host) > len(domain)+1)
}

func (p *page) ruleDialog(cx *core.Scope) core.Node {
	f, old := &p.rule, p.rule.old.Get()
	oldAddress, oldKind, oldTarget, simple := old.Simple()
	if old.ID != "" && (!simple || old.Source == SourceWrangler || !old.catchAll && oldAddress == "") {
		return p.ruleInfo(cx, old)
	}
	address := func() string { return fullAddress(f.address.Get(), p.domain()) }
	taken := func() bool {
		a := address()
		all, _ := p.rules.Get()
		return !strings.EqualFold(a, oldAddress) && slices.ContainsFunc(all.List, func(r Rule) bool {
			other, _, _, ok := r.Simple()
			return ok && r.ID != old.ID && strings.EqualFold(other, a)
		})
	}
	// problem is why the address cannot be used, once there is something to say.
	problem := func() string {
		switch a := address(); {
		case a == "":
			return ""
		case strings.Contains(f.address.Get(), "@") && !ofDomain(a, p.domain()) && a != oldAddress:
			return locales.WrongDomain(cx, p.domain())
		case taken():
			return locales.Taken(cx)
		}
		return ""
	}
	target := func() string {
		switch f.kind.Get() {
		case Forward:
			return strings.TrimSpace(f.target.Get())
		case Worker:
			return strings.TrimSpace(f.script.Get())
		}
		return ""
	}
	title := locales.AddRule(cx)
	var fields []core.Node
	switch {
	case old.catchAll:
		title = locales.CatchAll(cx)
	case old.ID != "":
		title = locales.EditRule(cx)
	}
	if !old.catchAll {
		example := "hello"
		if d := core.Untracked(cx, p.domain); d != "" {
			example += "@" + d
		}
		fields = append(fields, core.VStack(core.Style{Gap: 6},
			kit.TextField(locales.Address(cx), f.address, ui.Input{Placeholder: example, AutoFocus: old.ID == "", KeyboardType: core.KeyboardEmail, MaxLength: MaxAddress, Invalid: func() bool { return problem() != "" }, TestID: "rule-address"}),
			core.Show{When: func() bool { return problem() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: problem, Role: core.RoleAlert, TestID: "rule-problem", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
			}}))
	}
	fields = append(fields,
		kit.Field{Label: locales.Action(cx), Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Value: f.kind.Get, Label: locales.Action(cx), TestID: "rule-action",
			OnChange: func(kind string) {
				if kind == Worker {
					p.want(wantScripts)
				}
				f.kind.Set(kind)
			},
			Options: []ui.Option[string]{{Value: Forward, Label: locales.ActionForward(cx), TestID: "action-forward"}, {Value: Worker, Label: locales.ActionWorker(cx), TestID: "action-worker"}, {Value: Drop, Label: locales.Drop(cx), TestID: "action-drop"}}}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.kind.Get() {
			case Forward:
				return p.destinationField(cx)
			case Worker:
				return p.scriptField(cx)
			}
			return core.Group{}
		}))
	if !old.catchAll {
		fields = append(fields, kit.TextField(locales.Name(cx), f.called, ui.Input{MaxLength: 256, TestID: "rule-name"}))
	}
	var saved Rule
	form := kit.Form{Open: f.open, Title: title, Fields: fields, TestID: "rule-form",
		Reload: p.rules.Refetch,
		Valid: func() bool {
			a := address()
			return (old.catchAll || a != "" && problem() == "" && (a == oldAddress || ofDomain(a, p.domain()) && len(a) <= MaxAddress)) && (f.kind.Get() == Drop || target() != "")
		},
		Submit: func() func(ctx context.Context) error {
			var newAddress, kind, to, name string
			p.cx.Untrack(func() {
				newAddress, kind, to, name = address(), f.kind.Get(), target(), strings.TrimSpace(f.called.Get())
			})
			changed := locales.Changed(p.cx)
			return func(ctx context.Context) (err error) {
				if old.ID == "" {
					_, err = p.client.CreateRule(ctx, p.ZoneID, Rule{Name: name, Enabled: true, Matchers: To(newAddress), Actions: Do(kind, to)})
					return err
				}
				// What the dialog changed goes into the rule as it is now, unless that was changed elsewhere too.
				change := func(now *Rule) error {
					nowAddress, nowKind, nowTarget, ok := now.Simple()
					if !ok || now.Source == SourceWrangler {
						return errors.New(changed)
					}
					if newAddress != oldAddress && newAddress != nowAddress {
						if nowAddress != oldAddress {
							return errors.New(changed)
						}
						now.Matchers = To(newAddress)
					}
					if (kind != oldKind || to != oldTarget) && (kind != nowKind || to != nowTarget) {
						if nowKind != oldKind || nowTarget != oldTarget {
							return errors.New(changed)
						}
						now.Actions = Do(kind, to)
					}
					if name != strings.TrimSpace(old.Name) && name != now.Name {
						if now.Name != old.Name {
							return errors.New(changed)
						}
						now.Name = name
					}
					return nil
				}
				if old.catchAll {
					saved, err = p.client.UpdateCatchAll(ctx, p.ZoneID, change)
				} else {
					saved, err = p.client.UpdateRule(ctx, p.ZoneID, old.ID, change)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.Saved(p.cx))
			if old.ID == "" {
				p.rules.Refetch()
				return
			}
			p.saved(saved, old.catchAll)
		}}
	if old.ID != "" && !old.catchAll {
		form.Danger = p.deleteRule(cx, old.Rule)
	}
	return form
}

// pick is a Select of what a list on its way holds, and a field to type in while that cannot be read.
func pick[T any](cx *core.Scope, id, label, placeholder, none string, value *core.Signal[string], list *core.Resource[[]T], name func(T) (string, bool)) core.Node {
	return core.Show{When: func() bool { return list.State() == core.ResourceErrored },
		Then: func(*core.Scope) core.Node { return kit.TextField(label, value, ui.Input{TestID: id}) },
		Else: func(cx *core.Scope) core.Node {
			options := func() []ui.Option[string] {
				var found []ui.Option[string]
				all, _ := list.Get()
				now := value.Get()
				seen := now == ""
				for _, one := range all {
					if n, ok := name(one); ok || n == now {
						found = append(found, ui.Option[string]{Value: n, Label: n})
						seen = seen || n == now
					}
				}
				if !seen {
					// What the rule has now stays a choice even when Cloudflare no longer lists it.
					found = append(found, ui.Option[string]{Value: now, Label: now})
				}
				return found
			}
			return kit.Field{Label: label, Control: ui.Select[string]{OptionsFunc: options, Value: value.Get, OnChange: value.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: id,
				Disabled: func() bool { return len(options()) == 0 },
				PlaceholderFunc: func() string {
					if _, ok := list.Get(); !ok {
						return "…"
					}
					if len(options()) == 0 {
						return none
					}
					return placeholder
				}}}
		}}
}

func (p *page) destinationField(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 6, AlignItems: core.AlignStretch},
		pick(cx, "rule-destination", locales.Destination(cx), locales.PickDestination(cx), locales.NoDestination(cx), p.rule.target, p.addresses, func(a Address) (string, bool) { return a.Email, !a.Verified.IsZero() }),
		core.Show{When: func() bool {
			all, ok := p.addresses.Get()
			return ok && !slices.ContainsFunc(all, func(a Address) bool { return !a.Verified.IsZero() })
		}, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{}, ui.Button{Text: locales.AddDestination(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "rule-add-destination", OnPress: func() {
				p.rule.open.Set(false)
				p.show(tabDestinations)
				p.address.ask()
			}})
		}})
}

func (p *page) scriptField(cx *core.Scope) core.Node {
	return pick(cx, "rule-worker", locales.Worker(cx), locales.PickWorker(cx), locales.NoWorker(cx), p.rule.script, p.scripts, func(s Script) (string, bool) { return s.Name, s.Email })
}

// ruleInfo shows a rule the dialog has no fields for, or one kept by a Worker's configuration.
func (p *page) ruleInfo(cx *core.Scope, old editing) core.Node {
	why := locales.ReadOnly(cx)
	if old.Source == SourceWrangler {
		why = locales.Managed(cx)
	}
	state := locales.Off(cx)
	if old.Enabled {
		state = locales.On(cx)
	}
	matches, action := matchText(cx, old.Rule, old.catchAll), actionText(cx, old.Rule)
	rows := []core.Node{ui.FormRow{Title: locales.Matches(cx), Value: func() string { return matches }}, ui.FormRow{Title: locales.Action(cx), Value: func() string { return action }}}
	if old.Name != "" {
		rows = append(rows, ui.FormRow{Title: locales.Name(cx), Value: func() string { return old.Name }})
	}
	rows = append(rows, ui.FormRow{Title: locales.State(cx), Value: func() string { return state }})
	info := kit.Info{Open: p.rule.open, Title: matches, Text: why, TestID: "rule-info", Children: []core.Node{ui.FormSection{Children: rows}}}
	if _, _, _, ok := old.Simple(); !ok {
		// The rows may leave out what is new to this package.
		var parts []string
		for _, m := range old.Matchers {
			parts = append(parts, m.JSON)
		}
		for _, a := range old.Actions {
			parts = append(parts, a.JSON)
		}
		info.Children = append(info.Children, core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(8, 10)}, Children: []core.Node{
			core.Text{Content: strings.Join(parts, "\n"), Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "rule-json"}}})
	}
	if old.Source != SourceWrangler {
		info.Children = append(info.Children, kit.DashboardButton(cx, kit.DashEmail.In(p.AccountID, p.ZoneName)))
	}
	if !old.catchAll {
		info.Danger = p.deleteRule(cx, old.Rule)
	}
	return info
}

func (p *page) deleteRule(cx *core.Scope, r Rule) core.Node {
	return ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "rule-delete", OnPress: func() {
		p.rule.open.Set(false)
		text := locales.DeleteOther(p.cx)
		if address, _, _, ok := r.Simple(); ok && address != "" {
			var all Rules
			p.cx.Untrack(func() { all, _ = p.rules.Get() })
			text = locales.DeleteRejected(p.cx, address)
			switch {
			case slices.ContainsFunc(all.List, func(other Rule) bool {
				same, _, _, ok := other.Simple()
				return ok && other.ID != r.ID && other.Enabled && strings.EqualFold(same, address)
			}):
				text = locales.DeleteOther(p.cx)
			case all.CatchAll.Enabled:
				text = locales.DeleteToCatchAll(p.cx, address)
			}
		}
		p.confirm.Ask(locales.DeleteTitle(p.cx), text, kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteRule(ctx, p.ZoneID, r.ID) }, func() {
			kit.Notify(p.cx, locales.Deleted(p.cx))
			p.rules.Refetch()
		})
	}}
}
