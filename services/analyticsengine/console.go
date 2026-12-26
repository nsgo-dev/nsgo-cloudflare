package analyticsengine

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine/locales"
)

// console runs what the user writes, and starts with the last data points of a dataset.
type console struct {
	*page
	cx       *core.Scope
	dataset  string
	task     *kit.Task
	sql      *core.Signal[string]
	selected *core.Signal[bool]
	// result is what the last run answered, nil before there is one.
	result *core.Signal[*Result]
	editor *baseeditor.Ref
	open   *core.Signal[bool]
	// row is the place of the row that the dialog shows, -1 before the first.
	row *core.Signal[int]
}

var ordinaryName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// tableName is a dataset as SQL names it: a Worker's binding can call one "my-dataset", which without quotes is a subtraction.
func tableName(dataset string) string {
	if ordinaryName.MatchString(dataset) {
		return dataset
	}
	return `"` + strings.ReplaceAll(dataset, `"`, `""`) + `"`
}

// The queries a dataset's page offers. One stored data point stands for as many as _sample_interval says, since the engine samples what it gets too much of.
func latest(dataset string) string {
	return "SELECT *\nFROM " + tableName(dataset) + "\nWHERE timestamp > NOW() - INTERVAL '1' DAY\nORDER BY timestamp DESC\nLIMIT 100"
}

func perHour(dataset string) string {
	return "SELECT\n  toStartOfInterval(timestamp, INTERVAL '1' HOUR) AS hour,\n  SUM(_sample_interval) AS points\nFROM " + tableName(dataset) + "\nWHERE timestamp > NOW() - INTERVAL '1' DAY\nGROUP BY hour\nORDER BY hour DESC"
}

func perIndex(dataset string) string {
	return "SELECT\n  index1,\n  SUM(_sample_interval) AS points\nFROM " + tableName(dataset) + "\nWHERE timestamp > NOW() - INTERVAL '7' DAY\nGROUP BY index1\nORDER BY points DESC\nLIMIT 100"
}

func newConsole(cx *core.Scope, p *page, dataset string) *console {
	kept, again := p.drafts[dataset]
	if !again {
		kept = draft{sql: latest(dataset), ran: latest(dataset)}
		p.drafts[dataset] = kept
	}
	c := &console{page: p, cx: cx, dataset: dataset, task: kit.NewTask(cx), sql: core.NewSignal(cx, kept.sql), selected: core.NewSignal(cx, false),
		result: core.NewSignal[*Result](cx, nil), editor: &baseeditor.Ref{}, open: core.NewSignal(cx, false), row: core.NewSignal(cx, -1)}
	if !again {
		c.send(kept.sql)
	}
	return c
}

func (c *console) screen(cx *core.Scope) base.NavPage {
	return kit.Page{Title: c.dataset, Back: func() { c.nav.Pop(1) }, TestID: "dataset-page", Body: c.body(cx), Actions: []core.Node{kit.DashboardMenu(cx, kit.DashDatasets.In(c.AccountID))}}.Screen(cx)
}

// write takes the editor's text, which the last error may no longer be about.
func (c *console) write(sql string) {
	c.sql.Set(sql)
	c.drafts[c.dataset] = draft{sql: sql, ran: c.drafts[c.dataset].ran}
	if c.task.Err() != nil {
		c.task.Reset()
	}
}

func (c *console) body(cx *core.Scope) core.Node {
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
		core.Show{When: func() bool { return c.task.Err() != nil }, Then: c.trouble},
		core.HStack(core.Style{Gap: 8, Padding: core.Symmetric(8, kit.Gutter), FlexShrink: core.NoShrink}, core.Spacer(), c.queries(cx),
			ui.Button{TextFunc: func() string {
				if c.selected.Get() {
					return locales.RunSelection(cx)
				}
				return locales.Run(cx)
			}, Icon: lucide.Play, Shortcut: "mod+enter", Busy: c.task.Busy, Disabled: func() bool { return strings.TrimSpace(c.sql.Get()) == "" }, OnPress: c.run, TestID: "run"}),
	)
	return core.Group{
		ui.ResizablePanelGroup{Axis: base.Vertical, Style: ui.FillRest, Panels: []base.ResizablePanel{
			{Size: func() core.Points { return 220 }, MinSize: 120, Children: []core.Node{write}},
			{MinSize: 120, Children: []core.Node{core.Dynamic(c.answer)}},
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			i, r := c.row.Get(), c.result.Get()
			if r == nil || i < 0 || i >= len(r.Rows) {
				return nil
			}
			return rowInfo(cx, c.open, i, *r)
		}),
	}
}

// trouble is why the last run failed, under what was run.
func (c *console) trouble(cx *core.Scope) core.Node {
	return core.View{Role: core.RoleAlert, TestID: "sql-error", Style: core.Style{Direction: core.Row, Gap: 8, Padding: core.Symmetric(8, kit.Gutter), Background: core.ColorDanger.Faded(0.08), FlexShrink: core.NoShrink},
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

// recentLimit is how many queries the history keeps.
const recentLimit = 20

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

// queries is the menu of examples, which run at once, and of what ran before.
func (c *console) queries(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	example := func(text, sql, id string) core.Node {
		// One pressed while a query runs would only take the text's place.
		return ui.MenuItem{Text: text, TestID: id, Disabled: c.task.Busy, OnSelect: func() {
			c.put(sql)
			c.send(sql)
		}}
	}
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.Queries(cx), TestID: "queries", MaxHeight: 360,
		Trigger: ui.Button{Text: locales.Queries(cx), Icon: lucide.Clock, Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: []core.Node{
			ui.MenuLabel{Text: locales.Examples(cx)},
			example(locales.Latest(cx), latest(c.dataset), "latest"), example(locales.PerHour(cx), perHour(c.dataset), "per-hour"), example(locales.PerIndex(cx), perIndex(c.dataset), "per-index"),
			core.Dynamic(func(cx *core.Scope) core.Node {
				past := c.history.Get()
				if len(past) == 0 {
					return nil
				}
				items := core.Group{ui.MenuSeparator{}, ui.MenuLabel{Text: locales.Recent(cx)}}
				for _, sql := range past {
					items = append(items, ui.MenuItem{Text: oneLine(sql, 60), OnSelect: func() { c.put(sql) }})
				}
				return items
			}),
		}}
}

// run runs the selected text, or all of it without a selection.
func (c *console) run() {
	sql := c.sql.GetUntracked()
	if part := c.editor.SelectedText(); strings.TrimSpace(part) != "" {
		sql = part
	}
	c.send(sql)
}

func (c *console) send(sql string) {
	if core.Untracked(c.cx, c.task.Busy) || strings.TrimSpace(sql) == "" {
		return
	}
	c.remember(sql)
	var result Result
	c.task.RunQuiet(func(ctx context.Context) (err error) {
		result, err = c.client.Query(ctx, c.AccountID, sql)
		if err != nil {
			// The rows of the run before are no answer to this one.
			c.cx.Post(func() { c.result.Set(nil) })
		}
		return err
	}, func() {
		c.result.Set(&result)
		c.drafts[c.dataset] = draft{sql: c.drafts[c.dataset].sql, ran: sql}
	})
}

// answer is what the last run answered.
func (c *console) answer(cx *core.Scope) core.Node {
	r := c.result.Get()
	if r == nil {
		return core.Show{When: func() bool { return c.task.Err() == nil && !c.task.Busy() }, Then: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.SquareTerminal, Title: locales.NoResults(cx), TestID: "no-results"}
		}}
	}
	csv := func() string {
		var b bytes.Buffer
		// Nothing fails to be written to memory.
		_ = r.WriteCSV(&b)
		return b.String()
	}
	return core.VStack(ui.FillRest,
		core.HStack(core.Style{Gap: 4, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
			core.Text{Content: locales.RowCount(cx, len(r.Rows)), MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "row-count"},
			core.Spacer(),
			ui.IconButton{Icon: lucide.Copy, Label: locales.CopyCsv(cx), TestID: "copy-csv", OnPress: func() {
				cx.SetClipboard(csv())
				kit.Notify(cx, locales.Copied(cx))
			}},
			ui.IconButton{Icon: lucide.Download, Label: locales.SaveCsv(cx), TestID: "save-csv", OnPress: func() {
				cx.SaveFile(core.SaveOptions{Name: kit.FileName(c.dataset, "dataset") + ".csv", Data: []byte(csv())}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
			}}),
		grid{Result: *r, open: func(i int) {
			c.row.Set(i)
			c.open.Set(true)
		}})
}

// oneLine is s without its line breaks, cut to length characters.
func oneLine(s string, length int) string {
	s, cut := cutText(s, length)
	s = strings.Join(strings.Fields(s), " ")
	if cut {
		s += "…"
	}
	return s
}

// cutText is the first length characters of s, and whether it had more.
func cutText(s string, length int) (string, bool) {
	n := 0
	for i := range s {
		if n == length {
			return s[:i], true
		}
		n++
	}
	return s, false
}

// rowInfo is a dialog with a row whole, each value under its column. Those of a dataset's row that no Worker wrote are left out: it has twenty blobs and twenty doubles, whatever is in them.
func rowInfo(cx *core.Scope, open *core.Signal[bool], i int, r Result) core.Node {
	var rows []core.Node
	for j, column := range r.Columns {
		value := r.Rows[i][j]
		text := Text(value)
		if text == "" {
			continue
		}
		rows = append(rows, core.VStack(core.Style{},
			core.HStack(core.Style{Gap: 6, MinHeight: core.Pt(28)},
				core.Text{Content: column.Name, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				core.Text{Content: column.Type, MaxLines: 1, Style: core.Style{FontFamily: ui.Mono, FontSize: 10, LineHeight: 14, Color: core.ColorTextMuted}},
				core.Spacer(), kit.CopyButton(cx, column.Name, func() string { return text })),
			core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "value-" + column.Name}))
	}
	return kit.Info{Open: open, Title: locales.Row(cx, kit.Count(cx, float64(i+1))), TestID: "row-info", Children: []core.Node{
		core.Scroll{TestID: "values", StyleFunc: func() core.Style {
			return core.Style{MaxHeight: core.Pt(max(160, cx.Env().Window().Height-180)), FlexShrink: core.Shrink(1)}
		}, Children: []core.Node{core.VStack(core.Style{Gap: 14}, rows...)}},
	}}
}
