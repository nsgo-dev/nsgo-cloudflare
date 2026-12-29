package kit

import (
	"cmp"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// ByText compares rows by a text of theirs, whatever its case.
func ByText[T any](text func(T) string) func(a, b T) int {
	return func(a, b T) int {
		x, y := text(a), text(b)
		return cmp.Or(input.CompareFold(x, y), strings.Compare(x, y))
	}
}

// ByNumber compares rows by a number of theirs.
func ByNumber[T any](number func(T) int) func(a, b T) int {
	return func(a, b T) int { return cmp.Compare(number(a), number(b)) }
}

// ByTime compares rows by a time of theirs, one never set before all others.
func ByTime[T any](at func(T) time.Time) func(a, b T) int {
	return func(a, b T) int { return at(a).Compare(at(b)) }
}

// sorted says how the table is sorted, empty for the order the rows come in.
func (t table) sorted(cx *core.Scope) string {
	switch by := t.order.Get(); {
	case by > 0:
		return locales.SortedUp(cx, t.columns[by-1].title)
	case by < 0:
		return locales.SortedDown(cx, t.columns[-by-1].title)
	}
	return ""
}

// sortBy sorts by column, counted from 1, the other way round when it is by that already.
func (t table) sortBy(cx *core.Scope, column int) {
	if t.order.GetUntracked() == column {
		column = -column
	}
	t.order.Set(column)
	said := core.Untracked(cx, func() string { return t.sorted(cx) })
	if said == "" {
		said = locales.NotSorted(cx)
	}
	cx.Announce(said)
}

// arrow points the way the rows of column go, and is nothing while they are sorted otherwise.
func (t table) arrow(column int) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		icon := upIcon
		switch t.order.Get() {
		case column:
		case -column:
			icon = downIcon
		default:
			return nil
		}
		return core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), FlexShrink: core.NoShrink, Color: core.ColorTextMuted}}
	})
}

// sortHeader is title as a button: one press sorts by the column, the next the other way round, and the third gives the rows' own order back.
func (t table) sortHeader(cx *core.Scope, column int, title core.Text) core.Node {
	c := t.columns[column-1]
	style := c.box()
	style.CornerRadius = 4
	style.FocusVisible = &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: 2}
	title.Style.FlexShrink, title.Style.MinWidth = core.Shrink(1), core.Pt(0)
	return core.View{Style: style, Role: core.RoleButton, TestID: "sort", LabelFunc: func() string {
		if by := t.order.Get(); by == column || by == -column {
			return t.sorted(cx)
		}
		return locales.SortBy(cx, c.title)
	}, OnPress: func(core.PressEvent) {
		next := column
		if t.order.GetUntracked() == -column {
			next = 0
		}
		t.sortBy(cx, next)
	}, Children: []core.Node{core.HStack(core.Style{Gap: 4, AlignItems: core.AlignCenter, MaxWidth: core.Pct(100)}, title, t.arrow(column))}}
}

// sortMenu sorts rows that are stacked, and so have no titles over them.
func (t table) sortMenu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	items := []core.Node{ui.MenuItem{Text: locales.NotSorted(cx), Checked: func() bool { return t.order.Get() == 0 }, OnSelect: func() { t.sortBy(cx, 0) }, TestID: "sort-none"}}
	for i, c := range t.columns {
		if c.sorts {
			items = append(items, ui.MenuItem{Text: c.title, Checked: func() bool { by := t.order.Get(); return by == i+1 || by == -i-1 }, Trailing: t.arrow(i + 1), OnSelect: func() { t.sortBy(cx, i+1) }})
		}
	}
	return core.HStack(core.Style{Padding: core.Edges{Top: 4, Right: Gutter, Bottom: 4, Left: Gutter - 8}, FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine},
		ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.Sort(cx), TestID: "sort-menu", Placement: core.PlaceBottom, Align: core.AlignStart, Children: items,
			Trigger: ui.Button{TextFunc: func() string { return cmp.Or(t.sorted(cx), locales.Sort(cx)) }, Icon: sortIcon, Variant: ui.ButtonGhost, Size: ui.SizeSmall}})
}
