package d1

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// settings is what the database is, its exports, its past and its end.
func (d *databasePage) settings(cx *core.Scope) core.Node {
	about := func() Database {
		if db, ok := d.info.Get(); ok {
			return db
		}
		return d.db
	}
	value := func(title string, text func(Database) string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return text(about()) }}
	}
	facts := []core.Node{
		kit.Value(cx, locales.Id(cx), func() string { return d.db.ID }),
		value(locales.Size(cx), func(db Database) string { return kit.Bytes(cx, float64(db.Size)) }),
		value(locales.Created(cx), func(db Database) string { return kit.Time(cx, db.Created) }),
		value(locales.Version(cx), func(db Database) string { return versionName(cx, db.Version) }),
		core.Show{When: func() bool { return about().Jurisdiction != "" }, Then: func(cx *core.Scope) core.Node {
			return value(locales.Jurisdiction(cx), func(db Database) string { return jurisdictionName(cx, db.Jurisdiction) })
		}},
	}
	return kit.Scroll(
		ui.FormSection{Children: facts},
		d.replication(cx),
		d.imports(cx),
		d.exports(cx),
		d.timeTravel(cx),
		ui.FormSection{Title: locales.Danger(cx), Children: []core.Node{
			ui.FormRow{Title: locales.Delete(cx), Control: ui.Button{Text: kit.DeleteLabel(cx), Label: locales.Delete(cx), Variant: ui.ButtonDanger, OnPress: d.delete, TestID: "delete"}},
		}},
	)
}

// replication turns the copies around the world on and off, once it is known which they are: the list of databases does not say.
func (d *databasePage) replication(cx *core.Scope) core.Node {
	task := kit.NewTask(cx)
	return core.Show{When: func() bool { _, ok := d.info.Get(); return ok && d.info.Err() == nil }, Then: func(cx *core.Scope) core.Node {
		return ui.FormSection{Footer: locales.ReplicationNote(cx), Children: []core.Node{ui.FormRow{Title: locales.Replication(cx), Control: ui.Switch{Label: locales.Replication(cx), TestID: "replication", Disabled: task.Busy,
			Checked: func() bool { now, _ := d.info.Get(); return now.Replicated },
			OnChange: func(on bool) {
				now := core.Untracked(cx, func() Database { now, _ := d.info.Get(); return now })
				task.Run(func(ctx context.Context) error {
					err := d.client.SetReplication(ctx, d.AccountID, d.db.ID, on)
					if err != nil && unsure(err) {
						d.cx.Post(d.info.Refetch)
					}
					return err
				}, func() {
					now.Replicated = on
					kit.Settle(cx, d.info, now)
				})
			}}}}}
	}}
}

// versionName is the storage behind a database in words: alpha is what Cloudflare no longer runs queries on.
func versionName(cx *core.Scope, version string) string {
	switch version {
	case "production":
		return locales.VersionProduction(cx)
	case "beta":
		return locales.VersionBeta(cx)
	case "alpha":
		return locales.VersionAlpha(cx)
	}
	return version
}

func (d *databasePage) delete() {
	d.confirm.AskTyped(d.db.Name, locales.DeleteTitle(d.cx, d.db.Name), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
		func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.db.ID) },
		func() {
			d.undelete.offer(d.db)
			d.databases.Refetch()
			// The user may have gone to another page while Cloudflare worked.
			d.nav.Remove(func(r route) bool { return d.holds(r) })
		})
}

// holds reports whether r is a page of this database: its own, or one over it.
func (d *databasePage) holds(r route) bool {
	switch {
	case r.table != nil:
		return r.table.from.db.ID == d.db.ID
	case r.columns != nil:
		return r.columns.db.ID == d.db.ID
	case r.migrations != nil:
		return r.migrations.db.ID == d.db.ID
	}
	return r.db.ID == d.db.ID
}

const (
	exportAll    = ""
	exportSchema = "schema"
	exportData   = "data"
)

// export writes the database, or half of it, to a file the user names. It goes on while another tab shows.
func (d *databasePage) export() {
	what := d.exportWhat.GetUntracked()
	o := ExportOptions{NoData: what == exportSchema, NoSchema: what == exportData, Progress: func(message string) { d.cx.Post(func() { d.progress.Set(message) }) }}
	d.progress.Set("")
	file := core.SaveOptions{Name: kit.FileName(d.db.Name, "database") + ".sql"}
	dir := d.cx.CacheDir()
	stopped, unfetched := errors.New(locales.ExportStopped(d.cx)), errors.New(locales.ExportDownload(d.cx))
	// explained is err in the user's language where it is this package's own.
	explained := func(err error) error {
		switch {
		case errors.Is(err, ErrExportStopped):
			return stopped
		case errors.Is(err, ErrExportDownload):
			return unfetched
		}
		return err
	}
	var page context.Context
	d.cx.Run(func() { page = d.cx.Context() })
	// handed keeps the file from going with the page, once somebody else removes it.
	handed := func() bool { return true }
	d.exporting.Ends = kit.TellEnd(d.cx, kit.Exporting, func() string { return d.db.Name })
	d.exporting.Run(func(ctx context.Context) error {
		if dir == "" {
			// The web keeps no files.
			var b bytes.Buffer
			err := d.client.Export(ctx, d.AccountID, d.db.ID, &b, o)
			file.Data = b.Bytes()
			return explained(err)
		}
		path, err := exportTo(dir, func(w io.Writer) error { return d.client.Export(ctx, d.AccountID, d.db.ID, w, o) })
		file.Path = path
		if err == nil {
			// A page left from here on never hears of the file.
			handed = context.AfterFunc(page, func() { _ = os.Remove(path) })
		}
		return explained(err)
	}, func() {
		handed()
		d.cx.SaveFile(file, func(_ bool, _ string, err error) {
			if file.Path != "" {
				_ = os.Remove(file.Path)
			}
			kit.Fail(d.cx, err)
		})
	})
}

// imports is what brings SQL in: a file, and the migrations.
func (d *databasePage) imports(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Import(cx), Children: []core.Node{
		ui.FormRow{Title: locales.SqlFile(cx), Control: ui.Button{Text: locales.ImportChoose(cx), Label: locales.ImportSql(cx), Variant: ui.ButtonSecondary, OnPress: d.importing.pick, TestID: "import"}},
		kit.Row(ui.FormRow{Title: locales.Migrations(cx), TestID: "migrations", OnPress: func() { d.nav.Push(route{migrations: d}) }, Value: func() string {
			if l, ok := d.migrations.Get(); ok && d.migrations.Err() == nil {
				return locales.Applied(cx, len(l))
			}
			return ""
		}}),
	}}
}

func (d *databasePage) exports(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Export(cx), Footer: locales.ExportNote(cx), Children: []core.Node{
		ui.FormRow{Title: locales.SqlFile(cx), DetailFunc: func() string {
			if d.exporting.Busy() {
				return d.progress.Get()
			}
			return ""
		}, Control: core.HStack(core.Style{Gap: 8},
			ui.Select[string]{Value: d.exportWhat.Get, OnChange: d.exportWhat.Set, Disabled: d.exporting.Busy, Label: locales.Export(cx), Style: core.Style{Width: core.Pt(176)}, TestID: "export-what", Options: []ui.Option[string]{
				{Value: exportAll, Label: locales.Everything(cx)}, {Value: exportSchema, Label: locales.SchemaOnly(cx)}, {Value: exportData, Label: locales.DataOnly(cx)},
			}},
			ui.Button{Text: locales.Save(cx), Variant: ui.ButtonSecondary, Busy: d.exporting.Busy, OnPress: d.export, TestID: "export"})},
	}}
}

// exportTo writes what write does to a new file in dir, which it leaves nothing of when that fails.
func exportTo(dir string, write func(io.Writer) error) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "d1-export-*.sql")
	if err != nil {
		return "", err
	}
	err = write(f)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// kept is how far back Cloudflare goes, on the plan that goes furthest.
const kept = 30 * 24 * time.Hour

// timeTravel puts the database back to what it was.
func (d *databasePage) timeTravel(cx *core.Scope) core.Node {
	at, bookmark := core.NewSignal(cx, base.DateValue{}), core.NewSignal(cx, "")
	button := func(what, text, id string, disabled func() bool, press func()) core.Node {
		return ui.Button{Text: text, Label: what + ": " + text, Variant: ui.ButtonSecondary, Disabled: disabled, OnPress: press, TestID: id}
	}
	under := core.Style{Padding: core.Edges{Top: 4, Bottom: 2}}
	// now is empty while there is no bookmark to go by: one read before a failure is of an older state.
	now := func() string {
		if d.bookmark.Err() != nil {
			return ""
		}
		b, _ := d.bookmark.Get()
		return b
	}
	copyNow := core.Show{When: func() bool { return now() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "copy-bookmark", Children: []core.Node{kit.CopyButton(cx, locales.Bookmark(cx), now)}}
	}}
	return ui.FormSection{Title: locales.TimeTravel(cx), Children: []core.Node{
		ui.FormRow{Title: locales.Bookmark(cx), Control: copyNow, Below: core.Text{ContentFunc: func() string {
			if err := d.bookmark.Err(); err != nil {
				return kit.Explain(cx, err)
			}
			return now()
		}, Selectable: core.SelectableOn, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "bookmark"}},
		ui.FormRow{Title: locales.ToTime(cx), Below: core.HStack(under,
			ui.DatePicker{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(320)}, Value: at.Get, OnChange: at.Set, TimePrecision: base.TimeMinute, TimeLabel: locales.Time(cx), Label: locales.ToTime(cx), TestID: "restore-time",
				DisabledMatcher: func(day time.Time) bool {
					day, today := localTime(day), cx.Now()
					return day.After(today) || day.Before(today.Add(-kept-24*time.Hour))
				}}),
			Control: button(locales.ToTime(cx), locales.Restore(cx), "restore-to-time", func() bool { return at.Get().Start.IsZero() || localTime(at.Get().Start).After(cx.Now()) }, func() {
				when := localTime(at.GetUntracked().Start)
				d.restore(locales.RestoreTimeText(d.cx, kit.Time(d.cx, when)), func(ctx context.Context) (string, error) {
					return d.client.Bookmark(ctx, d.AccountID, d.db.ID, when)
				})
			})},
		ui.FormRow{Title: locales.ToBookmark(cx), Below: core.HStack(under,
			ui.Input{Value: bookmark.Get, OnChange: bookmark.Set, Label: locales.ToBookmark(cx), NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "restore-bookmark",
				OnSubmit: func(text string) {
					if text = strings.TrimSpace(text); text != "" {
						d.restoreTo(text)
					}
				}, SubmitBehavior: core.SubmitBehaviorSubmit,
				Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(320), FontFamily: ui.Mono, FontSize: 12}}),
			Control: button(locales.ToBookmark(cx), locales.Restore(cx), "restore-to-bookmark", func() bool { return strings.TrimSpace(bookmark.Get()) == "" }, func() { d.restoreTo(strings.TrimSpace(bookmark.GetUntracked())) })},
		core.Dynamic(func(cx *core.Scope) core.Node {
			last := d.undo.Get()
			if last.bookmark == "" {
				return nil
			}
			what := map[string]string{undoRestore: locales.BeforeRestore(cx), undoImport: locales.BeforeImport(cx), undoMigrations: locales.BeforeMigrations(cx)}[last.change]
			return ui.FormRow{Title: what, Control: button(what, locales.Undo(cx), "restore-undo", nil, func() { d.restoreTo(last.bookmark) })}
		}),
	}}
}

func (d *databasePage) restoreTo(bookmark string) {
	d.restore(locales.RestoreBookmarkText(d.cx), func(context.Context) (string, error) { return bookmark, nil })
}

// unsure reports whether a request that failed may have been carried out all the same: Cloudflare did not refuse it, or never answered.
func unsure(err error) bool {
	e, ok := session.AsAPIError(err)
	return !ok || e.Status >= http.StatusInternalServerError
}

// restore asks for the database's name over text, and puts it back to the state that bookmark finds.
func (d *databasePage) restore(text string, bookmark func(ctx context.Context) (string, error)) {
	previous := ""
	d.confirm.AskTyped(d.db.Name, locales.RestoreTitle(d.cx, d.db.Name), text, locales.RestoreAction(d.cx), func(ctx context.Context) error {
		b, err := bookmark(ctx)
		if err != nil {
			return err
		}
		// The database may be restored although the answer never comes, and this is then the only way back. Failing to read it is no reason not to restore.
		before, _ := d.client.Bookmark(ctx, d.AccountID, d.db.ID, time.Time{})
		if previous, err = d.client.Restore(ctx, d.AccountID, d.db.ID, b); err != nil && before != "" && unsure(err) {
			d.cx.Post(func() { d.changed(before, undoRestore) })
		}
		return err
	}, func() {
		kit.Notify(d.cx, locales.Restored(d.cx))
		d.changed(previous, undoRestore)
	})
}
