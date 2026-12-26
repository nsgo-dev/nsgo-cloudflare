package kit

import (
	"bytes"
	"cmp"
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
)

// ExportItem is a menu's item that saves a list as name with ".csv": columns are the file's titles, and cells what each has for an item. items are those the page's filter leaves of what list loaded, which is all there are. It waits for a list that is loading or could not be read again. No cell is a secret.
func ExportItem[L, T any](cx *core.Scope, name string, list *core.Resource[L], columns []string, items func() []T, cells func(T) []string) ui.MenuItem {
	return ui.MenuItem{Text: locales.ExportCsv(cx), Icon: exportIcon, TestID: "export-csv", Disabled: func() bool { return list.State() != core.ResourceReady || len(items()) == 0 }, OnSelect: func() {
		saveCSV(cx, name, columns, core.Untracked(cx, items), cells)
	}}
}

func saveCSV[T any](cx *core.Scope, name string, columns []string, items []T, cells func(T) []string) {
	var file bytes.Buffer
	err := sheet.Write(&file, columns, func(yield func([]string) bool) {
		for _, item := range items {
			if !yield(cells(item)) {
				return
			}
		}
	})
	if err != nil {
		Fail(cx, err)
		return
	}
	cx.SaveFile(core.SaveOptions{Name: FileName(name, "export") + ".csv", MIME: "text/csv", Data: file.Bytes()}, func(_ bool, _ string, err error) { Fail(cx, err) })
}

// Export saves a list as CSV that comes in pages, all of which it reads first. As a node it says how far that is, with a button to stop.
type Export[T any] struct {
	cx   *core.Scope
	task *Task
	read *core.Signal[int]
}

// NewExport returns an export that goes on for as long as cx, whichever page shows. Leaving cx while it does is asked about.
func NewExport[T any](cx *core.Scope) *Export[T] {
	e := &Export[T]{cx: cx, task: NewTask(cx), read: core.NewSignal(cx, 0)}
	Hold(cx, e.task.Busy)
	return e
}

// Item is a menu's item that starts the export, as ExportItem is. read returns all the items, and has heard hear of how many there are so far.
func (e *Export[T]) Item(cx *core.Scope, disabled func() bool, name func() string, columns []string, read func() func(ctx context.Context, heard func(n int)) ([]T, error), cells func(T) []string) ui.MenuItem {
	return ui.MenuItem{Text: locales.ExportCsv(cx), Icon: exportIcon, TestID: "export-csv", Disabled: func() bool { return e.task.Busy() || disabled() }, OnSelect: func() {
		e.read.Set(0)
		var all []T
		file, work := core.Untracked(cx, name), core.Untracked(cx, read)
		e.task.Ends = TellEnd(e.cx, Exporting, func() string { return file })
		e.task.Run(func(ctx context.Context) (err error) {
			all, err = work(ctx, func(n int) {
				e.cx.Post(func() {
					if ctx.Err() == nil {
						e.read.Set(n)
					}
				})
			})
			// What was read after a stop is no longer wanted.
			return cmp.Or(err, ctx.Err())
		}, func() { saveCSV(e.cx, file, columns, all, cells) })
	}}
}

// Render implements core.Node.
func (e *Export[T]) Render(*core.Scope) core.Node {
	return core.Show{When: e.task.Busy, Then: func(cx *core.Scope) core.Node {
		return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(6, Gutter), PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}, Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, Background: ui.ColorInset, FlexShrink: core.NoShrink},
			ui.Spinner{Size: 14},
			core.View{Role: core.RoleStatus, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, TestID: "exporting", Children: []core.Node{
				core.Text{ContentFunc: func() string { return locales.Exported(cx, e.read.Get()) }, MaxLines: 1, Style: ui.TypeBody}}},
			ui.Button{Text: locales.Stop(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, OnPress: func() { e.task.Stop() }, TestID: "export-stop"})
	}}
}
