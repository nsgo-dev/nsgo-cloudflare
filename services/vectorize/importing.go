package vectorize

import (
	"context"
	"errors"
	"os"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize/locales"
)

const (
	writeUpsert = "upsert"
	writeInsert = "insert"
)

// importing adds the vectors of a file to the index: it reads the whole file first, so that a bad line is found before anything is sent.
type importing struct {
	x    *indexPage
	open *core.Signal[bool]
	file *core.Signal[core.File]
	mode *core.Signal[string]
	// count is how many vectors the file has, -1 until it is read, and sent how many of them went.
	count, sent *core.Signal[int]
	check       *kit.Task
}

func newImporting(cx *core.Scope, x *indexPage) *importing {
	m := &importing{x: x, open: core.NewSignal(cx, false), file: core.NewSignalFunc(cx, core.File{}, nil), mode: core.NewSignal(cx, writeInsert), count: core.NewSignal(cx, -1), sent: core.NewSignal(cx, 0), check: kit.NewTask(cx)}
	discard := func() {
		if f := m.file.GetUntracked(); f.Temporary {
			_ = os.Remove(f.Path)
		}
	}
	core.Watch(cx, m.open.Get, func(open bool) {
		if !open {
			m.check.Stop()
			discard()
			m.file.Set(core.File{})
		}
	})
	cx.Cleanup(discard)
	return m
}

// pick asks for a file and opens the dialog on it.
func (m *importing) pick() {
	cx := m.x.cx
	cx.PickFiles(core.PickFilesOptions{Types: []string{".ndjson", ".jsonl", ".json"}, TypesName: locales.AddVectorsFrom(cx), Button: locales.AddVectors(cx)}, func(files []core.File, err error) {
		kit.Fail(m.x.page.cx, err)
		if len(files) == 0 {
			return
		}
		cx.Batch(func() {
			m.file.Set(files[0])
			m.mode.Set(writeInsert)
			m.count.Set(-1)
			m.sent.Set(0)
			m.open.Set(true)
		})
		n := 0
		m.check.RunQuiet(func(ctx context.Context) error {
			f, err := files[0].Open()
			if err != nil {
				return err
			}
			defer f.Close()
			n, err = Check(ctx, f, m.x.index.Dimensions)
			return err
		}, func() {
			if m.open.GetUntracked() && m.file.GetUntracked().Path == files[0].Path {
				m.count.Set(n)
			}
		})
	})
}

// explain is why the file cannot be sent, in the user's language.
func (m *importing) explain(cx *core.Scope, err error) string {
	bad, ok := errors.AsType[*LineError](err)
	if !ok {
		return kit.Explain(cx, err)
	}
	line := kit.Count(cx, float64(bad.Line))
	switch bad.Problem {
	case NoID:
		return locales.LineNoId(cx, line)
	case LongID:
		return locales.LineLongId(cx, line)
	case LongNamespace:
		return locales.LineLongNamespace(cx, line)
	case WrongSize:
		return locales.LineSize(cx, line, bad.Values, kit.Count(cx, float64(m.x.index.Dimensions)))
	case LongMetadata:
		return locales.LineLongMetadata(cx, line)
	}
	return locales.BadLine(cx, line)
}

func (m *importing) dialog(cx *core.Scope) core.Node {
	x := m.x
	muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})
	state := core.NewMemo(cx, func() string {
		switch n := m.count.Get(); {
		case m.check.Err() != nil:
			return "failed"
		case n < 0:
			return "checking"
		case n == 0:
			return "empty"
		}
		return "ready"
	})
	total := 0
	return kit.Form{Open: m.open, Title: locales.AddVectors(cx), Action: locales.AddVectors(cx), TestID: "import-form",
		Valid: func() bool { return state.Get() == "ready" },
		Submit: func() func(ctx context.Context) error {
			file, replace := m.file.GetUntracked(), m.mode.GetUntracked() == writeUpsert
			total = m.count.GetUntracked()
			m.sent.Set(0)
			return func(ctx context.Context) error {
				f, err := file.Open()
				if err != nil {
					return err
				}
				defer f.Close()
				sent := func(w Written) {
					x.cx.Post(func() {
						if m.file.GetUntracked().Path == file.Path {
							m.sent.Set(w.Vectors)
						}
						x.wrote(w.Mutation)
					})
				}
				if replace {
					_, err = x.client.Upsert(ctx, x.AccountID, x.index.Name, f, sent)
				} else {
					_, err = x.client.Insert(ctx, x.AccountID, x.index.Name, f, sent)
				}
				return err
			}
		},
		Done: func() { kit.Notify(x.page.cx, locales.Adding(x.page.cx, total)) },
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			core.VStack(core.Style{Gap: 2},
				core.Text{ContentFunc: func() string { return m.file.Get().Name }, MaxLines: 1, Style: ui.TypeLabel, TestID: "import-file"},
				core.Dynamic(func(cx *core.Scope) core.Node {
					switch state.Get() {
					case "failed":
						return core.Text{Content: m.explain(cx, m.check.Err()), Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "import-problem"}
					case "checking":
						return core.HStack(core.Style{Gap: 8}, ui.Spinner{Size: 14, Label: locales.Checking(cx)}, core.Text{Content: locales.Checking(cx), Style: muted})
					case "empty":
						return core.Text{Content: locales.EmptyFile(cx), Role: core.RoleAlert, Style: muted, TestID: "import-problem"}
					}
					return core.Text{Style: muted, TestID: "import-count", ContentFunc: func() string {
						if n := m.sent.Get(); n > 0 {
							return locales.SentOf(cx, kit.Count(cx, float64(n)), kit.Count(cx, float64(m.count.Get())))
						}
						return locales.Found(cx, m.count.Get()) + " · " + kit.Bytes(cx, float64(m.file.Get().Size))
					}}
				})),
			kit.Field{Label: locales.Existing(cx), Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Existing(cx), Value: m.mode.Get, OnChange: m.mode.Set, TestID: "import-mode", Options: []ui.Option[string]{
				{Value: writeInsert, Label: locales.Skip(cx), TestID: "import-skip"}, {Value: writeUpsert, Label: locales.Replace(cx), TestID: "import-replace"}}}},
		)}}
}
