package firewall

import (
	"context"
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// accessTab is the IP access rules and the dialog that edits one.
type accessTab struct {
	p                  *page
	rules              *core.Resource[[]AccessRule]
	query              *core.Signal[string]
	open               *core.Signal[bool]
	editing            *core.Signal[AccessRule]
	value, mode, notes *core.Signal[string]
}

func newAccessTab(p *page) *accessTab {
	cx := p.cx
	a := &accessTab{p: p, query: core.NewSignal(cx, ""), open: core.NewSignal(cx, false), editing: core.NewSignal(cx, AccessRule{}), value: core.NewSignal(cx, ""), mode: core.NewSignal(cx, Block), notes: core.NewSignal(cx, "")}
	a.rules = kit.NewResource(cx, p.Session, p.ZoneID, p.when(tabAccess), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]AccessRule, error) {
		return p.client.AccessRules(ctx, p.ZoneID)
	})
	return a
}

func targetText(cx *core.Scope, target string) string {
	switch target {
	case "ip", "ip6":
		return locales.Ip(cx)
	case "ip_range":
		return locales.IpRange(cx)
	case "asn":
		return locales.Asn(cx)
	case "country":
		return locales.Country(cx)
	}
	return target
}

func (a *accessTab) view(cx *core.Scope) core.Node {
	table := kit.Async[[]AccessRule]{Resource: a.rules, IsEmpty: func(l []AccessRule) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Shield, Title: locales.NoAccess(cx), TestID: "no-access"},
		Then: func(cx *core.Scope, get func() []AccessRule) core.Node {
			shown := func() []AccessRule {
				return kit.Filter(get(), a.query.Get(), func(m kit.Matcher, r AccessRule) bool { return m.Match(r.Value, r.Notes, actionText(cx, r.Mode)) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, a.query, locales.FilterAccess(cx))),
				kit.Table[AccessRule]{TestID: "access", Label: locales.AccessRules(cx), Rows: shown, Key: func(r AccessRule) string { return r.ID }, OnOpen: a.edit,
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[AccessRule]{
						{Title: locales.Target(cx), Flex: 2, Text: func(r AccessRule) string { return r.Value }},
						{Title: locales.Action(cx), Width: 158, Trailing: true, Text: func(r AccessRule) string { return actionText(cx, r.Mode) }, Cell: func(cx *core.Scope, row func() AccessRule) core.Node {
							return actionBadge(cx, func() string { return row().Mode })
						}},
						{Title: locales.Notes(cx), Flex: 3, Text: func(r AccessRule) string { return r.Notes }},
						{Title: locales.Created(cx), Width: 110, Wide: true, Text: func(r AccessRule) string { return kit.Ago(cx, r.Created) }},
					}})
		}}
	return core.VStack(ui.FillRest, table, a.form(cx))
}

// edit opens the dialog on r, a new rule when it has no ID.
func (a *accessTab) edit(r AccessRule) {
	a.editing.Set(r)
	a.value.Set(r.Value)
	a.mode.Set(r.Mode)
	a.notes.Set(r.Notes)
	a.open.Set(true)
}

func (a *accessTab) form(cx *core.Scope) core.Node {
	p := a.p
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := a.editing.Get()
		what := func() core.Node {
			return ui.FormSection{Children: []core.Node{kit.Value(cx, targetText(cx, old.Target), func() string { return old.Value })}}
		}
		if old.Inherited {
			children := []core.Node{what(), ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Action(cx), Value: func() string { return actionText(cx, old.Mode) }}}}}
			if old.Notes != "" {
				children = append(children, kit.Field{Label: locales.Notes(cx), Control: core.Text{Content: old.Notes, Selectable: core.SelectableOn, Style: ui.TypeBody}})
			}
			return kit.Info{Open: a.open, Title: locales.Rule(cx), Text: locales.Inherited(cx), Children: children, TestID: "access-info"}
		}
		options := make([]ui.Option[string], 0, 5)
		for _, m := range []string{Block, ManagedChallenge, NonInteractive, InteractiveChallenge, Allow} {
			options = append(options, ui.Option[string]{Value: m, Label: actionText(cx, m)})
		}
		var saved AccessRule
		form := kit.Form{Open: a.open, Title: locales.AddAccess(cx), TestID: "access-form",
			Reload: a.rules.Refetch,
			Valid:  func() bool { target, _ := TargetOf(a.value.Get()); return old.ID != "" || target != "" },
			Submit: func() func(ctx context.Context) error {
				r := old
				r.Mode, r.Notes = a.mode.GetUntracked(), typed(a.notes.GetUntracked(), old.Notes)
				if r.ID != "" {
					changed := locales.Changed(p.cx)
					return func(ctx context.Context) error {
						return p.client.EditAccess(ctx, p.ZoneID, r.ID, func(now *AccessRule) error {
							if !set(&now.Mode, old.Mode, r.Mode) || !set(&now.Notes, old.Notes, r.Notes) {
								return errors.New(changed)
							}
							saved = *now
							return nil
						})
					}
				}
				r.Target, r.Value = TargetOf(a.value.GetUntracked())
				return func(ctx context.Context) error { return p.client.AddAccess(ctx, p.ZoneID, r) }
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				kit.Put(p.cx, a.rules, saved, func(r AccessRule) string { return r.ID })
				a.rules.Refetch()
			}}
		field := what()
		if old.ID == "" {
			field = core.VStack(core.Style{Gap: 6},
				kit.TextField(locales.TargetHint(cx), a.value, ui.Input{Placeholder: "203.0.113.0/24", AutoFocus: true, TestID: "access-value"}),
				core.Show{When: func() bool { return strings.TrimSpace(a.value.Get()) != "" }, Then: a.verdict})
		} else {
			form.Title = locales.EditAccess(cx)
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "access-delete", OnPress: func() {
				a.open.Set(false)
				p.confirm.Ask(locales.DeleteTitle(p.cx, old.Value), locales.DeleteAccessText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteAccess(ctx, p.ZoneID, old.ID) }, func() {
					kit.Notify(p.cx, locales.Deleted(p.cx))
					a.rules.Refetch()
				})
			}}
		}
		form.Fields = []core.Node{field,
			kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{Options: options, Value: a.mode.Get, OnChange: a.mode.Set, Label: locales.Action(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "access-mode"}},
			kit.TextField(locales.Notes(cx), a.notes, ui.Input{TestID: "access-notes"}),
		}
		return form
	})
}

// verdict tells what the typed value is, or why no rule can be about it.
func (a *accessTab) verdict(cx *core.Scope) core.Node {
	return core.Text{TestID: "access-verdict", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
		value := a.value.Get()
		target, clean := TargetOf(value)
		switch {
		case target != "":
			return targetText(cx, target) + " " + clean
		case strings.Contains(value, "/"):
			return locales.BadRange(cx)
		}
		return locales.BadTarget(cx)
	}}
}
