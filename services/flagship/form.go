package flagship

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship/locales"
)

var (
	wide  = core.Style{Width: core.Pct(100)}
	inset = core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.All(10), Gap: 8}
	muted = ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
)

// share is the style of a field that takes part of a line.
func share(grow float32) core.Style {
	return core.Style{FlexGrow: grow, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
}

// variationRow is a line of the flag's form.
type variationRow struct {
	key int
	// was is the name the variation has at Cloudflare, empty for a new one.
	was, name, value string
}

// flagForm is the dialog that creates a flag, or edits what one can be.
type flagForm struct {
	*flags
	shown *core.Signal[bool]
	// old is what the fields started from, new without an update time, saved receives the flag as Cloudflare then keeps it, and reload loads what shows it again when that cannot be told.
	old              *core.Signal[Flag]
	saved            func(Flag)
	reload           func()
	key, description *core.Signal[string]
	kind             *core.Signal[Type]
	enabled          *core.Signal[bool]
	rows             *core.Signal[[]variationRow]
	keys             int
	// fallback is the row of the default variation.
	fallback *core.Signal[int]
}

func newFlagForm(f *flags, cx *core.Scope) *flagForm {
	return &flagForm{flags: f, shown: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Flag{}, nil), key: core.NewSignal(cx, ""), description: core.NewSignal(cx, ""), kind: core.NewSignal(cx, Boolean), enabled: core.NewSignal(cx, true), rows: core.NewSignalFunc[[]variationRow](cx, nil, nil), fallback: core.NewSignal(cx, 0)}
}

// starting are the variations a new flag of a type begins with.
func starting(t Type) []Variation {
	switch t {
	case Boolean:
		return []Variation{{Name: "off", Value: "false"}, {Name: "on", Value: "true"}}
	case Number:
		return []Variation{{Name: "default", Value: "0"}}
	case JSON:
		return []Variation{{Name: "default", Value: "{}"}}
	}
	return []Variation{{Name: "default", Value: `""`}}
}

// fieldText is a variation's value as its field shows it.
func fieldText(t Type, value string) string {
	switch t {
	case String:
		var s string
		if json.Unmarshal([]byte(value), &s) == nil {
			return s
		}
	case JSON:
		var b bytes.Buffer
		if json.Indent(&b, []byte(value), "", "  ") == nil {
			return b.String()
		}
	}
	return value
}

// fieldValue is the JSON of what the field of a variation holds, and whether it is of the flag's type.
func fieldValue(t Type, text string) (string, bool) {
	switch t {
	case Boolean:
		return text, text == "true" || text == "false"
	case Number:
		v, _ := literal(strings.TrimSpace(text))
		n, ok := v.(json.Number)
		return n.String(), ok
	case JSON:
		text = strings.TrimSpace(text)
		return text, json.Valid([]byte(text)) && strings.ContainsAny(text[:1], "{[")
	}
	data, err := json.Marshal(text)
	return string(data), err == nil
}

// open shows the dialog on o, a new flag when nobody updated it yet, and gives saved what comes of it.
func (f *flagForm) open(o Flag, reload func(), saved func(Flag)) {
	f.saved, f.reload = saved, reload
	f.old.Set(o)
	f.key.Set(o.Key)
	f.description.Set(o.Description)
	f.kind.Set(o.Type)
	f.enabled.Set(o.Enabled)
	f.fill(o)
	f.shown.Set(true)
}

func (f *flagForm) fill(o Flag) {
	var rows []variationRow
	for _, v := range o.Variations {
		f.keys++
		one := variationRow{key: f.keys, name: v.Name, value: fieldText(o.Type, v.Value)}
		if o.Key != "" {
			one.was = v.Name
		}
		rows = append(rows, one)
		if v.Name == o.Default {
			f.fallback.Set(one.key)
		}
	}
	f.rows.Set(rows)
}

func (f *flagForm) change(key int, do func(*variationRow)) {
	rows := slices.Clone(f.rows.GetUntracked())
	if i := slices.IndexFunc(rows, func(r variationRow) bool { return r.key == key }); i >= 0 {
		do(&rows[i])
		f.rows.Set(rows)
	}
}

// filled is the flag the fields say. A variation that kept its value keeps the words Cloudflare has it in.
func (f *flagForm) filled() Flag {
	o := f.old.Get()
	next := Flag{Key: o.Key, Description: strings.TrimSpace(f.description.Get()), Type: f.kind.Get(), Enabled: o.Enabled}
	if o.Key == "" {
		next.Key, next.Enabled = f.key.Get(), f.enabled.Get()
	}
	for _, r := range f.rows.Get() {
		v := Variation{Name: r.name}
		v.Value, _ = fieldValue(next.Type, r.value)
		if i := slices.IndexFunc(o.Variations, func(v Variation) bool { return v.Name == r.was }); i >= 0 && fieldText(o.Type, o.Variations[i].Value) == r.value {
			v.Value = o.Variations[i].Value
		}
		next.Variations = append(next.Variations, v)
		if r.key == f.fallback.Get() {
			next.Default = r.name
		}
	}
	return next
}

// renamed is the name the variation called was has in the form.
func renamed(rows []variationRow, was string) string {
	for _, r := range rows {
		if r.was == was {
			return r.name
		}
	}
	return ""
}

func (f *flagForm) changed() bool {
	o, next := f.old.Get(), f.filled()
	return next.Description != o.Description || next.Default != o.Default || !sameVariations(next.Variations, o.Variations)
}

func sameVariations(a, b []Variation) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(v Variation) bool { return !slices.Contains(b, v) })
}

// twice reports whether another row has the name of r.
func (f *flagForm) twice(r variationRow) bool {
	return slices.ContainsFunc(f.rows.Get(), func(o variationRow) bool { return o.key != r.key && o.name == r.name })
}

func (f *flagForm) badRow(r variationRow) bool {
	_, ok := fieldValue(f.kind.Get(), r.value)
	return !ok || !ValidName(r.name) || f.twice(r)
}

func (f *flagForm) valid() bool {
	next := f.filled()
	return ValidName(next.Key) && next.Default != "" && !slices.ContainsFunc(f.rows.Get(), f.badRow) && (f.old.Get().Key == "" || f.changed())
}

// used reports whether the default or a rule serves the variation of r, so that it has to stay.
func (f *flagForm) used(r variationRow) bool {
	return r.key == f.fallback.Get() || r.was != "" && slices.ContainsFunc(f.old.Get().Rules, func(o Rule) bool { return o.Serve == r.was })
}

// errChanged is a flag that someone else changed where the dialog does.
var errChanged = errors.New("changed elsewhere")

// told is err in the user's words, which are words for errChanged.
func told(err error, words string) error {
	if errors.Is(err, errChanged) {
		return errors.New(words)
	}
	return err
}

// merge puts into now what the form made of old, and reports false when something of that was changed elsewhere too.
func merge(now *Flag, old, next Flag, rows []variationRow) bool {
	if next.Description != old.Description {
		if now.Description != old.Description && now.Description != next.Description {
			return false
		}
		now.Description = next.Description
	}
	if next.Default == old.Default && sameVariations(next.Variations, old.Variations) {
		return true
	}
	if now.Default != old.Default || !sameVariations(now.Variations, old.Variations) {
		return false
	}
	now.Default, now.Variations = next.Default, next.Variations
	for i, r := range now.Rules {
		if now.Rules[i].Serve = renamed(rows, r.Serve); now.Rules[i].Serve == "" {
			return false
		}
	}
	return true
}

// Render implements core.Node.
func (f *flagForm) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		var result Flag
		title, action := locales.EditFlag(cx), ""
		if old.Key == "" {
			title, action = locales.NewFlag(cx), locales.Create(cx)
		}
		return kit.Form{Open: f.shown, Title: title, Action: action, TestID: "flag-form", Reload: func() { f.reload() }, Valid: f.valid, Fields: f.fields(cx, old),
			Unsaved: func() bool { return f.key.Get() != old.Key || f.changed() },
			Submit: func() func(ctx context.Context) error {
				next, rows, words := core.Untracked(cx, f.filled), f.rows.GetUntracked(), locales.ChangedElsewhere(cx)
				return func(ctx context.Context) (err error) {
					if old.Key == "" {
						result, err = f.client.CreateFlag(ctx, f.AccountID, f.id, next)
						return err
					}
					result, err = f.client.UpdateFlag(ctx, f.AccountID, f.id, old.Key, func(now *Flag) error {
						if !merge(now, old, next, rows) {
							return errChanged
						}
						return nil
					})
					return told(err, words)
				}
			},
			Done: func() {
				f.list.Refetch()
				f.saved(result)
			}}
	})
}

func (f *flagForm) fields(cx *core.Scope, old Flag) []core.Node {
	var fields []core.Node
	if old.Key == "" {
		var types []ui.Option[Type]
		for _, t := range []Type{Boolean, String, Number, JSON} {
			types = append(types, ui.Option[Type]{Value: t, Label: typeText(cx, t), TestID: "type-" + string(t)})
		}
		fields = append(fields, nameField(cx, locales.Key(cx), f.key, ui.Input{AutoFocus: true, Placeholder: "new-checkout", TestID: "flag-key"}),
			kit.Field{Label: locales.Type(cx), Control: ui.Tabs[Type]{Label: locales.Type(cx), Variant: ui.TabsSegmented, Equal: true, Options: types, Value: f.kind.Get, TestID: "flag-type", OnChange: func(t Type) {
				f.kind.Set(t)
				list := starting(t)
				f.fill(Flag{Type: t, Variations: list, Default: list[0].Name})
			}}})
	}
	fields = append(fields, kit.TextField(locales.Description(cx), f.description, ui.Input{MaxLength: MaxDescription, TestID: "flag-description"}),
		kit.Field{Label: locales.Variations(cx), Control: core.VStack(core.Style{Gap: 8},
			core.Each(f.rows.Get, func(r variationRow) int { return r.key }, func(cx *core.Scope, item func() variationRow, index func() int) core.Node {
				return f.row(cx, item, index)
			}),
			ui.Button{Text: locales.AddVariation(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "variation-add", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() {
				f.keys++
				one := variationRow{key: f.keys}
				if f.kind.GetUntracked() == Boolean {
					one.value = "true"
				}
				f.rows.Set(append(slices.Clone(f.rows.GetUntracked()), one))
			}})},
		kit.Field{Label: locales.DefaultVariation(cx), Control: ui.Select[int]{Label: locales.DefaultVariation(cx), Value: f.fallback.Get, OnChange: f.fallback.Set, Style: wide, TestID: "flag-default", OptionsFunc: func() []ui.Option[int] {
			var list []ui.Option[int]
			for _, r := range f.rows.Get() {
				if r.name != "" {
					list = append(list, ui.Option[int]{Value: r.key, Label: r.name, TestID: "default-" + r.name})
				}
			}
			return list
		}}})
	if old.Key == "" {
		fields = append(fields, ui.FormRow{Title: locales.Enabled(cx), Control: ui.Switch{Label: locales.Enabled(cx), Checked: f.enabled.Get, OnChange: f.enabled.Set, TestID: "flag-on"}})
	}
	return fields
}

func (f *flagForm) row(cx *core.Scope, item func() variationRow, index func() int) core.Node {
	key := core.Untracked(cx, item).key
	name := func() string {
		if n := item().name; n != "" {
			return n
		}
		return locales.VariationNo(cx, index()+1)
	}
	badName := func() bool { r := item(); return r.name != "" && (!ValidName(r.name) || f.twice(r)) }
	badValue := func() bool { r := item(); _, ok := fieldValue(f.kind.Get(), r.value); return r.value != "" && !ok }
	label := func() string { return name() + ": " + locales.Value(cx) }
	value := core.Dynamic(func(cx *core.Scope) core.Node {
		in := ui.Input{Value: func() string { return item().value }, OnChange: func(s string) { f.change(key, func(r *variationRow) { r.value = s }) }, LabelFunc: label, Placeholder: locales.Value(cx), NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Invalid: badValue, Style: wide, TestID: "variation-value"}
		switch f.kind.Get() {
		case Boolean:
			return ui.Select[string]{Options: []ui.Option[string]{{Value: "true", Label: "true"}, {Value: "false", Label: "false"}}, Value: in.Value, OnChange: in.OnChange, LabelFunc: label, Style: wide, TestID: in.TestID}
		case JSON:
			in.Multiline, in.Style = true, core.Style{Width: core.Pct(100), FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(72), MaxHeight: core.Pt(240)}
		}
		return in
	})
	end := core.Show{When: func() bool { return f.used(item()) }, Then: func(cx *core.Scope) core.Node {
		return core.Text{Content: locales.InUse(cx), Style: muted}
	}, Else: func(cx *core.Scope) core.Node {
		return ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name()) }, TestID: "variation-remove", OnPress: func() {
			f.rows.Set(slices.DeleteFunc(slices.Clone(f.rows.GetUntracked()), func(r variationRow) bool { return r.key == key }))
		}}
	}}
	named := ui.Input{Value: func() string { return item().name }, OnChange: func(s string) { f.change(key, func(r *variationRow) { r.name = s }) }, LabelFunc: func() string { return locales.VariationNo(cx, index()+1) + ": " + locales.Name(cx) }, Placeholder: locales.Name(cx), MaxLength: MaxName, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Invalid: badName, Style: wide, TestID: "variation-name"}
	rule := core.Show{When: func() bool { return badName() || badValue() }, Then: func(cx *core.Scope) core.Node {
		return core.Text{TestID: "variation-rule", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), ContentFunc: func() string {
			switch {
			case badName() && f.twice(item()):
				return locales.NameTwice(cx)
			case badName():
				return locales.BadName(cx)
			case f.kind.Get() == Number:
				return locales.BadNumber(cx)
			}
			return locales.BadJson(cx)
		}}
	}}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		line := core.Style{Gap: 8, AlignItems: core.AlignCenter}
		if f.kind.Get() == JSON {
			return core.View{TestID: "variation", Style: inset, Children: []core.Node{core.HStack(line, core.VStack(share(1), named), end), value, rule}}
		}
		return core.View{TestID: "variation", Style: inset, Children: []core.Node{core.HStack(line, core.VStack(share(2), named), core.VStack(share(3), value), end), rule}}
	})
}
