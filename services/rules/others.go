package rules

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// managedTab is the changes Cloudflare wrote, to turn on and off: managed transforms and URL normalization.
type managedTab struct {
	*page
	transforms           *core.Resource[[]ManagedTransform]
	normalization        *core.Resource[Normalization]
	switching, rewriting *kit.Task
}

func newManagedTab(p *page) *managedTab {
	return &managedTab{page: p, switching: kit.NewTask(p.cx), rewriting: kit.NewTask(p.cx),
		transforms: kit.NewResource(p.cx, p.Session, p.ZoneID, p.when(tabManaged), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]ManagedTransform, error) {
			return p.client.ManagedTransforms(ctx, p.ZoneID)
		}),
		normalization: core.NewResource(p.cx, p.when(tabManaged), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Normalization, error) {
			return p.client.Normalization(ctx, p.ZoneID)
		})}
}

func (t *managedTab) loading() bool { return t.transforms.Loading() || t.normalization.Loading() }

func (t *managedTab) refresh() {
	t.transforms.Refetch()
	t.normalization.Refetch()
}

func (t *managedTab) view(cx *core.Scope) core.Node {
	alone := core.Style{Padding: core.All(core.Zero)}
	return kit.Scroll(
		kit.Async[[]ManagedTransform]{Resource: t.transforms, Style: alone, Then: func(cx *core.Scope, get func() []ManagedTransform) core.Node {
			return core.VStack(core.Style{Gap: 20}, t.section(cx, locales.RequestHeaders(cx), get, false), t.section(cx, locales.ResponseHeaders(cx), get, true))
		}},
		kit.Async[Normalization]{Resource: t.normalization, Style: alone, Then: t.urls},
	)
}

func (t *managedTab) section(cx *core.Scope, title string, get func() []ManagedTransform, response bool) core.Node {
	some := func() []ManagedTransform {
		return slices.DeleteFunc(slices.Clone(get()), func(m ManagedTransform) bool { return m.Response != response })
	}
	return ui.FormSection{Title: title, Children: []core.Node{core.Each(some, func(m ManagedTransform) string { return m.ID }, func(cx *core.Scope, item func() ManagedTransform, _ func() int) core.Node {
		id := core.Untracked(cx, item).ID
		return ui.FormRow{Title: transformName(cx, id), TestID: "transform-" + id,
			DetailFunc: func() string {
				m := item()
				if m.Enabled || !m.Blocked {
					return ""
				}
				var names []string
				for _, other := range get() {
					if other.Enabled && slices.Contains(m.Conflicts, other.ID) {
						names = append(names, transformName(cx, other.ID))
					}
				}
				// Its last obstacle is being turned off.
				if len(names) == 0 {
					return ""
				}
				return locales.NotWith(cx, strings.Join(names, ", "))
			},
			Control: ui.Switch{Label: transformName(cx, id), Checked: func() bool { return item().Enabled }, TestID: "switch-" + id,
				Disabled: func() bool { return t.switching.Busy() || item().Blocked && !item().Enabled },
				OnChange: func(on bool) { t.turn(core.Untracked(cx, item), on) }}}
	})}}
}

// turn switches m, and shows it at once.
func (t *managedTab) turn(m ManagedTransform, on bool) {
	if core.Untracked(t.cx, t.switching.Busy) {
		return
	}
	list := slices.Clone(core.Untracked(t.cx, func() []ManagedTransform { l, _ := t.transforms.Get(); return l }))
	for i := range list {
		if list[i].ID == m.ID && list[i].Response == m.Response {
			list[i].Enabled = on
		}
	}
	t.transforms.Mutate(list)
	var now []ManagedTransform
	t.switching.Run(func(ctx context.Context) (err error) {
		if now, err = t.client.SetManagedTransform(ctx, t.ZoneID, m, on); err != nil {
			t.cx.Post(t.transforms.Refetch)
		}
		return err
	}, func() { kit.Settle(t.cx, t.transforms, now) })
}

func (t *managedTab) urls(cx *core.Scope, get func() Normalization) core.Node {
	save := func(change func(*Normalization)) {
		if core.Untracked(t.cx, t.rewriting.Busy) {
			return
		}
		next := core.Untracked(cx, get)
		change(&next)
		t.normalization.Mutate(next)
		var now Normalization
		t.rewriting.Run(func(ctx context.Context) (err error) {
			if now, err = t.client.SetNormalization(ctx, t.ZoneID, next); err != nil {
				t.cx.Post(t.normalization.Refetch)
			}
			return err
		}, func() { kit.Settle(t.cx, t.normalization, now) })
	}
	scope := func(on bool, with, without string) func(*Normalization) {
		return func(n *Normalization) {
			n.Scope = without
			if on {
				n.Scope = with
			}
		}
	}
	off := func() bool { return get().Scope == "none" }
	return ui.FormSection{Title: locales.Normalization(cx), Children: []core.Node{
		ui.FormRow{Title: locales.NormalizeIncoming(cx), Control: ui.Switch{Label: locales.NormalizeIncoming(cx), Checked: func() bool { return !off() }, Disabled: t.rewriting.Busy, TestID: "normalize-incoming",
			OnChange: func(on bool) { save(scope(on, "incoming", "none")) }}},
		ui.FormRow{Title: locales.NormalizeOrigin(cx), Control: ui.Switch{Label: locales.NormalizeOrigin(cx), Checked: func() bool { return get().Scope == "both" }, Disabled: func() bool { return off() || t.rewriting.Busy() }, TestID: "normalize-origin",
			OnChange: func(on bool) { save(scope(on, "both", "incoming")) }}},
		ui.FormRow{Title: locales.NormalizeType(cx), Control: ui.Select[string]{Options: []ui.Option[string]{{Value: "rfc3986", Label: "RFC 3986"}, {Value: "cloudflare", Label: "Cloudflare"}}, Label: locales.NormalizeType(cx),
			Value: func() string { return get().Type }, Disabled: func() bool { return off() || t.rewriting.Busy() }, Style: core.Style{Width: core.Pt(130)}, TestID: "normalize-type",
			OnChange: func(kind string) { save(func(n *Normalization) { n.Type = kind }) }}},
	}}
}

// pageRulesTab is the rules of the older kind, to read, turn on and off, order and delete.
type pageRulesTab struct {
	*page
	task  *kit.Task
	rules *core.Resource[[]PageRule]
	open  *core.Signal[bool]
	shown *core.Signal[PageRule]
}

func newPageRulesTab(p *page) *pageRulesTab {
	return &pageRulesTab{page: p, task: kit.NewTask(p.cx), open: core.NewSignal(p.cx, false), shown: core.NewSignalFunc(p.cx, PageRule{}, nil),
		rules: kit.NewResource(p.cx, p.Session, p.ZoneID, p.when(tabPageRules), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]PageRule, error) {
			return p.client.PageRules(ctx, p.ZoneID)
		})}
}

func (t *pageRulesTab) loading() bool { return t.rules.Loading() }

func (t *pageRulesTab) refresh() { t.rules.Refetch() }

func (t *pageRulesTab) view(cx *core.Scope) core.Node {
	table := kit.Async[[]PageRule]{Resource: t.rules, IsEmpty: func(l []PageRule) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.FileText, Title: locales.NoPageRules(cx), TestID: "no-page-rules"},
		Then: func(cx *core.Scope, get func() []PageRule) core.Node {
			index := func(r PageRule) int {
				return slices.IndexFunc(get(), func(o PageRule) bool { return o.ID == r.ID })
			}
			return kit.Table[PageRule]{TestID: "page-rule", Label: locales.PageRules(cx), Rows: get, Key: func(r PageRule) string { return r.ID }, Name: func(r PageRule) string { return r.Target },
				OnOpen: func(r PageRule) {
					t.shown.Set(r)
					t.open.Set(true)
				},
				Acts: func(r PageRule) []kit.Act {
					acts := kit.Acts(t.items(cx, func() PageRule { return r }, get, index)...)
					if !t.task.Busy() {
						acts = append(acts, kit.Switching(cx, r.Enabled, func(on bool) { t.enable(r, on) }))
					}
					return acts
				},
				Columns: []kit.Column[PageRule]{
					{Title: locales.UrlPattern(cx), Flex: 2, Text: func(r PageRule) string { return r.Target }},
					{Title: locales.Does(cx), Flex: 3, Mono: true, Text: func(r PageRule) string { return strings.Join(actionLines(r), dot) }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r PageRule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() PageRule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, row().Target) }, Disabled: t.task.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "page-rule-enabled",
							OnChange: func(on bool) { t.enable(core.Untracked(cx, row), on) }}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() PageRule) core.Node {
						open := core.NewSignal(cx, false)
						label := func() string { return locales.MoreFor(cx, row().Target) }
						return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "page-rule-menu",
							Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
							Children: t.items(cx, row, get, index)}
					}},
				}}
		}}
	info := core.Dynamic(func(cx *core.Scope) core.Node {
		r := t.shown.Get()
		return kit.Info{Open: t.open, Title: locales.PageRule(cx), TestID: "page-rule-info",
			Children: []core.Node{core.VStack(core.Style{Gap: 16},
				kit.Field{Label: locales.UrlPattern(cx), Control: code(r.Target, "page-rule-target")},
				kit.Field{Label: locales.Does(cx), Control: code(strings.Join(actionLines(r), "\n"), "page-rule-actions")}),
				kit.DashboardButton(cx, kit.DashPageRules.In(t.AccountID, t.ZoneName))},
			Danger: ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "page-rule-delete", OnPress: func() {
				t.open.Set(false)
				t.remove(r)
			}}}
	})
	return core.VStack(ui.FillRest, table, info)
}

// items is what the menu of row does.
func (t *pageRulesTab) items(cx *core.Scope, row func() PageRule, get func() []PageRule, index func(PageRule) int) []core.Node {
	// to moves the rule before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			r, before := core.Untracked(cx, row), core.Untracked(cx, func() string {
				if i, list := index(row())+places, get(); i < len(list) {
					return list[max(i, 0)].ID
				}
				return ""
			})
			t.change(func(ctx context.Context) error { return t.client.MovePageRule(ctx, t.ZoneID, r.ID, before) })
		}
	}
	return []core.Node{
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: func() bool { return index(row()) <= 0 || t.task.Busy() }, OnSelect: to(-1), TestID: "page-rule-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: func() bool { return index(row()) >= len(get())-1 || t.task.Busy() }, OnSelect: to(2), TestID: "page-rule-down"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { t.remove(core.Untracked(cx, row)) }, TestID: "page-rule-remove"},
	}
}

// change runs a request that changes the page rules, and loads them again however it ends.
func (t *pageRulesTab) change(work func(ctx context.Context) error) {
	gone := locales.Gone(t.cx)
	t.task.Run(func(ctx context.Context) error {
		defer t.cx.Post(t.rules.Refetch)
		return explained(work(ctx), gone)
	}, nil)
}

// enable turns r on or off, and shows it at once.
func (t *pageRulesTab) enable(r PageRule, on bool) {
	if core.Untracked(t.cx, t.task.Busy) {
		return
	}
	list := slices.Clone(core.Untracked(t.cx, func() []PageRule { l, _ := t.rules.Get(); return l }))
	if i := slices.IndexFunc(list, func(o PageRule) bool { return o.ID == r.ID }); i >= 0 {
		list[i].Enabled = on
		t.rules.Mutate(list)
	}
	t.change(func(ctx context.Context) error { return t.client.EnablePageRule(ctx, t.ZoneID, r.ID, on) })
}

func (t *pageRulesTab) remove(r PageRule) {
	t.confirm.Ask(locales.DeletePageRule(t.cx), r.Target, kit.DeleteLabel(t.cx), func(ctx context.Context) error { return t.client.DeletePageRule(ctx, t.ZoneID, r.ID) }, func() {
		kit.Notify(t.cx, locales.Deleted(t.cx))
		t.rules.Refetch()
	})
}

// actionLines are what a page rule sets, by the names its API has.
func actionLines(r PageRule) []string {
	lines := make([]string, len(r.Actions))
	for i, a := range r.Actions {
		lines[i] = a.Name
		if a.Value != "" {
			lines[i] += ": " + a.Value
		}
	}
	return lines
}

// code is a box of code to read, selectable.
func code(text, testID string) core.Node {
	return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(8, 10)},
		Children: []core.Node{core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: testID}}}
}
