package d1

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// newCell is a column of a row to add. It holds text unless it is unset, which leaves it to SQLite, or null.
type newCell struct {
	column      Column
	unset, null *core.Signal[bool]
	text        *core.Signal[string]
	// given is what the column takes unset, empty where it has to be given.
	given string
	// words reports that an empty text is a value of the column's type.
	words bool
}

func newCellOf(cx *core.Scope, t Table, at int) newCell {
	c := t.Columns[at]
	f := newCell{column: c, text: core.NewSignal(cx, ""), null: core.NewSignal(cx, false), words: t.affinity(c) != affinityNumber}
	switch {
	case at == t.rowid():
		f.given = locales.Automatic(cx)
	case c.Default != "":
		f.given = c.Default
	case !c.NotNull && c.Key == 0:
		f.given = "NULL"
	}
	f.unset = core.NewSignal(cx, f.given != "")
	return f
}

func (f newCell) valid() bool {
	return f.unset.Get() || f.null.Get() || f.text.Get() != "" || f.words && f.given != ""
}

// addRow asks for a row of the table that shows.
func (p *tablePage) addRow() {
	held, ok := p.held()
	if !ok {
		return
	}
	p.blank.Set(held.table)
	p.adding.Set(true)
}

func (p *tablePage) addDialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		t := p.blank.Get()
		if len(t.Columns) == 0 {
			return nil
		}
		var cells []newCell
		var rows []core.Node
		columns := gridColumns(t.Columns)
		for i, c := range t.Columns {
			switch {
			case c.Generated:
				continue
			case strings.Contains(strings.ToUpper(c.Type), "BLOB"):
				// What a text box holds is a text, which the column would keep as one.
				value := c.Default
				if value == "" {
					value = "NULL"
				}
				rows = append(rows, core.VStack(core.Style{}, core.HStack(core.Style{MinHeight: core.Pt(24)}, columnLabel(columns[i], "")), core.Text{Content: value, Style: ui.TypeCode.Merge(valueStyle(Null))}))
				continue
			}
			f := newCellOf(cx, t, i)
			cells = append(cells, f)
			rows = append(rows, f.render(cx, columns[i]))
		}
		notKept := errors.New(locales.RowNotKept(cx))
		return kit.Form{Open: p.adding, Title: locales.AddRow(cx), Action: locales.Add(cx), TestID: "add-form", Fields: []core.Node{scrolled(cx, rows...)},
			Valid:   func() bool { return !slices.ContainsFunc(cells, func(f newCell) bool { return !f.valid() }) },
			Unsaved: func() bool { return slices.ContainsFunc(cells, func(f newCell) bool { return f.text.Get() != "" }) },
			Submit: func() func(ctx context.Context) error {
				values := map[string]Value{}
				for _, f := range cells {
					switch {
					case f.unset.GetUntracked():
					case f.null.GetUntracked():
						values[f.column.Name] = Value{}
					default:
						// Where nothing converts a text, digits stand for the number.
						values[f.column.Name] = t.Parse(f.column, Value{Kind: Integer}, f.text.GetUntracked())
					}
				}
				return func(ctx context.Context) error {
					err := p.client.InsertRow(ctx, p.AccountID, p.db.ID, t, values)
					if errors.Is(err, ErrNotKept) {
						return notKept
					}
					return err
				}
			},
			Reload: p.rows.Refetch,
			Done: func() {
				kit.Notify(p.cx, locales.RowAdded(p.cx))
				p.rows.Refetch()
			}}
	})
}

// render is the field: its column over it with a check for each value that is not typed, and a text box.
func (f newCell) render(cx *core.Scope, column gridColumn) core.Node {
	head := []core.Node{columnLabel(column, ""), core.Spacer()}
	check := func(text, label, id string, on, other *core.Signal[bool]) {
		head = append(head, ui.Checkbox{Text: text, Label: label, Checked: on.Get, TestID: id + "-" + f.column.Name, OnChange: func(checked bool) {
			on.Set(checked)
			if checked {
				other.Set(false)
			}
		}})
	}
	switch {
	case f.given == "":
	case f.column.Default == "" && f.given == "NULL":
		check("NULL", locales.IsNull(cx, f.column.Name), "unset", f.unset, f.null)
	default:
		text, label := locales.DefaultValue(cx), locales.IsDefault(cx, f.column.Name)
		if f.column.Default == "" {
			text, label = f.given, locales.IsAutomatic(cx, f.column.Name)
		}
		check(text, label, "unset", f.unset, f.null)
		if f.column.Default != "" && !f.column.NotNull && f.column.Key == 0 {
			check("NULL", locales.IsNull(cx, f.column.Name), "null", f.null, f.unset)
		}
	}
	return core.VStack(core.Style{Gap: 4}, core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(24)}, head...),
		kit.Entry{Input: ui.Input{Label: f.column.Name, TestID: "new-" + f.column.Name, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: core.Style{FontFamily: ui.Mono, FontSize: 12},
			PlaceholderFunc: func() string {
				switch {
				case f.null.Get():
					return "NULL"
				case f.unset.Get():
					return f.given
				}
				return ""
			},
			Value: func() string {
				if f.unset.Get() || f.null.Get() {
					return ""
				}
				return f.text.Get()
			},
			// Typing says that the column holds something.
			OnChange: func(s string) {
				f.text.Set(s)
				f.unset.Set(false)
				f.null.Set(false)
			}}})
}
