package workersai

import (
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
)

// aside is the model's settings over what the catalogue says of it.
func (p *playground) aside(cx *core.Scope, schema Schema, use Use) []core.Node {
	var out []core.Node
	if fields := p.settings(cx, schema, use); len(fields) > 0 {
		out = append(out, core.VStack(core.Style{Gap: 12}, fields...))
	}
	return append(out, p.about(cx))
}

// settings are the fields the model takes besides the prompt. A field left empty shows what the model then uses, where its schema says.
func (p *playground) settings(cx *core.Scope, schema Schema, use Use) []core.Node {
	field := func(label, name, id string, value *core.Signal[string]) core.Node {
		f := schema.Fields[name]
		in := ui.Input{Placeholder: f.Default, KeyboardType: core.KeyboardDecimal, TestID: id, Style: core.Style{Width: core.Pct(100)}, Invalid: func() bool { return !f.fits(name, value.Get()) }}
		if f.Max > 0 {
			label = locales.UpTo(cx, label, strconv.FormatFloat(f.Max, 'f', -1, 64))
		}
		text := kit.TextField(label, value, in)
		text.Rule = locales.WholeRule(cx)
		if name == "temperature" {
			text.Rule = locales.NumberRule(cx)
		}
		return text
	}
	pair := func(a, b core.Node) core.Node {
		half := core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
		return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignEnd}, core.VStack(half, a), core.VStack(half, b))
	}
	switch use {
	case UseChat:
		most := kit.TextField(locales.MaxTokens(cx), p.maxTokens, ui.Input{KeyboardType: core.KeyboardNumber, TestID: "max-tokens", Placeholder: schema.Fields["max_tokens"].Default, Invalid: func() bool { _, ok := whole(p.maxTokens.Get()); return !ok }})
		most.Rule = locales.WholeRule(cx)
		return []core.Node{
			kit.TextField(locales.System(cx), p.system, ui.Input{Multiline: true, TestID: "system", Style: core.Style{Width: core.Pct(100), Height: core.Pt(84)}}),
			field(locales.Temperature(cx), "temperature", "temperature", p.temperature),
			most,
		}
	case UseImage:
		form := schema.Takes("multipart")
		var out []core.Node
		if schema.Takes("negative_prompt") {
			out = append(out, kit.TextField(locales.Without(cx), p.without, ui.Input{TestID: "without"}))
		}
		if form || schema.Takes("width") {
			out = append(out, pair(field(locales.Width(cx), "width", "width", p.imageWidth), field(locales.Height(cx), "height", "height", p.imageHeight)))
		}
		var last []core.Node
		if name := schema.stepsField(); name != "" {
			last = append(last, field(locales.Steps(cx), name, "steps", p.steps))
		}
		if form || schema.Takes("seed") {
			last = append(last, field(locales.Seed(cx), "seed", "seed", p.seed))
		}
		if len(last) == 2 {
			return append(out, pair(last[0], last[1]))
		}
		return append(out, last...)
	case UseSummarize:
		return []core.Node{field(locales.MaxTokens(cx), "max_length", "max-length", p.limit)}
	case UseSpeak:
		return p.voices(cx, schema)
	case UseTranscribe:
		if schema.audioInJSON() && schema.Takes("language") {
			return []core.Node{kit.TextField(locales.Language(cx), p.language, ui.Input{Placeholder: locales.Automatic(cx), TestID: "language"})}
		}
	}
	return nil
}

// fits reports whether text is a value the setting called name can have: a number within the most the model takes, or nothing.
func (f Field) fits(name, text string) bool {
	if name == "temperature" {
		n, ok := decimal(text)
		return ok && (n == nil || f.Max == 0 || *n <= f.Max)
	}
	n, ok := whole(text)
	return ok && (f.Max == 0 || float64(n) <= f.Max)
}

// about is what the catalogue says of the model.
func (p *playground) about(cx *core.Scope) core.Node {
	m := p.model
	// The name is whole here, since programs need it exactly.
	nodes := []core.Node{core.HStack(core.Style{Gap: 4},
		core.Text{Content: m.Name, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "model-name"},
		kit.CopyButton(cx, locales.Model(cx), func() string { return m.Name }))}
	var badges []core.Node
	if m.Description != "" {
		nodes = append(nodes, core.Text{Content: m.Description, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})})
	}
	for _, s := range skills(cx, m) {
		badges = append(badges, ui.Badge{Text: s})
	}
	if len(badges) > 0 {
		nodes = append(nodes, core.HStack(core.Style{Gap: 6, Wrap: core.Wrap}, badges...))
	}
	value := func(title, text string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return text }}
	}
	rows := []core.Node{value(locales.Task(cx), taskName(cx, m.Task))}
	if m.ContextWindow > 0 {
		rows = append(rows, value(locales.Context(cx), locales.TokenCount(cx, m.ContextWindow)))
	}
	if m.Dimensions > 0 {
		rows = append(rows, value(locales.DimensionsTitle(cx), kit.Count(cx, float64(m.Dimensions))))
	}
	if !m.Created.IsZero() {
		rows = append(rows, value(locales.Added(cx), i18n.FormatDate(cx.Env().Language(), m.Created, i18n.DateOptions{Skeleton: "yMMMd"})))
	}
	nodes = append(nodes, ui.FormSection{Children: rows})
	if len(m.Prices) > 0 {
		prices := make([]core.Node, len(m.Prices))
		for i, price := range m.Prices {
			prices[i] = value(sentence(unitName(cx, price.Unit)), amount(price))
		}
		nodes = append(nodes, ui.FormSection{Title: locales.Price(cx), Children: prices})
	}
	if m.Languages != "" {
		nodes = append(nodes, core.VStack(core.Style{Gap: 4}, core.Text{Content: locales.Languages(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}, core.Text{Content: m.Languages, Style: ui.TypeBody}))
	}
	var links []core.Node
	if m.Info != "" {
		links = append(links, ui.Link{Text: locales.Info(cx), Href: m.Info})
	}
	if m.Terms != "" {
		links = append(links, ui.Link{Text: locales.Terms(cx), Href: m.Terms})
	}
	if len(links) > 0 {
		nodes = append(nodes, core.HStack(core.Style{Gap: 16, Wrap: core.Wrap}, links...))
	}
	return core.VStack(core.Style{Gap: 14}, nodes...)
}

// sentence is text with a capital first letter, for a row's title.
func sentence(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(r)) + text[size:]
}
