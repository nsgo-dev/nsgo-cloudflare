package d1

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// importing runs an SQL file the user picks. Its dialog stays while it runs, since the database answers nothing else then.
type importing struct {
	d    *databasePage
	open *core.Signal[bool]
	file *core.Signal[core.File]
	busy *core.Signal[bool]
	at   *core.Signal[ImportProgress]
}

func newImporting(cx *core.Scope, d *databasePage) *importing {
	m := &importing{d: d, open: core.NewSignal(cx, false), file: core.NewSignalFunc(cx, core.File{}, nil), busy: core.NewSignal(cx, false), at: core.NewSignal(cx, ImportProgress{})}
	discard := func() {
		// A phone's picker makes a copy.
		if f := m.file.GetUntracked(); f.Temporary {
			_ = os.Remove(f.Path)
		}
	}
	core.Watch(cx, m.open.Get, func(open bool) {
		if !open {
			discard()
		}
	})
	cx.Cleanup(discard)
	// The dialog stands over the page alone: the app can still be quit.
	kit.Hold(cx, func() bool { return m.open.Get() && m.busy.Get() })
	return m
}

// pick asks for a file and opens the dialog on it.
func (m *importing) pick() {
	cx := m.d.cx
	cx.PickFiles(core.PickFilesOptions{Types: []string{".sql"}, TypesName: locales.SqlFile(cx), Button: locales.ImportAction(cx)}, func(files []core.File, err error) {
		kit.Fail(cx, err)
		if len(files) > 0 {
			m.file.Set(files[0])
			m.busy.Set(false)
			m.open.Set(true)
		}
	})
}

// explained is work whose own errors read in the user's language.
func (m *importing) explained(work func(ctx context.Context) error) func(ctx context.Context) error {
	cx := m.d.cx
	words := map[error]error{ErrImportFile: errors.New(locales.ImportNoSql(cx)), ErrImportSize: errors.New(locales.ImportLarge(cx, kit.Bytes(cx, MaxImport))), ErrImportUpload: errors.New(locales.ImportUpload(cx)), ErrImportStopped: errors.New(locales.ImportStopped(cx)),
		ErrImportForgotten: errors.New(locales.ImportForgotten(cx))}
	return func(ctx context.Context) error {
		err := work(ctx)
		for own, said := range words {
			if errors.Is(err, own) {
				return said
			}
		}
		return err
	}
}

func (m *importing) dialog(cx *core.Scope) core.Node {
	d := m.d
	var done Imported
	var undo string
	return kit.Form{Open: m.open, Title: locales.ImportSql(cx), Action: locales.ImportAction(cx), Reload: d.reload, TestID: "import-form", Ends: kit.TellEnd(cx, kit.Importing, func() string { return m.file.Get().Name }),
		Submit: func() func(ctx context.Context) error {
			file := m.file.GetUntracked()
			m.at.Set(ImportProgress{})
			m.busy.Set(true)
			return m.explained(func(ctx context.Context) (err error) {
				// Once the file runs, this is the way back, whether or not its end is ever heard of.
				undo, _ = d.client.Bookmark(ctx, d.AccountID, d.db.ID, time.Time{})
				running := false
				done, err = d.client.Import(ctx, d.AccountID, d.db.ID, file.Open, func(p ImportProgress) {
					if p.Stage == ImportRunning {
						running = true
					}
					d.cx.Post(func() { m.at.Set(p) })
				})
				if err != nil {
					before := undo
					_, refused := errors.AsType[*ImportError](err)
					d.cx.Post(func() {
						m.busy.Set(false)
						if running && !refused {
							d.changed(before, undoImport)
						}
					})
				}
				return err
			})
		},
		Done: func() {
			kit.Notify(d.cx, locales.Imported(d.cx, int(done.Statements)))
			d.changed(undo, undoImport)
		},
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			fileLine(cx, m.file.Get),
			core.Show{When: m.busy.Get, Then: m.progress,
				Else: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.ImportNote(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}
				}},
		)}}
}

// fileLine is a picked file's name over its size.
func fileLine(cx *core.Scope, file func() core.File) core.Node {
	return core.VStack(core.Style{Gap: 2},
		core.Text{ContentFunc: func() string { return file().Name }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel, TestID: "import-file"},
		core.Text{ContentFunc: func() string { return kit.Bytes(cx, float64(file().Size)) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
}

// progress is what the import does, over how much of the file is sent.
func (m *importing) progress(cx *core.Scope) core.Node {
	said := func() string {
		switch at := m.at.Get(); {
		case at.Stage == ImportReading:
			return locales.ImportReading(cx)
		case at.Stage == ImportUploading:
			return locales.ImportUploading(cx, kit.Bytes(cx, float64(at.Sent)), kit.Bytes(cx, float64(at.Size)))
		case at.Message != "":
			return at.Message
		}
		return locales.ImportRunning(cx)
	}
	return core.VStack(core.Style{Gap: 8},
		core.Text{ContentFunc: said, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FontVariant: core.FontTabularNums}), TestID: "import-progress"},
		ui.Progress{LabelFunc: said, Indeterminate: func() bool { return m.at.Get().Stage != ImportUploading }, Value: func() float32 {
			if at := m.at.Get(); at.Size > 0 {
				return float32(100 * float64(at.Sent) / float64(at.Size))
			}
			return 0
		}})
}
