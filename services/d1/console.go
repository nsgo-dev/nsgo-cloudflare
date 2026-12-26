package d1

import (
	"bytes"
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// outcome is a statement that ran, and what it answered.
type outcome struct {
	statement string
	Result
}

// draft is what of a console outlives its page.
type draft struct {
	sql     string
	history []string
}

// console runs what the user writes. Its results last as long as the database's page, its text and history as long as the view.
type console struct {
	page     *databasePage
	cx       *core.Scope
	task     *kit.Task
	sql      *core.Signal[string]
	selected *core.Signal[bool]
	outcomes *core.Signal[[]outcome]
	shown    *core.Signal[int]
	history  *core.Signal[[]string]
	marks    *core.Signal[[]baseeditor.Diagnostic]
	editor   *baseeditor.Ref
	open     *core.Signal[bool]
	// row is the place of the row that the dialog shows, -1 before the first.
	row *core.Signal[int]
}

func newConsole(cx *core.Scope, d *databasePage) *console {
	kept := d.kept[d.db.ID]
	c := &console{page: d, cx: cx, task: kit.NewTask(cx), sql: core.NewSignal(cx, kept.sql), selected: core.NewSignal(cx, false),
		outcomes: core.NewSignalFunc(cx, []outcome(nil), nil), shown: core.NewSignal(cx, 0), history: core.NewSignalFunc(cx, kept.history, nil),
		marks: core.NewSignalFunc(cx, []baseeditor.Diagnostic(nil), nil), editor: &baseeditor.Ref{}, open: core.NewSignal(cx, false), row: core.NewSignal(cx, -1)}
	cx.Effect(func() { d.kept[d.db.ID] = draft{sql: c.sql.Get(), history: c.history.Get()} })
	return c
}

// remember puts sql first in the history.
func (c *console) remember(sql string) {
	past := slices.DeleteFunc(slices.Clone(c.history.GetUntracked()), func(s string) bool { return s == sql })
	c.history.Set(append([]string{sql}, past[:min(len(past), recentLimit-1)]...))
}

// put writes sql in the place of the console's text, which goes to the history unless it is there.
func (c *console) put(sql string) {
	if old := c.sql.GetUntracked(); strings.TrimSpace(old) != "" && old != sql && !slices.Contains(c.history.GetUntracked(), old) {
		c.remember(old)
	}
	c.write(sql)
}

func (c *console) render(cx *core.Scope) core.Node {
	c.selected.Set(false)
	box := new(core.Ref)
	// The editor takes the same keys for a new line, so they are the console's while it has the keyboard.
	cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways, FocusWithin: box}, c.run)
	cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, c.run)
	write := core.VStack(ui.FillRest,
		core.View{Ref: box, Style: ui.FillRest.Merge(core.Style{Padding: core.Edges{Top: 6}}), Children: []core.Node{
			editor.Editor{Ref: c.editor, Value: c.sql.Get, OnChange: c.write, Language: "sql", SoftWrap: true, NoFolding: true, ScrollBeyondLastLine: -1, Label: locales.Statement(cx), Placeholder: "SELECT …",
				Diagnostics: c.marks.Get, OnSelectionChange: func([]baseeditor.Selection) { c.selected.Set(strings.TrimSpace(c.editor.SelectedText()) != "") },
				Style: ui.FillRest, TestID: "sql"},
		}},
		core.Show{When: func() bool { return c.task.Err() != nil }, Then: c.failure},
		core.HStack(core.Style{Gap: 8, Padding: core.Symmetric(8, kit.Gutter), FlexShrink: core.NoShrink}, core.Spacer(), c.recent(cx),
			ui.Button{TextFunc: func() string {
				if c.selected.Get() {
					return locales.RunSelection(cx)
				}
				return locales.Run(cx)
			}, Icon: lucide.Play, Shortcut: "mod+enter", Busy: c.task.Busy, Disabled: func() bool { return len(Split(c.sql.Get())) == 0 }, OnPress: c.run, TestID: "run"}),
	)
	return core.Group{
		ui.ResizablePanelGroup{Axis: base.Vertical, HandleLabel: locales.ResizeResult(cx), Style: ui.FillRest.Merge(core.Style{Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}), Panels: []base.ResizablePanel{
			{Size: func() core.Points { return 220 }, MinSize: 120, Children: []core.Node{write}},
			{MinSize: 120, Children: []core.Node{core.Dynamic(c.results)}},
		}},
		c.rowDialog(cx),
	}
}

// write takes the editor's text, which the last error may no longer be about.
func (c *console) write(sql string) {
	c.sql.Set(sql)
	c.marks.Set(nil)
	c.task.Reset()
}

// failure is why the last run failed, under what was run.
func (c *console) failure(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleAlert, TestID: "sql-error", Style: core.Style{Direction: core.Row, Gap: 8, Padding: core.Symmetric(8, kit.Gutter), Background: ui.Alpha(core.ColorDanger, 0.08), FlexShrink: core.NoShrink},
		Children: []core.Node{
			core.Icon{SVGFunc: lucide.CircleAlert, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorDanger, FlexShrink: core.NoShrink}},
			core.Text{ContentFunc: func() string {
				if err := c.task.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}, Selectable: core.SelectableOn, MaxLines: 4, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorText, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "sql-error-text"},
		}}
}

// recentLimit is how many statements the history keeps.
const recentLimit = 30

// recent is the menu of what ran, and of what put replaced before it did, the last first.
func (c *console) recent(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return core.Show{When: func() bool { return len(c.history.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.History(cx), TestID: "history", MaxHeight: 360,
			Trigger: ui.Button{Icon: lucide.Clock, Label: locales.History(cx), Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd,
			Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				var items core.Group
				for _, sql := range c.history.Get() {
					items = append(items, ui.MenuItem{Text: oneLine(sql, 60), OnSelect: func() { c.put(sql) }})
				}
				return items
			})}}
	}}
}

// run runs the selected text, or all of it without a selection, after asking about statements that a slip of the hand would make costly.
func (c *console) run() {
	if c.task.Busy() {
		return
	}
	text, from := c.sql.GetUntracked(), 0
	if part := c.editor.SelectedText(); strings.TrimSpace(part) != "" {
		if s := c.editor.Selections(); len(s) == 1 {
			// The selection may have been made backwards.
			from = min(c.editor.PositionToOffset(s[0].Anchor), c.editor.PositionToOffset(s[0].Head))
		}
		text = part
	}
	statements := Split(text)
	if len(statements) == 0 {
		return
	}
	var risks []string
	for _, s := range statements {
		switch s.Risk {
		case RiskAllRows:
			risks = append(risks, locales.RiskAllRows(c.cx, oneLine(s.Text, 120)))
		case RiskDrop:
			risks = append(risks, locales.RiskDrop(c.cx, oneLine(s.Text, 120)))
		}
	}
	send := func() { c.send(text, from, statements) }
	if len(risks) == 0 {
		send()
		return
	}
	const listed = 6
	if len(risks) > listed {
		risks = append(risks[:listed:listed], "…")
	}
	c.page.confirm.Ask(locales.RiskTitle(c.cx, len(risks)), strings.Join(risks, "\n"), locales.Run(c.cx), func(context.Context) error { return nil }, send)
}

// send runs text, whose statements are statements and which starts from UTF-16 units into the editor's.
func (c *console) send(text string, from int, statements []Statement) {
	c.remember(text)
	c.marks.Set(nil)
	d := c.page
	var results []Result
	c.task.RunQuiet(func(ctx context.Context) (err error) {
		results, err = d.client.Script(ctx, d.AccountID, d.db.ID, text)
		if err != nil {
			c.cx.Post(func() {
				c.outcomes.Set(nil)
				c.mark(err, text, from, statements)
			})
		}
		return err
	}, func() {
		out := make([]outcome, len(results))
		changed := false
		for i, r := range results {
			out[i] = outcome{Result: r}
			if len(results) == len(statements) {
				out[i].statement = statements[i].Text
			}
			changed = changed || r.Meta.ChangedDB
		}
		c.shown.Set(max(0, len(out)-1))
		c.outcomes.Set(out)
		if changed {
			d.reload()
		}
	})
}

var errorOffset = regexp.MustCompile(` at offset (\d+)`)

// mark underlines the word that D1's error names by its place, which counts from the statement's start: with several statements it does not say in which.
func (c *console) mark(err error, text string, from int, statements []Statement) {
	m := errorOffset.FindStringSubmatch(err.Error())
	if m == nil || len(statements) != 1 {
		return
	}
	n, numErr := strconv.Atoi(m[1])
	at := statements[0].Start + n
	if numErr != nil || at >= len(text) {
		return
	}
	end := at + 1
	if t, ok := next(text, at); ok && t.start == at {
		end = t.end
	}
	place := func(offset int) baseeditor.Position {
		return c.editor.OffsetToPosition(from + len(utf16.Encode([]rune(text[:offset]))))
	}
	c.marks.Set([]baseeditor.Diagnostic{{Range: baseeditor.Range{Start: place(at), End: place(end)}, Severity: baseeditor.SeverityError, Message: err.Error()}})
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
		return core.Show{When: func() bool { return c.task.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.SquareTerminal, Title: locales.NoResults(cx), TestID: "no-results"}
		}}
	}
	var head []core.Node
	if len(all) > 1 {
		options := make([]ui.Option[int], len(all))
		for i, o := range all {
			options[i] = ui.Option[int]{Value: i, Label: locales.ResultN(cx, strconv.Itoa(i+1), oneLine(o.statement, 60))}
		}
		head = append(head, ui.Select[int]{Options: options, Value: c.shown.Get, OnChange: c.shown.Set, Label: locales.Result(cx), TestID: "result",
			Style: core.Style{Width: core.Pt(240), FlexShrink: core.Shrink(1), MinWidth: core.Pt(100)}})
	}
	rows := func() bool { return len(c.now().Columns) > 0 }
	head = append(head, core.Text{ContentFunc: func() string {
		o := c.now()
		text := usage(cx, o.Meta)
		if len(o.Columns) > 0 {
			text = locales.RowCount(cx, len(o.Rows)) + " · " + text
		}
		return text
	}, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "usage"},
		core.Spacer(),
		core.Show{When: rows, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 4, FlexShrink: core.NoShrink},
				ui.IconButton{Icon: lucide.Copy, Label: locales.CopyCsv(cx), OnPress: func() {
					cx.SetClipboard(c.csv())
					kit.Notify(cx, locales.Copied(cx))
				}, TestID: "copy-csv"},
				ui.IconButton{Icon: lucide.Download, Label: locales.SaveCsv(cx), OnPress: func() {
					cx.SaveFile(core.SaveOptions{Name: kit.FileName(c.page.db.Name, "database") + ".csv", Data: []byte(c.csv())}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
				}, TestID: "save-csv"})
		}})
	return core.VStack(ui.FillRest,
		core.HStack(core.Style{Gap: 10, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink}, head...),
		core.Dynamic(func(cx *core.Scope) core.Node {
			o := c.now()
			if len(o.Columns) == 0 {
				return kit.Blank{Icon: lucide.CircleCheck, Title: locales.Changed(cx, int(o.Meta.Changes)), TestID: "changed"}
			}
			rows := grid{label: locales.Result(cx), testID: "result-grid", columns: resultColumns(o.Columns), rows: func() [][]Value { return o.Rows }, open: func(i int) {
				c.row.Set(i)
				c.open.Set(true)
			}}
			column := o.rounded()
			if column < 0 {
				return rows
			}
			return core.VStack(ui.FillRest, core.Text{Content: locales.RoundedNote(cx, QuoteIdent(o.Columns[column])), Role: core.RoleStatus, Selectable: core.SelectableOn, TestID: "rounded",
				Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(6, kit.Gutter), FlexShrink: core.NoShrink})}, rows)
		}))
}

func resultColumns(names []string) []gridColumn {
	columns := make([]gridColumn, len(names))
	for i, name := range names {
		columns[i].name = name
	}
	return columns
}

// usage is what a statement read and wrote, and how long it took inside the database.
func usage(cx *core.Scope, m Meta) string {
	return locales.Usage(cx, kit.Count(cx, float64(m.RowsRead)), kit.Count(cx, float64(m.RowsWritten)), milliseconds(cx, float64(m.Duration)/float64(time.Millisecond)))
}

// milliseconds writes a time inside the database, whose parts of a millisecond count while it is short.
func milliseconds(cx *core.Scope, ms float64) string {
	scale := 100.0
	if ms >= 10 {
		scale = 1
	}
	return i18n.FormatUnit(cx.Env().Language(), math.Round(ms*scale)/scale, "millisecond", i18n.ShortWidth)
}

// rounded is the place of the first column with an integer whose digits D1 may have lost, -1 without one.
func (o outcome) rounded() int {
	for i := range o.Columns {
		if slices.ContainsFunc(o.Rows, func(row []Value) bool { return row[i].Rounded }) {
			return i
		}
	}
	return -1
}

func (c *console) csv() string {
	var b bytes.Buffer
	// Nothing fails to be written to memory.
	_ = core.Untracked(c.cx, c.now).WriteCSV(&b)
	return b.String()
}

// rowDialog shows a result's row whole.
func (c *console) rowDialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		i, o := c.row.Get(), c.now()
		if i < 0 || i >= len(o.Rows) {
			return nil
		}
		return rowInfo(cx, c.open, i, resultColumns(o.Columns), o.Rows[i], nil)
	})
}
