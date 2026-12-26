package durableobjects

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects/locales"
)

// draft is what of a console outlives its page: its text, and what of it the object last took.
type draft struct{ sql, ran string }

// draftKey names an object among the view's drafts.
func draftKey(ns Namespace, object Target) string {
	return strings.Join([]string{ns.ID, object.ID, object.Jurisdiction, object.Name}, "\n")
}

// outcome is a statement that ran, and what it answered.
type outcome struct {
	statement string
	Result
}

// console runs what the user writes in the object's database.
type console struct {
	o        *objectPage
	cx       *core.Scope
	task     *kit.Task
	sql      *core.Signal[string]
	selected *core.Signal[bool]
	outcomes *core.Signal[[]outcome]
	shown    *core.Signal[int]
	// refused is why the object ended the last run, whose earlier statements ran.
	refused *core.Signal[error]
	editor  *baseeditor.Ref
	open    *core.Signal[bool]
	// row is the place of the row that the dialog shows, -1 before the first.
	row *core.Signal[int]
}

func newConsole(cx *core.Scope, o *objectPage) *console {
	c := &console{o: o, cx: cx, task: kit.NewTask(cx), sql: core.NewSignal(cx, o.drafts[draftKey(o.ns, o.object)].sql), selected: core.NewSignal(cx, false),
		outcomes: core.NewSignalFunc(cx, []outcome(nil), nil), shown: core.NewSignal(cx, 0), refused: core.NewSignal[error](cx, nil),
		editor: &baseeditor.Ref{}, open: core.NewSignal(cx, false), row: core.NewSignal(cx, -1)}
	return c
}

// write takes the editor's text, which the last error may no longer be about.
func (c *console) write(sql string) {
	c.sql.Set(sql)
	key := draftKey(c.o.ns, c.o.object)
	c.o.drafts[key] = draft{sql: sql, ran: c.o.drafts[key].ran}
	c.refused.Set(nil)
	c.task.Reset()
}

func (c *console) failure() error { return cmp.Or(c.task.Err(), c.refused.Get()) }

func (c *console) render(cx *core.Scope) core.Node {
	c.selected.Set(false)
	box := new(core.Ref)
	// The editor takes the same keys for a new line, so they are the console's while it has the keyboard.
	cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways, FocusWithin: box}, c.run)
	cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, c.run)
	write := core.VStack(ui.FillRest,
		core.View{Ref: box, Style: ui.FillRest.Merge(core.Style{Padding: core.Edges{Top: 6}}), Children: []core.Node{
			editor.Editor{Ref: c.editor, Value: c.sql.Get, OnChange: c.write, Language: "sql", SoftWrap: true, NoFolding: true, ScrollBeyondLastLine: -1, Label: locales.Statement(cx), Placeholder: "SELECT …",
				OnSelectionChange: func([]baseeditor.Selection) { c.selected.Set(strings.TrimSpace(c.editor.SelectedText()) != "") },
				Style:             ui.FillRest, TestID: "sql"},
		}},
		core.Show{When: func() bool { return c.failure() != nil }, Then: c.trouble},
		core.HStack(core.Style{Gap: 8, RowGap: 6, Wrap: core.Wrap, Padding: core.Symmetric(8, kit.Gutter), FlexShrink: core.NoShrink},
			// What the console costs is not to be seen anywhere else, so on a phone's width it takes its own line rather than be cut.
			core.Text{Content: locales.LiveNote(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(160), MinWidth: core.Pt(0)})},
			core.HStack(core.Style{Gap: 8, FlexGrow: 1, JustifyContent: core.JustifyEnd},
				ui.Button{Text: locales.Tables(cx), Icon: lucide.Table2, Variant: ui.ButtonGhost, Disabled: c.task.Busy, OnPress: c.tables, TestID: "tables"},
				ui.Button{TextFunc: func() string {
					if c.selected.Get() {
						return locales.RunSelection(cx)
					}
					return locales.Run(cx)
				}, Icon: lucide.Play, Shortcut: "mod+enter", Busy: c.task.Busy, Disabled: func() bool { return len(d1.Split(c.sql.Get())) == 0 }, OnPress: c.run, TestID: "run"})),
	)
	return core.Group{
		ui.ResizablePanelGroup{Axis: base.Vertical, HandleLabel: locales.ResizeResult(cx), Style: ui.FillRest, Panels: []base.ResizablePanel{
			{Size: func() core.Points { return 220 }, MinSize: 120, Children: []core.Node{write}},
			{MinSize: 120, Children: []core.Node{core.Dynamic(c.results)}},
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			i, r := c.row.Get(), c.now()
			if i < 0 || i >= len(r.Rows) {
				return nil
			}
			return rowInfo(cx, c.open, i, r.Result)
		}),
	}
}

// trouble is why the last run failed, under what was run.
func (c *console) trouble(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleAlert, TestID: "sql-error", Style: core.Style{Direction: core.Row, Gap: 8, Padding: core.Symmetric(8, kit.Gutter), Background: core.ColorDanger.Faded(0.08), FlexShrink: core.NoShrink},
		Children: []core.Node{
			core.Icon{SVGFunc: lucide.CircleAlert, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorDanger, FlexShrink: core.NoShrink}},
			core.Text{ContentFunc: func() string {
				if err := c.failure(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}, Selectable: core.SelectableOn, MaxLines: 4, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorText, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "sql-error-text"},
		}}
}

// tablesSQL lists all that the database has, SQLite's own indexes and the __cf_kv table of the object's key-value methods included.
const tablesSQL = "SELECT name, type, sql FROM sqlite_master ORDER BY name"

func (c *console) tables() { c.send([]string{tablesSQL}, "") }

// run runs the selected text, or all of it without a selection, after asking about statements that a slip of the hand would make costly.
func (c *console) run() {
	if core.Untracked(c.cx, c.task.Busy) {
		return
	}
	text := c.sql.GetUntracked()
	if part := c.editor.SelectedText(); strings.TrimSpace(part) != "" {
		text = part
	}
	var statements, risks []string
	for _, s := range d1.Split(text) {
		statements = append(statements, s.Text)
		switch s.Risk {
		case d1.RiskAllRows:
			risks = append(risks, locales.RiskAllRows(c.cx, oneLine(s.Text, 120)))
		case d1.RiskDrop:
			risks = append(risks, locales.RiskDrop(c.cx, oneLine(s.Text, 120)))
		}
	}
	if len(statements) == 0 {
		return
	}
	if len(risks) == 0 {
		c.send(statements, text)
		return
	}
	const listed = 6
	if len(risks) > listed {
		risks = append(risks[:listed:listed], "…")
	}
	c.o.confirm.Ask(locales.RiskTitle(c.cx, len(risks)), strings.Join(risks, "\n"), locales.Run(c.cx), func(context.Context) error { return nil }, func() { c.send(statements, text) })
}

// send runs statements, which are the console's text unless that is empty.
func (c *console) send(statements []string, text string) {
	in := make([]Statement, len(statements))
	for i, s := range statements {
		in[i].SQL = s
	}
	c.refused.Set(nil)
	var results []Result
	var refused *QueryError
	c.task.RunQuiet(func(ctx context.Context) (err error) {
		results, err = c.o.client.Query(ctx, c.o.AccountID, c.o.ns.ID, c.o.object, in...)
		if errors.As(err, &refused) {
			return nil
		}
		if err != nil {
			// The rows of the run before are no answer to this one.
			c.cx.Post(func() { c.outcomes.Set(nil) })
		}
		return err
	}, func() {
		out := make([]outcome, len(results))
		for i, r := range results {
			out[i].Result = r
			if i < len(statements) {
				out[i].statement = statements[i]
			}
		}
		c.shown.Set(max(0, len(out)-1))
		c.outcomes.Set(out)
		if refused != nil {
			c.refused.Set(refused)
			return
		}
		if key := draftKey(c.o.ns, c.o.object); text != "" {
			c.o.drafts[key] = draft{sql: c.o.drafts[key].sql, ran: text}
		}
	})
}

// now is the outcome that shows.
func (c *console) now() outcome {
	all := c.outcomes.Get()
	if i := c.shown.Get(); i < len(all) {
		return all[i]
	}
	return outcome{}
}

// results is what the last run answered: each statement's rows, one at a time, with what they took.
func (c *console) results(cx *core.Scope) core.Node {
	all := c.outcomes.Get()
	if len(all) == 0 {
		return core.Show{When: func() bool { return c.failure() == nil }, Then: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.SquareTerminal, Title: locales.NoResults(cx), TestID: "no-results"}
		}}
	}
	var head []core.Node
	if len(all) > 1 {
		options := make([]ui.Option[int], len(all))
		for i, o := range all {
			options[i] = ui.Option[int]{Value: i, Label: strconv.Itoa(i+1) + ". " + oneLine(o.statement, 60)}
		}
		head = append(head, ui.Select[int]{Options: options, Value: c.shown.Get, OnChange: c.shown.Set, Label: locales.Result(cx), TestID: "result",
			Style: core.Style{Width: core.Pt(240), FlexShrink: core.Shrink(1), MinWidth: core.Pt(100)}})
	}
	csv := func() string {
		var b bytes.Buffer
		// Nothing fails to be written to memory.
		_ = core.Untracked(cx, c.now).WriteCSV(&b)
		return b.String()
	}
	head = append(head,
		core.Text{ContentFunc: func() string {
			o := c.now()
			text := locales.Usage(cx, kit.Count(cx, float64(o.RowsRead)), kit.Count(cx, float64(o.RowsWritten)))
			if len(o.Columns) > 0 {
				text = locales.RowCount(cx, len(o.Rows)) + " · " + text
			}
			return text
		}, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "usage"},
		core.Spacer(),
		core.Show{When: func() bool { return len(c.now().Columns) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 4, FlexShrink: core.NoShrink},
				ui.IconButton{Icon: lucide.Copy, Label: locales.CopyCsv(cx), TestID: "copy-csv", OnPress: func() {
					cx.SetClipboard(csv())
					kit.Notify(cx, locales.Copied(cx))
				}},
				ui.IconButton{Icon: lucide.Download, Label: locales.SaveCsv(cx), TestID: "save-csv", OnPress: func() {
					cx.SaveFile(core.SaveOptions{Name: fileName(c.o.object) + ".csv", Data: []byte(csv())}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
				}})
		}})
	return core.VStack(ui.FillRest,
		core.HStack(core.Style{Gap: 10, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink}, head...),
		core.Dynamic(func(cx *core.Scope) core.Node {
			o := c.now()
			if len(o.Columns) == 0 {
				return kit.Blank{Icon: lucide.CircleCheck, Title: locales.Done(cx), TestID: "done"}
			}
			return grid{Result: o.Result, open: func(i int) {
				c.row.Set(i)
				c.open.Set(true)
			}}
		}))
}

// oneLine is s without its line breaks, cut to length characters.
func oneLine(s string, length int) string {
	s, cut := cutText(s, length)
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	if cut {
		s += "…"
	}
	return s
}

// cutText is the first length characters of s, and whether it had more.
func cutText(s string, length int) (string, bool) {
	if len(s) <= length {
		return s, false
	}
	n := 0
	for i := range s {
		if n == length {
			return s[:i], true
		}
		n++
	}
	return s, false
}

// rowInfo is a dialog with a row whole, each value under its column.
func rowInfo(cx *core.Scope, open *core.Signal[bool], i int, r Result) core.Node {
	// Far past what anyone reads there, and short of what stalls a text.
	const longest = 64 << 10
	rows := make([]core.Node, len(r.Columns))
	for j, name := range r.Columns {
		cell := r.Rows[i][j]
		text, cut := cutText(Text(cell), longest)
		if cut {
			text += "…"
		}
		head := []core.Node{core.Text{Content: name, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, core.Spacer()}
		style := core.Style{Color: core.ColorText}
		if cell == nil {
			text, style = "NULL", nullStyle
		} else {
			head = append(head, kit.CopyButton(cx, name, func() string { return Text(cell) }))
		}
		rows[j] = core.VStack(core.Style{}, core.HStack(core.Style{Gap: 4, MinHeight: core.Pt(28)}, head...),
			core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(style), TestID: "value-" + name})
	}
	return kit.Info{Open: open, Title: locales.Row(cx, kit.Count(cx, float64(i+1))), TestID: "row-info", Children: []core.Node{core.VStack(core.Style{Gap: 14}, rows...)}}
}

// columnKey names a column by its place, since a statement may answer two of one name.
func columnKey(i int) string { return "c" + strconv.Itoa(i) }

// isNumbers reports whether column i of r holds numbers alone, as far as its first rows tell.
func isNumbers(r Result, i int) bool {
	rows := r.Rows[:min(len(r.Rows), 50)]
	return len(rows) > 0 && !slices.ContainsFunc(rows, func(row []any) bool { return row[i] != nil && !isNumber(row[i]) })
}
