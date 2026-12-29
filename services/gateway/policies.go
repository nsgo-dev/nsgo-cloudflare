package gateway

import (
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

func policyName(cx *core.Scope, o Policy) string {
	if o.Name == "" {
		return locales.Unnamed(cx)
	}
	return o.Name
}

// dnsView is the DNS policies in the order they run, after those another account shares.
func (p *page) dnsView(cx *core.Scope) core.Node {
	info := p.infoDialog(cx)
	table := p.policyTable(cx, DNS, func(o Policy) {
		if o.ReadOnly {
			info.show(o)
			return
		}
		p.push(route{policy: &o})
	})
	return core.VStack(ui.FillRest, table, info.node)
}

// readView is the policies for another kind of traffic, to read and to switch.
func (p *page) readView(cx *core.Scope, kind string) core.Node {
	info := p.infoDialog(cx)
	return core.VStack(ui.FillRest, p.policyTable(cx, kind, info.show), info.node)
}

func (p *page) policyTable(cx *core.Scope, kind string, open func(Policy)) core.Node {
	return kit.Async[[]Policy]{Resource: p.policies, IsEmpty: func(l []Policy) bool { return len(OfKind(l, kind)) == 0 },
		Empty: kit.Blank{Icon: lucide.Shield, Title: locales.NoPolicies(cx), TestID: "no-policies"},
		Then: func(cx *core.Scope, get func() []Policy) core.Node {
			all := core.NewMemoFunc(cx, func() []Policy { return OfKind(get(), kind) }, nil)
			// Each row asks for its place, and going over the list for every one would take as long as the square of it.
			places := core.NewMemoFunc(cx, func() map[string]int {
				at := map[string]int{}
				for i, o := range all.Get() {
					at[o.ID] = i
				}
				return at
			}, nil)
			index := func(o Policy) int { return places.Get()[o.ID] }
			matches := func(o Policy) string {
				if o.ReadOnly {
					return locales.Shared(cx) + " · " + p.summary(cx, o)
				}
				return p.summary(cx, o)
			}
			texts := func(o Policy) []string {
				return []string{o.Name, o.Description, actionText(cx, o.Action), matches(o), o.Traffic}
			}
			columns := []kit.Column[Policy]{
				{Title: locales.Policy(cx), Flex: 2, Text: func(o Policy) string { return policyName(cx, o) }, Cell: func(cx *core.Scope, row func() Policy) core.Node {
					return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
						core.Text{ContentFunc: func() string { return strconv.Itoa(index(row()) + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(14)})},
						core.Text{ContentFunc: func() string { return policyName(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
							s := ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
							if !row().Enabled {
								s.Color = core.ColorTextMuted
							}
							return s
						}})
				}},
				{Title: locales.Action(cx), Width: 132, Text: func(o Policy) string { return actionText(cx, o.Action) }, Cell: func(cx *core.Scope, row func() Policy) core.Node {
					return actionBadge(cx, func() string { return row().Action })
				}},
				{Title: locales.Matches(cx), Flex: 3, Text: matches},
				{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(o Policy) string { return kit.OnOff(cx, o.Enabled) }, Cell: func(cx *core.Scope, row func() Policy) core.Node {
					return ui.Switch{LabelFunc: func() string { return locales.EnablePolicy(cx, policyName(cx, row())) }, Disabled: func() bool { return row().ReadOnly || p.task.Busy() }, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "policy-enabled",
						OnChange: func(on bool) { p.enable(core.Untracked(cx, row), on) }}
				}},
			}
			if kind == DNS {
				columns = append(columns, kit.Column[Policy]{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Policy) core.Node {
					// Nothing of a shared one can be changed here.
					return core.Show{When: func() bool { return !row().ReadOnly }, Then: func(cx *core.Scope) core.Node { return p.policyMenu(cx, row, all.Get, index) }, Else: func(*core.Scope) core.Node {
						// The menu's place stays, or the switch beside it would leave the line of the others where rows stack.
						return core.View{Style: core.Style{Visibility: core.VisibilityHidden}, Children: []core.Node{menuButton(func() string { return "" })}}
					}}
				}})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterPolicies(cx))),
				kit.Table[Policy]{TestID: "policy", Label: locales.Policies(cx), Rows: filtered(p, all.Get, texts), Key: func(o Policy) string { return o.ID }, OnOpen: open, Empty: noMatch(cx),
					Name: func(o Policy) string { return strconv.Itoa(index(o)+1) + " " + policyName(cx, o) }, Columns: columns,
					Acts: func(o Policy) []kit.Act {
						if o.ReadOnly {
							return nil
						}
						var acts []kit.Act
						if kind == DNS {
							acts = kit.Acts(p.policyItems(cx, func() Policy { return o }, all.Get, index)...)
						}
						if !p.task.Busy() {
							acts = append(acts, kit.Switching(cx, o.Enabled, func(on bool) { p.enable(o, on) }))
						}
						return acts
					}})
		}}
}

// policyItems is what the menu of row does.
func (p *page) policyItems(cx *core.Scope, row func() Policy, all func() []Policy, index func(Policy) int) []core.Node {
	policy := func() Policy { return core.Untracked(cx, row) }
	// The shared ones stay in front.
	front := func() int { return slices.IndexFunc(all(), func(o Policy) bool { return !o.ReadOnly }) }
	first := func() bool { return index(row()) <= front() || p.task.Busy() }
	last := func() bool { return index(row()) >= len(all())-1 || p.task.Busy() }
	// to moves the policy before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			before := core.Untracked(cx, func() string {
				list := all()
				if i := index(row()) + places; i < len(list) {
					return list[max(i, front())].ID
				}
				return ""
			})
			p.move(policy(), before)
		}
	}
	const end = 1 << 20
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { o := policy(); p.push(route{policy: &o}) }, TestID: "policy-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.MoveTop(cx), Icon: lucide.ArrowUpToLine, Disabled: first, OnSelect: to(-end), TestID: "policy-top"},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: first, OnSelect: to(-1), TestID: "policy-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: last, OnSelect: to(2), TestID: "policy-down"},
		ui.MenuItem{Text: locales.MoveBottom(cx), Icon: lucide.ArrowDownToLine, Disabled: last, OnSelect: to(end), TestID: "policy-bottom"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { p.remove(p.confirm, policy(), nil) }, TestID: "policy-delete"},
	}
}

func (p *page) policyMenu(cx *core.Scope, row func() Policy, all func() []Policy, index func(Policy) int) core.Node {
	open := core.NewSignal(cx, false)
	label := func() string { return locales.MoreFor(cx, policyName(cx, row())) }
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "policy-menu",
		Trigger: menuButton(label), Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: p.policyItems(cx, row, all, index)}
}

func menuButton(label func() string) ui.Button {
	return ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}
}

// current is the policies as they show.
func (p *page) current() []Policy {
	return core.Untracked(p.cx, func() []Policy { l, _ := p.policies.Get(); return l })
}

// settle shows now, which a change answered with, among the policies.
func (p *page) settle(now Policy) {
	list := slices.Clone(p.current())
	if i := slices.IndexFunc(list, func(o Policy) bool { return o.ID == now.ID }); i >= 0 {
		list[i] = now
	} else {
		list = append(list, now)
	}
	kit.Settle(p.cx, p.policies, inOrder(list))
}

// enable turns o on or off, and shows it at once.
func (p *page) enable(o Policy, on bool) {
	if o.ReadOnly || core.Untracked(p.cx, p.task.Busy) {
		return
	}
	list := slices.Clone(p.current())
	if i := slices.IndexFunc(list, func(x Policy) bool { return x.ID == o.ID }); i >= 0 {
		list[i].Enabled = on
		p.policies.Mutate(list)
	}
	var now Policy
	p.task.Run(func(ctx context.Context) (err error) {
		if now, err = p.client.EnablePolicy(ctx, p.AccountID, o.ID, on); err != nil {
			// What shows is what was asked for.
			p.cx.Post(p.policies.Refetch)
		}
		return err
	}, func() { p.settle(now) })
}

func (p *page) move(o Policy, before string) {
	var list []Policy
	p.task.Run(func(ctx context.Context) (err error) {
		if list, err = p.client.MovePolicy(ctx, p.AccountID, o.ID, before); err != nil {
			// Some may have moved up to make room.
			p.cx.Post(p.policies.Refetch)
		}
		return err
	}, func() { kit.Settle(p.cx, p.policies, list) })
}

// remove asks through confirm, which is the form's when it asks: a question must not outlive its page.
func (p *page) remove(confirm *kit.Confirm, o Policy, done func()) {
	name := core.Untracked(p.cx, func() string { return policyName(p.cx, o) })
	confirm.Ask(locales.DeleteTitle(p.cx, name), locales.DeletePolicyText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeletePolicy(ctx, p.AccountID, o.ID) }, func() {
		kit.Settle(p.cx, p.policies, slices.DeleteFunc(slices.Clone(p.current()), func(x Policy) bool { return x.ID == o.ID }))
		kit.Notify(p.cx, locales.Deleted(p.cx))
		if done != nil {
			done()
		}
	})
}

// info shows a policy that is not edited here.
type info struct {
	show func(Policy)
	node core.Node
}

func (p *page) infoDialog(cx *core.Scope) info {
	open, shown := core.NewSignal(cx, false), core.NewSignalFunc(cx, Policy{}, nil)
	node := core.Dynamic(func(cx *core.Scope) core.Node {
		o := shown.Get()
		rows := []core.Node{ui.FormRow{Title: locales.Action(cx), Value: func() string { return actionText(cx, o.Action) }}, ui.FormRow{Title: locales.Enabled(cx), Value: func() string { return kit.OnOff(cx, o.Enabled) }}}
		if o.ReadOnly {
			rows = append(rows, ui.FormRow{Title: locales.SharedBy(cx), Value: func() string { return o.rawFields().Text("source_account") }})
		}
		if !o.Expires.IsZero() {
			rows = append(rows, expiry(cx, o))
		}
		var children []core.Node
		if o.Description != "" {
			children = append(children, core.Text{Content: o.Description, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		if o.Warning != "" {
			children = append(children, warning(o.Warning))
		}
		children = append(children, ui.FormSection{Children: rows})
		if o.Traffic != "" {
			children = append(children, kit.Field{Label: locales.Expression(cx), Control: code(o.Traffic, "info-traffic")})
		}
		children = append(children, asker(cx, o)...)
		if list := o.Settings(); len(list) > 0 {
			children = append(children, kept(cx, list))
		}
		return kit.Info{Open: open, Title: policyName(cx, o), Children: children, TestID: "policy-info"}
	})
	return info{node: node, show: func(o Policy) {
		shown.Set(o)
		open.Set(true)
	}}
}

// expiry is the row of when a policy ends.
func expiry(cx *core.Scope, o Policy) core.Node {
	title := locales.Expires(cx)
	if o.Expired {
		title = locales.Expired(cx)
	}
	return ui.FormRow{Title: title, Value: func() string { return kit.Time(cx, o.Expires) }}
}

func warning(text string) core.Node {
	return core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "warning"}
}

// asker is who a policy is about, and from which devices, as Cloudflare writes it.
func asker(cx *core.Scope, o Policy) []core.Node {
	var out []core.Node
	if o.Identity != "" {
		out = append(out, kit.Field{Label: locales.Identity(cx), Control: code(o.Identity, "info-identity")})
	}
	if o.Posture != "" {
		out = append(out, kit.Field{Label: locales.Posture(cx), Control: code(o.Posture, "info-posture")})
	}
	return out
}
