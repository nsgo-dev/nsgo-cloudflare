package access

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

func privateHostsOf(a App) []Destination {
	return slices.DeleteFunc(slices.Clone(a.Destinations), func(d Destination) bool { return d.Type != Private })
}

// withPrivates is list with these private destinations in place of its own.
func withPrivates(list, privates []Destination) []Destination {
	list = slices.DeleteFunc(slices.Clone(list), func(d Destination) bool { return d.Type == Private })
	return append(list, privates...)
}

// keys say each private destination of list in one text. Access takes the closest match, so their order says nothing.
func keys(list []Destination) []string {
	out := make([]string, len(list))
	for i, d := range list {
		out[i] = strings.Join([]string{d.Address, d.Ports, d.Protocol, string(d.rawFields()["vnet_id"])}, " ")
	}
	return out
}

// privateRow is a private destination in the form, whose old is empty for a new one.
type privateRow struct {
	key     int
	to, old Destination
}

// privateHosts edits the private destinations of an application.
type privateHosts struct {
	count int
	rows  *core.Signal[[]privateRow]
}

func newPrivateHosts(cx *core.Scope, a App) *privateHosts {
	e := &privateHosts{}
	var rows []privateRow
	for _, d := range privateHostsOf(a) {
		rows = append(rows, e.row(d))
	}
	e.rows = core.NewSignalFunc(cx, rows, nil)
	return e
}

func (e *privateHosts) row(d Destination) privateRow {
	e.count++
	return privateRow{key: e.count, to: d, old: d}
}

// next is the row's destination, with what was typed there made tidy.
func (r privateRow) next() Destination {
	d := r.to
	if d.Address != r.old.Address {
		d.Address = cleanPrivate(d.Address)
	}
	if d.Ports != r.old.Ports {
		d.Ports = strings.ReplaceAll(input.Narrow(d.Ports), " ", "")
	}
	return d
}

// cleanPrivate is a hostname, address or range as typed or pasted, without what a URL has around it.
func cleanPrivate(text string) string {
	text = strings.TrimSpace(input.Narrow(text))
	if _, rest, ok := strings.Cut(text, "://"); ok {
		text = strings.TrimSuffix(rest, "/")
	}
	return strings.ToLower(input.ASCII(text))
}

func (r privateRow) badAddress() bool {
	v := r.next().Address
	return v != r.old.Address && !validPrivate(v)
}

func (r privateRow) badPorts() bool {
	v := r.next().Ports
	return v != r.old.Ports && !validPorts(v)
}

// validPrivate reports whether text is an IP address, a range of them, or a hostname with or without wildcards. Those of a private network may have a single part.
func validPrivate(text string) bool {
	if isRange(text) {
		return true
	}
	name := strings.ReplaceAll(text, "*", "x")
	// Four numbers that are no address are a slip, not a name.
	return input.IsDomain(name+".x") && strings.Trim(text, "0123456789.") != ""
}

func validPorts(text string) bool {
	first, last, isRange := strings.Cut(text, "-")
	from, ok := input.Number(first)
	if !isRange {
		return text == "" || ok && from >= 1 && from <= 65535
	}
	to, whole := input.Number(last)
	return ok && whole && from >= 1 && from < to && to <= 65535
}

func (e *privateHosts) next() []Destination {
	rows := e.rows.Get()
	list := make([]Destination, len(rows))
	for i, r := range rows {
		list[i] = r.next()
	}
	return list
}

// valid reports whether every row says a place, and none the same as another.
func (e *privateHosts) valid() bool {
	list := keys(e.next())
	return !slices.ContainsFunc(e.rows.Get(), func(r privateRow) bool { return r.next().Address == "" || r.badAddress() || r.badPorts() }) &&
		len(slices.Compact(slices.Sorted(slices.Values(list)))) == len(list)
}

func (e *privateHosts) change(key int, do func(*Destination)) {
	rows := slices.Clone(e.rows.GetUntracked())
	if i := slices.IndexFunc(rows, func(r privateRow) bool { return r.key == key }); i >= 0 {
		do(&rows[i].to)
		e.rows.Set(rows)
	}
}

// Render implements core.Node.
func (e *privateHosts) Render(cx *core.Scope) core.Node {
	return kit.Field{Label: locales.PrivateHosts(cx), Control: core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(e.rows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 8}, core.Each(e.rows.Get, func(r privateRow) int { return r.key }, e.fields))
		}},
		ui.Button{Text: locales.AddPrivate(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "private-add", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() {
			row := e.row(Destination{Type: Private})
			e.rows.Set(append(slices.Clone(e.rows.GetUntracked()), row))
		}})}
}

func (e *privateHosts) fields(cx *core.Scope, item func() privateRow, index func() int) core.Node {
	key := core.Untracked(cx, item).key
	name := func(label string) func() string {
		return func() string { return label + " " + kit.Count(cx, float64(index()+1)) }
	}
	field := func(label, hint, rule, testID string, value func(*Destination) *string, bad func() bool, auto bool) core.Node {
		return kit.Field{Label: label, Invalid: bad, Rule: rule, Control: ui.Input{LabelFunc: name(label), Placeholder: hint, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, AutoFocus: auto, Invalid: bad, TestID: testID,
			Value: func() string { r := item(); return *value(&r.to) }, OnChange: func(text string) {
				e.change(key, func(d *Destination) { *value(d) = text })
			}}}
	}
	// A new row waits for its address.
	fresh := core.Untracked(cx, func() bool { return item().to.Address == "" })
	grow := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(120), MinWidth: core.Pt(0)}
	return core.View{TestID: "private", Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.All(10), Gap: 8}, Children: []core.Node{
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
			core.View{Style: grow, Children: []core.Node{field(locales.Address(cx), "10.0.0.0/24", locales.BadPrivate(cx), "private-address", func(d *Destination) *string { return &d.Address }, func() bool { return item().to.Address != "" && item().badAddress() }, fresh)}},
			ui.IconButton{Icon: lucide.X, LabelFunc: func() string {
				r := item()
				if r.to.Address == "" {
					return locales.Remove(cx, name(locales.PrivateHost(cx))())
				}
				return locales.Remove(cx, r.next().Label())
			}, TestID: "private-remove", OnPress: func() {
				e.rows.Set(slices.DeleteFunc(slices.Clone(e.rows.GetUntracked()), func(r privateRow) bool { return r.key == key }))
			}}),
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
			core.View{Style: grow, Children: []core.Node{field(locales.Port(cx), locales.AllPorts(cx), locales.BadPorts(cx), "private-ports", func(d *Destination) *string { return &d.Ports }, func() bool { return item().badPorts() }, false)}},
			core.View{Style: grow, Children: []core.Node{kit.Field{Label: locales.Protocol(cx), Control: ui.Select[string]{LabelFunc: name(locales.Protocol(cx)), Style: core.Style{Width: core.Pct(100)}, TestID: "private-protocol",
				Options: []ui.Option[string]{{Value: "", Label: locales.AnyProtocol(cx), TestID: "protocol-any"}, {Value: "tcp", Label: "TCP", TestID: "protocol-tcp"}, {Value: "udp", Label: "UDP", TestID: "protocol-udp"}},
				Value:   func() string { return item().to.Protocol }, OnChange: func(v string) { e.change(key, func(d *Destination) { d.Protocol = v }) }}}}}),
	}}
}
