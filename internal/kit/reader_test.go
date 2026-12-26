package kit_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// focused is the view with the keyboard focus, nil when none has it.
func focused(app *nsgotest.App) *nsgotest.View {
	var at *nsgotest.View
	var walk func(n *nsgotest.LayoutNode)
	walk = func(n *nsgotest.LayoutNode) {
		if n.View.Focused {
			at = n.View
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(app.LayoutTree())
	return at
}

// TestRowReads names a row by all its cells show, with their columns' titles where those show: a reader takes the row as one thing and reaches nothing in it.
func TestRowReads(t *testing.T) {
	badge := func(*core.Scope, func() string) core.Node { return ui.Badge{Text: "Active"} }
	for width, want := range map[core.Points]string{700: "example.com, Plan Free, Status Active, Zone ID 0123", 360: "example.com, Free, Active"} {
		app := nsgotest.Start(t, func(*core.Scope) core.Node {
			return kit.Table[string]{Rows: func() []string { return []string{"a"} }, Key: func(s string) string { return s }, TestID: "row", OnOpen: func(string) {},
				Columns: []kit.Column[string]{
					{Width: 16, Trailing: true, Cell: func(*core.Scope, func() string) core.Node { return ui.Checkbox{Label: "Select example.com"} }},
					{Title: "Name", Text: func(string) string { return "example.com" }},
					{Title: "Plan", Text: func(string) string { return "Free" }},
					{Title: "Status", Text: func(string) string { return "Active" }, Cell: badge, Trailing: true},
					{Title: "Zone ID", Text: func(string) string { return "0123" }, Wide: true},
					{Title: "Notes", Text: func(string) string { return "" }},
				}}
		}, nsgotest.Size(width, 600))
		if got := app.Find("id:row-a").Props.Label; got != want {
			t.Errorf("at %v points the row reads %q, not %q", width, got, want)
		}
	}
}

// TestReturnSends sends a form by Return in its field, once however often it is pressed, and leaves the focus there while Cloudflare refuses.
func TestReturnSends(t *testing.T) {
	sent, answer := 0, make(chan error)
	app := start(t, func(cx *core.Scope) core.Node {
		open, name := core.NewSignal(cx, true), core.NewSignal(cx, "")
		return kit.Form{Open: open, Title: "Add", TestID: "form", Fields: []core.Node{kit.TextField("Name", name, ui.Input{TestID: "name"})},
			Valid: func() bool { return name.Get() != "" },
			Submit: func() func(ctx context.Context) error {
				sent++
				return func(context.Context) error { return <-answer }
			}}
	})
	app.WaitFor("id:name", wait)
	app.Focus("id:name")
	app.Submit("id:name")
	if sent != 0 {
		t.Fatal("Return sends a form that is not filled in")
	}
	app.Type("id:name", "acme")
	app.Submit("id:name")
	app.Submit("id:name")
	if sent != 1 {
		t.Fatalf("Return sent the form %d times", sent)
	}
	answer <- errors.New("the name is taken")
	app.WaitFor("id:form-error", wait)
	if at := focused(app); at == nil || at.Props.TestID != "name" {
		t.Errorf("the focus went from the field to %+v", at)
	}
	app.Submit("id:name")
	answer <- nil
	app.WaitForGone("id:form", wait)
}

// TestDeletedRow deletes the row that has the keyboard focus, whose neighbour then has it.
func TestDeletedRow(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		rows, confirm := core.NewSignalFunc(cx, []string{"a", "b", "c"}, nil), kit.NewConfirm(cx)
		return core.Group{kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row",
			OnOpen: func(s string) {
				confirm.Ask("Delete "+s+"?", "", "Delete", func(context.Context) error { return nil }, func() {
					rows.Set(slices.DeleteFunc(slices.Clone(rows.GetUntracked()), func(o string) bool { return o == s }))
				})
			},
			Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}}, confirm}
	})
	app.WaitFor("id:row-b", wait)
	for _, step := range []struct{ row, next string }{{"b", "row-c"}, {"c", "row-a"}} {
		app.Focus("id:row-" + step.row)
		app.Key("enter")
		app.WaitFor("id:confirm-action", wait)
		app.Press("id:confirm-action")
		app.WaitForGone("id:confirm", wait)
		app.Advance(wait)
		if at := focused(app); at == nil || at.Props.TestID != step.next {
			t.Errorf("after %s is deleted the focus is not on %s: %+v", step.row, step.next, at)
		}
	}
}

// TestDeletedRowSoon gives the focus to the next row as soon as the question lets it go, each time: it was a matter of chance how many tries that took.
func TestDeletedRowSoon(t *testing.T) {
	for range 20 {
		app := start(t, func(cx *core.Scope) core.Node {
			rows, confirm := core.NewSignalFunc(cx, []string{"a", "b", "c"}, nil), kit.NewConfirm(cx)
			return core.Group{kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row",
				OnOpen: func(s string) {
					confirm.Ask("Delete "+s+"?", "", "Delete", func(context.Context) error { return nil }, func() { rows.Set([]string{"b", "c"}) })
				},
				Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}}, confirm}
		})
		app.WaitFor("id:row-a", wait)
		app.Focus("id:row-a")
		app.Key("enter")
		app.WaitFor("id:confirm-action", wait)
		app.Press("id:confirm-action")
		app.WaitForGone("id:confirm", wait)
		app.Advance(300 * time.Millisecond)
		if at := focused(app); at == nil || at.Props.TestID != "row-b" {
			t.Fatalf("the focus is not on row-b: %+v", at)
		}
	}
}

// TestDeletedRowLeft leaves the focus where it is when a row goes that the user was at before.
func TestDeletedRowLeft(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		rows := core.NewSignalFunc(cx, []string{"a", "b", "c"}, nil)
		cx.AfterFunc(2*time.Second, func() { core.FocusedRef(cx).Blur() })
		cx.AfterFunc(4*time.Second, func() { rows.Set([]string{"a", "c"}) })
		return kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row", OnOpen: func(string) {},
			Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}}
	})
	app.WaitFor("id:row-b", wait)
	app.Focus("id:row-b")
	app.Advance(4 * time.Second)
	app.WaitForGone("id:row-b", wait)
	app.Advance(wait)
	if at := focused(app); at != nil {
		t.Errorf("a refresh gives the focus to %s", at.Props.TestID)
	}
}

// TestBlankSaid says that a search matches nothing, which shows far from the field that has the focus.
func TestBlankSaid(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		query := core.NewSignal(cx, "")
		rows := func() []string {
			return slices.DeleteFunc([]string{"a", "b"}, func(s string) bool { return !kit.Matches(query.Get(), s) })
		}
		return core.VStack(ui.FillRest, kit.Search(cx, query, ""), kit.Table[string]{Rows: rows, Key: func(s string) string { return s }, TestID: "row", Empty: kit.Blank{Title: "No match"},
			Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}})
	})
	app.WaitFor("id:row-a", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("text:No match", wait)
	if !slices.Contains(app.Announced, "No match") {
		t.Errorf("a reader hears only %q", app.Announced)
	}
}

// TestDeletedRowMoved gives the focus to the row that takes the place where the deleted one stood last, after a reload moved it.
func TestDeletedRowMoved(t *testing.T) {
	var scope *core.Scope
	var rows *core.Signal[[]string]
	app := start(t, func(cx *core.Scope) core.Node {
		scope = cx
		rows = core.NewSignalFunc(cx, []string{"a", "b", "c", "d"}, nil)
		return kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row", OnOpen: func(string) {},
			Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}}
	})
	app.WaitFor("id:row-b", wait)
	app.Focus("id:row-b")
	app.Post(func() { rows.Set([]string{"x", "y", "a", "b", "c", "d"}) })
	app.Settle()
	app.Post(func() {
		// As a menu of the row does, which had the focus and is gone.
		core.FocusedRef(scope).Blur()
		rows.Set([]string{"x", "y", "a", "c", "d"})
	})
	app.Settle()
	app.Advance(wait)
	if at := focused(app); at == nil || at.Props.TestID != "row-c" {
		t.Errorf("the focus is not on row-c: %+v", at)
	}
}
