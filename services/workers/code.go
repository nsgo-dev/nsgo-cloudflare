package workers

import (
	"bytes"
	"path"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// Past these an editor would color for long what nobody reads: a bundle, or a line of a minified one.
const (
	maxColored     = 1 << 20
	maxColoredLine = 5000
)

// code is the script's code, to read or, while it is edited, to change.
func (s *scriptPage) code(*core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if s.editing.code.Get() != nil {
			return s.codeEditor(cx)
		}
		return s.codeReader(cx)
	})
}

// codeReader shows the script's modules, one at a time.
func (s *scriptPage) codeReader(cx *core.Scope) core.Node {
	return kit.Async[[]Module]{Resource: s.modules, IsEmpty: func(l []Module) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.FileCode, Title: locales.NoCode(cx), TestID: "no-code"},
		Then: func(cx *core.Scope, get func() []Module) core.Node {
			chosen := core.NewSignal(cx, "")
			module := func() Module {
				all := get()
				for _, m := range all {
					if m.Name == chosen.Get() {
						return m
					}
				}
				return all[0]
			}
			options := func() []ui.Option[string] {
				all := get()
				out := make([]ui.Option[string], len(all))
				for i, m := range all {
					out[i] = ui.Option[string]{Value: m.Name, Label: m.Name}
				}
				return out
			}
			save := func() {
				m := core.Untracked(cx, module)
				cx.SaveFile(core.SaveOptions{Name: kit.FileName(path.Base(m.Name), "module"), Data: m.Content}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
			}
			return core.VStack(ui.FillRest,
				kit.Bar(
					ui.Select[string]{OptionsFunc: options, Value: func() string { return module().Name }, OnChange: chosen.Set, Label: locales.Module(cx), Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Width: core.Pt(240)}, TestID: "module"},
					core.Text{ContentFunc: func() string { return kit.Bytes(cx, float64(len(module().Content))) }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, AlignSelf: core.AlignCenter})},
					core.Spacer(),
					core.Show{When: func() bool { return module().IsText() }, Then: func(cx *core.Scope) core.Node {
						return kit.CopyButton(cx, locales.Module(cx), func() string { return string(module().Content) })
					}},
					ui.IconButton{Icon: lucide.Download, Label: locales.Download(cx), OnPress: save, TestID: "download"},
					core.Show{When: func() bool { return editable(get()) }, Then: func(cx *core.Scope) core.Node {
						return ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, Busy: s.task.Busy, OnPress: s.edit, TestID: "edit-code"}
					}},
				),
				core.Show{When: func() bool { return !editable(get()) }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.OneModuleOnly(cx), TestID: "read-only", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}})}
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					m := module()
					if !m.IsText() {
						return kit.Blank{Icon: lucide.Binary, Title: locales.Binary(cx), TestID: "binary"}
					}
					return editor.Editor{DefaultValue: string(m.Content), Language: m.Name, NoHighlighting: !colored(m.Content), ReadOnly: true, Label: m.Name, TestID: "source",
						ScrollBeyondLastLine: -1, Style: ui.FillRest}
				}))
		}}
}

func colored(source []byte) bool {
	if len(source) > maxColored {
		return false
	}
	for line := range bytes.Lines(source) {
		if len(line) > maxColoredLine {
			return false
		}
	}
	return true
}
