package d1

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// migrating applies the migrations of a folder that the database does not have yet, one after another.
type migrating struct {
	d    *databasePage
	cx   *core.Scope
	open *core.Signal[bool]
	read *kit.Task
	// files are the ones to apply, done how many of them are, and failed whether the next one was refused.
	files  *core.Signal[[]MigrationFile]
	done   *core.Signal[int]
	busy   *core.Signal[bool]
	failed *core.Signal[bool]
}

// migrationsPage lists the migrations applied to the database, the last one first.
func (d *databasePage) migrationsPage(cx *core.Scope) base.NavPage {
	m := &migrating{d: d, cx: cx, open: core.NewSignal(cx, false), read: kit.NewTask(cx), files: core.NewSignalFunc(cx, []MigrationFile(nil), nil), done: core.NewSignal(cx, 0), busy: core.NewSignal(cx, false), failed: core.NewSignal(cx, false)}
	kit.Hold(cx, func() bool { return m.open.Get() && m.busy.Get() })
	body := kit.Async[[]Migration]{Resource: d.migrations, IsEmpty: func(l []Migration) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ListChecks, Title: locales.NoMigrations(cx), TestID: "no-migrations"},
		Then: func(cx *core.Scope, get func() []Migration) core.Node {
			return kit.Table[Migration]{TestID: "migration", Label: locales.Migrations(cx), Key: func(m Migration) string { return m.Name },
				Rows: func() []Migration {
					l := slices.Clone(get())
					slices.Reverse(l)
					return l
				},
				Columns: []kit.Column[Migration]{
					{Title: locales.Name(cx), Flex: 1, Text: func(m Migration) string { return m.Name }},
					{Title: locales.AppliedAt(cx), Width: 200, Text: func(m Migration) string { return kit.Time(cx, m.Applied) }},
				}}
		}}
	return kit.Page{Title: locales.Migrations(cx), Back: d.pop, TestID: "migrations-page", Body: core.Group{body, m.dialog(cx)},
		Actions: []core.Node{kit.Refresh(cx, d.migrations.Loading, d.migrations.Refetch),
			ui.Button{Text: locales.ApplyMigrations(cx), Icon: lucide.FolderOpen, Busy: m.read.Busy, OnPress: m.pick, TestID: "apply-migrations"}}}.Screen(cx)
}

// pick asks for the folder and opens the dialog on what of it is not applied.
func (m *migrating) pick() {
	d := m.d
	m.cx.PickDirectories(core.PickDirectoriesOptions{Title: locales.MigrationsFolder(m.cx), Button: locales.Choose(m.cx)}, func(dirs []core.Directory, err error) {
		kit.Fail(m.cx, err)
		if len(dirs) == 0 {
			return
		}
		none := errors.New(locales.NoSqlFiles(m.cx, dirs[0].Name))
		var files []MigrationFile
		all := 0
		m.read.Run(func(ctx context.Context) (err error) {
			if files, err = ReadMigrations(ctx, dirs[0]); err != nil {
				return err
			}
			if all = len(files); all == 0 {
				return none
			}
			files, err = m.pending(ctx, files)
			return err
		}, func() {
			d.migrations.Refetch()
			if len(files) == 0 {
				kit.Notify(m.cx, locales.AllApplied(m.cx, all))
				return
			}
			m.files.Set(files)
			m.done.Set(0)
			m.busy.Set(false)
			m.failed.Set(false)
			m.open.Set(true)
		})
	})
}

// pending are the files the database has not had yet.
func (m *migrating) pending(ctx context.Context, files []MigrationFile) ([]MigrationFile, error) {
	applied, err := m.d.client.Migrations(ctx, m.d.AccountID, m.d.db.ID)
	return slices.DeleteFunc(slices.Clone(files), func(f MigrationFile) bool {
		return slices.ContainsFunc(applied, func(a Migration) bool { return a.Name == f.Name })
	}), err
}

func (m *migrating) dialog(*core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d, files := m.d, m.files.Get()
		if len(files) == 0 {
			return nil
		}
		rows := make([]core.Node, len(files))
		for i, f := range files {
			rows[i] = m.row(cx, i, f)
		}
		before := ""
		return kit.Form{Open: m.open, Title: locales.ApplyTitle(cx, len(files), d.db.Name), Action: locales.Apply(cx), TestID: "migrations-form",
			Submit: func() func(ctx context.Context) error {
				m.busy.Set(true)
				m.failed.Set(false)
				return func(ctx context.Context) error {
					// One of a run before this one may be applied though its answer was lost.
					left, err := m.pending(ctx, files)
					if before == "" {
						before, _ = d.client.Bookmark(ctx, d.AccountID, d.db.ID, time.Time{})
					}
					tried, back := false, ""
					for _, f := range left {
						if err != nil {
							break
						}
						m.cx.Post(func() { m.done.Set(slices.Index(files, f)) })
						tried = true
						if err = d.client.ApplyMigration(ctx, d.AccountID, d.db.ID, f); err == nil || unsure(err) {
							back = before
						}
					}
					if err != nil {
						m.cx.Post(func() {
							m.busy.Set(false)
							m.failed.Set(tried)
							d.changed(back, undoMigrations)
						})
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(d.cx, locales.MigrationsApplied(d.cx, len(files)))
				d.changed(before, undoMigrations)
			},
			Fields: []core.Node{scrolled(cx, rows...),
				core.Text{Content: locales.ApplyNote(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}}}
	})
}

// row is a migration to apply: how far it is, its name, and what of the database it takes away.
func (m *migrating) row(cx *core.Scope, i int, f MigrationFile) core.Node {
	state := core.NewMemo(cx, func() string {
		switch done := m.done.Get(); {
		case i < done:
			return "done"
		case i == done && m.failed.Get():
			return "failed"
		case i == done && m.busy.Get():
			return "running"
		}
		return ""
	})
	mark := func(icon func() *core.SVG, label string, color core.Color) core.Node {
		return core.Icon{SVGFunc: icon, Label: label, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: color, FlexShrink: core.NoShrink}}
	}
	lines := []core.Node{core.Text{Content: f.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel}}
	for _, s := range Split(f.SQL) {
		text := ""
		switch s.Risk {
		case RiskDrop:
			text = locales.RiskDrop(cx, oneLine(s.Text, 120))
		case RiskAllRows:
			text = locales.RiskAllRows(cx, oneLine(s.Text, 120))
		default:
			continue
		}
		lines = append(lines, core.Text{Content: text, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})})
	}
	return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignStart},
		core.View{Style: core.Style{Width: core.Pt(16), Padding: core.Edges{Top: 1}}, TestID: "migration-state-" + f.Name, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			switch state.Get() {
			case "done":
				return mark(lucide.CircleCheck, locales.StateApplied(cx), core.ColorSuccess)
			case "failed":
				return mark(lucide.CircleX, locales.StateFailed(cx), core.ColorDanger)
			case "running":
				return ui.Spinner{Size: 14, Label: locales.StateRunning(cx)}
			}
			return mark(lucide.Circle, locales.StateWaiting(cx), ui.ColorFaint)
		})}},
		core.VStack(core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, lines...))
}
