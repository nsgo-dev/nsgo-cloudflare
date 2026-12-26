package kv

import (
	"cmp"
	"context"
	"errors"
	"io"
	"iter"
	"os"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv/locales"
)

const (
	leaveExisting   = "leave"
	replaceExisting = "replace"
)

// contents is what a file to import holds, as checked before anything is sent.
type contents struct {
	keys int
	// existing are the names it has that the namespace has too, and fresh how many keys have another. A file can name a key twice.
	existing []string
	fresh    int
}

// importing is the dialog that writes the keys of a file to the namespace. It reads the whole file first and looks for its keys in the namespace, so that a bad key is found and what is there is asked about before anything is sent.
type importing struct {
	k    *keysPage
	open *core.Signal[bool]
	file *core.Signal[core.File]
	mode *core.Signal[string]
	// found is nil until the file is checked.
	found *core.Signal[*contents]
	// written and expired count the keys done with, and failed are those to try again, which alone go the next time.
	written, expired *core.Signal[int]
	failed           *core.Signal[[]string]
	check            *kit.Task
}

func newImporting(k *keysPage) *importing {
	cx := k.cx
	m := &importing{k: k, open: core.NewSignal(cx, false), file: core.NewSignalFunc(cx, core.File{}, nil), mode: core.NewSignal(cx, leaveExisting), found: core.NewSignal[*contents](cx, nil),
		written: core.NewSignal(cx, 0), expired: core.NewSignal(cx, 0), failed: core.NewSignalFunc(cx, []string(nil), nil), check: kit.NewTask(cx)}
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
	k := m.k
	k.cx.PickFiles(core.PickFilesOptions{Types: []string{".json"}, TypesName: "JSON", Button: locales.Import(k.cx)}, func(files []core.File, err error) {
		kit.Fail(k.page.cx, err)
		if len(files) == 0 {
			return
		}
		file := files[0]
		k.cx.Batch(func() {
			m.file.Set(file)
			m.mode.Set(leaveExisting)
			m.found.Set(nil)
			m.start()
			m.open.Set(true)
		})
		var found contents
		m.check.RunQuiet(func(ctx context.Context) error {
			var names []string
			for e, err := range entriesOf(ctx, file) {
				if err != nil {
					return err
				}
				names = append(names, e.Name)
			}
			existing, err := k.client.Existing(ctx, k.AccountID, k.ns.ID, names)
			found = contents{keys: len(names), existing: existing}
			for _, name := range names {
				if _, here := slices.BinarySearch(existing, name); !here {
					found.fresh++
				}
			}
			return err
		}, func() {
			if m.open.GetUntracked() && m.file.GetUntracked().Path == file.Path {
				m.found.Set(&found)
			}
		})
	})
}

// start counts from nothing.
func (m *importing) start() {
	m.written.Set(0)
	m.expired.Set(0)
	m.failed.Set(nil)
}

// entriesOf reads a file's keys until ctx ends.
func entriesOf(ctx context.Context, file core.File) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		f, err := file.Open()
		if err != nil {
			yield(Entry{}, err)
			return
		}
		defer f.Close()
		for e, err := range ReadJSON(f) {
			if !yield(e, cmp.Or(ctx.Err(), err)) {
				return
			}
		}
	}
}

// sending are the names to leave out, or when only is set those to send.
func (m *importing) sending() (names map[string]bool, only bool) {
	list := m.failed.GetUntracked()
	if only = len(list) > 0; !only && m.mode.GetUntracked() == leaveExisting {
		list = m.found.GetUntracked().existing
	}
	names = make(map[string]bool, len(list))
	for _, name := range list {
		names[name] = true
	}
	return names, only
}

// left is how many keys the button sends.
func (m *importing) left() int {
	if n := len(m.failed.Get()); n > 0 {
		return n
	}
	found := m.found.Get()
	switch {
	case found == nil:
		return 0
	case m.mode.Get() == leaveExisting:
		return found.fresh
	}
	return found.keys
}

// Render implements core.Node.
func (m *importing) Render(cx *core.Scope) core.Node {
	k := m.k
	muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})
	state := core.NewMemo(cx, func() string {
		switch found := m.found.Get(); {
		case m.check.Err() != nil:
			return "failed"
		case found == nil:
			return "checking"
		case found.keys == 0:
			return "empty"
		}
		return "ready"
	})
	all := 0
	return kit.Form{Open: m.open, Title: locales.ImportKeys(cx), Action: locales.Import(cx), TestID: "import-form", Reload: k.first.Refetch, Ends: kit.TellEnd(cx, kit.Importing, func() string { return m.file.Get().Name }),
		Valid: func() bool { return state.Get() == "ready" && m.left() > 0 },
		Submit: func() func(ctx context.Context) error {
			file := m.file.GetUntracked()
			names, only := m.sending()
			words := locales.For(k.page.cx)
			all = core.Untracked(cx, m.left)
			m.start()
			return func(ctx context.Context) error {
				entries := func(yield func(Entry, error) bool) {
					for e, err := range entriesOf(ctx, file) {
						if err == nil && names[e.Name] != only {
							continue
						}
						if !yield(e, err) {
							return
						}
					}
				}
				done, err := k.client.PutAll(ctx, k.AccountID, k.ns.ID, entries, func(w Written) {
					k.cx.Post(func() {
						k.put(w.Keys...)
						if m.file.GetUntracked().Path == file.Path {
							m.written.Set(m.written.GetUntracked() + len(w.Keys))
							m.expired.Set(m.expired.GetUntracked() + len(w.Expired))
						}
					})
				})
				if err == nil && len(done.Failed) > 0 {
					// After an error there are keys never sent, so the whole file goes again.
					k.cx.Post(func() {
						if m.file.GetUntracked().Path == file.Path {
							m.failed.Set(done.Failed)
						}
					})
					return errors.New(words.NotWritten(len(done.Failed)))
				}
				return err
			}
		},
		Done: func() {
			text := locales.Imported(k.page.cx, m.written.GetUntracked())
			if n := m.expired.GetUntracked(); n > 0 {
				text = locales.ImportedExpired(k.page.cx, m.written.GetUntracked(), n)
			}
			kit.Notify(k.page.cx, text)
		},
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
						if n := m.written.Get(); n > 0 {
							return locales.WrittenOf(cx, kit.Count(cx, float64(n)), kit.Count(cx, float64(all)))
						}
						return locales.Count(cx, m.found.Get().keys) + " · " + kit.Bytes(cx, float64(m.file.Get().Size))
					}}
				})),
			core.Show{When: func() bool { return state.Get() == "ready" && len(m.found.Get().existing) > 0 }, Then: func(cx *core.Scope) core.Node {
				label := locales.AlreadyHere(cx, len(m.found.Get().existing))
				return core.View{TestID: "import-existing", Children: []core.Node{kit.Field{Label: label, Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: label, Value: m.mode.Get, OnChange: m.mode.Set, TestID: "import-mode", Options: []ui.Option[string]{
					{Value: leaveExisting, Label: locales.LeaveThem(cx), TestID: "import-leave"}, {Value: replaceExisting, Label: locales.ReplaceThem(cx), TestID: "import-replace"}}}}}}
			}},
			core.Show{When: func() bool { return len(m.failed.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				names := func() string { return strings.Join(m.failed.Get(), "\n") }
				return kit.Field{Label: locales.NotWrittenKeys(cx), Control: core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
					core.Scroll{Style: core.Style{MaxHeight: core.Pt(160), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
						core.Text{ContentFunc: names, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "import-failed"}}},
					kit.CopyButton(cx, locales.NotWrittenKeys(cx), names))}
			}},
		)}}
}

// explain is why the file cannot be sent, in the user's language.
func (m *importing) explain(cx *core.Scope, err error) string {
	bad, ok := errors.AsType[*PairError](err)
	if !ok {
		return kit.Explain(cx, err)
	}
	n := kit.Count(cx, float64(bad.N))
	switch bad.Problem {
	case NotPair:
		return locales.NotPair(cx, n)
	case BadKey:
		return locales.FileKey(cx, n)
	case BadBase64:
		return locales.FileBase64(cx, bad.Key)
	case LongValue:
		return locales.FileValue(cx, bad.Key)
	case LongMetadata:
		return locales.FileMetadata(cx, bad.Key)
	case ShortTTL:
		return locales.FileTtl(cx, bad.Key)
	}
	return locales.NotList(cx)
}

// exporting is the dialog that writes keys with their values to a file. The user says where once it is whole.
type exporting struct {
	k    *keysPage
	open *core.Signal[bool]
	// keys are the selected ones, nil for all that the list's prefix leaves.
	keys *core.Signal[[]Key]
	read *core.Signal[int]
}

func newExporting(k *keysPage) *exporting {
	return &exporting{k: k, open: core.NewSignal(k.cx, false), keys: core.NewSignalFunc(k.cx, []Key(nil), nil), read: core.NewSignal(k.cx, 0)}
}

func (x *exporting) show(keys []Key) {
	x.keys.Set(keys)
	x.read.Set(0)
	x.open.Set(true)
}

// Render implements core.Node.
func (x *exporting) Render(cx *core.Scope) core.Node {
	k := x.k
	var file core.SaveOptions
	var handed func() bool
	return kit.Form{Open: x.open, Title: locales.ExportKeys(cx), Action: locales.Export(cx), TestID: "export-form", Reads: true, Ends: kit.TellEnd(cx, kit.Exporting, k.title.Get),
		Submit: func() func(ctx context.Context) error {
			x.read.Set(0)
			prefix, chosen := k.prefix.GetUntracked(), x.keys.GetUntracked()
			file = core.SaveOptions{Name: kit.FileName(k.title.GetUntracked(), "namespace") + ".json", MIME: "application/json"}
			dir := k.cx.CacheDir()
			var page context.Context
			k.cx.Run(func() { page = k.cx.Context() })
			return func(ctx context.Context) error {
				keys := k.client.All(ctx, k.AccountID, k.ns.ID, prefix)
				if chosen != nil {
					keys = func(yield func(Key, error) bool) {
						for _, key := range chosen {
							if !yield(key, nil) {
								return
							}
						}
					}
				}
				path, err := exportTo(dir, func(w io.Writer) error {
					_, err := k.client.Export(ctx, k.AccountID, k.ns.ID, keys, w, func(n int) { k.cx.Post(func() { x.read.Set(n) }) })
					return err
				})
				if err != nil {
					return err
				}
				file.Path = path
				// A page left from here on never hears of the file.
				handed = context.AfterFunc(page, func() { _ = os.Remove(path) })
				return nil
			}
		},
		Done: func() {
			handed()
			k.cx.SaveFile(file, func(_ bool, _ string, err error) {
				_ = os.Remove(file.Path)
				kit.Fail(k.page.cx, err)
			})
		},
		Fields: []core.Node{core.VStack(core.Style{Gap: 2},
			core.Text{TestID: "export-what", MaxLines: 2, Style: ui.TypeLabel, ContentFunc: func() string {
				if keys := x.keys.Get(); keys != nil {
					return locales.ChosenKeys(cx, len(keys))
				}
				if prefix := k.prefix.Get(); prefix != "" {
					return locales.EveryKeyWith(cx, prefix)
				}
				return locales.EveryKey(cx)
			}},
			core.Show{When: func() bool { return x.read.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "export-read", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string { return locales.KeysRead(cx, x.read.Get()) }}
			}},
		)}}
}

// exportTo writes what write does to a new file in dir that only the user can read, and leaves nothing of it when that fails.
func exportTo(dir string, write func(io.Writer) error) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "kv-export-*.json")
	if err != nil {
		return "", err
	}
	if err = errors.Join(write(f), f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
