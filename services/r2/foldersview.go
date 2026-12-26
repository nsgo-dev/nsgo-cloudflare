package r2

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// folderFromURL is the folder a file: URL of a drop names, if it names one.
func folderFromURL(uri string) (core.Directory, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return core.Directory{}, false
	}
	path := filepath.FromSlash(u.Path)
	if runtime.GOOS == "windows" {
		if u.Host != "" && u.Host != "localhost" {
			path = `\\` + u.Host + path
		} else {
			// The URL of C:\site is file:///C:/site.
			path = strings.TrimPrefix(path, `\`)
		}
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return core.Directory{}, false
	}
	return core.Directory{Name: filepath.Base(path), Path: path}, true
}

// choice is folders to ask about, and the keys that uploads were on their way to when the user chose them.
type choice struct {
	dirs   []core.Directory
	coming map[object]bool
}

// part is one of the folders to upload, whose files' keys start with name, its own with a slash.
type part struct {
	name  string
	dir   core.Directory
	found FolderContents
	// taken are the paths of the files whose keys the bucket has already, or an upload on its way brings.
	taken []string
}

// files are those to send, with what is there already or without it.
func (p part) files(replace bool) []FolderFile {
	if replace {
		return p.found.Files
	}
	return slices.DeleteFunc(slices.Clone(p.found.Files), func(f FolderFile) bool {
		_, there := slices.BinarySearch(p.taken, f.Path)
		return there
	})
}

// folderUpload is the dialog that says what of a folder is sent before it is, and asks once about what the bucket has already.
type folderUpload struct {
	*folder
	open *core.Signal[bool]
	// chosen is behind a pointer so that the same folders chosen again are read again.
	chosen  *core.Signal[*choice]
	parts   *core.Resource[[]part]
	replace *core.Signal[bool]
}

func newFolderUpload(p *folder) *folderUpload {
	cx := p.cx
	f := &folderUpload{folder: p, open: core.NewSignal(cx, false), chosen: core.NewSignal[*choice](cx, nil), replace: core.NewSignal(cx, false)}
	sameName := errors.New(locales.SameName(cx))
	f.parts = core.NewResource(cx, func() (*choice, bool) { c := f.chosen.Get(); return c, c != nil && f.open.Get() }, func(ctx context.Context, chosen *choice, _ core.ResourceInfo) ([]part, error) {
		var parts []part
		for _, d := range chosen.dirs {
			if slices.ContainsFunc(parts, func(p part) bool { return p.dir.Name == d.Name }) {
				return nil, sameName
			}
			one := part{name: d.Name + Delimiter, dir: d}
			if d.Name == "" || d.Name == string(filepath.Separator) {
				// A whole drive has no name of its own.
				one.name = ""
			}
			var err error
			if one.found, err = ReadFolder(ctx, d); err != nil {
				return nil, err
			}
			if one.taken, err = p.client.Taken(ctx, p.AccountID, p.bucket.Ref, p.prefix+one.name, one.found.Files); err != nil {
				return nil, err
			}
			for _, file := range one.found.Files {
				if chosen.coming[object{p.bucket.Ref, p.prefix + one.name + file.Path}] {
					one.taken = append(one.taken, file.Path)
				}
			}
			slices.Sort(one.taken)
			one.taken = slices.Compact(one.taken)
			parts = append(parts, one)
		}
		return parts, nil
	})
	return f
}

// pick asks for a folder.
func (f *folderUpload) pick() {
	f.cx.PickDirectories(core.PickDirectoriesOptions{}, func(dirs []core.Directory, err error) {
		kit.Fail(f.cx, err)
		f.show(dirs)
	})
}

// show asks about uploading dirs, if there are any.
func (f *folderUpload) show(dirs []core.Directory) {
	if len(dirs) > 0 {
		f.replace.Set(false)
		f.chosen.Set(&choice{dirs, f.files.coming()})
		f.open.Set(true)
	}
}

// ready has the folders once they are read.
func (f *folderUpload) ready() []part {
	parts, _ := f.parts.Get()
	if f.parts.Loading() || f.parts.Err() != nil {
		return nil
	}
	return parts
}

// sending is what goes when the user agrees, each file by its folder's name and its path in there.
func (f *folderUpload) sending() []FolderFile {
	var all []FolderFile
	for _, p := range f.ready() {
		for _, file := range p.files(f.replace.Get()) {
			all = append(all, FolderFile{p.name + file.Path, file.Size})
		}
	}
	return all
}

func (f *folderUpload) dialog(cx *core.Scope) core.Node {
	place := f.bucket.Name
	if f.prefix != "" {
		place = displayName(f.prefix)
	}
	sending := core.NewMemoFunc(cx, f.sending, nil).Get
	var going transfer
	return kit.Form{Open: f.open, Title: locales.UploadTo(cx, place), Action: locales.Upload(cx), TestID: "folder-upload",
		Valid: func() bool { return len(sending()) > 0 },
		Submit: func() func(context.Context) error {
			going = f.transfer()
			return func(context.Context) error { return nil }
		},
		Done:   func() { f.files.add(going) },
		Fields: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node { return f.about(cx, sending) })}}
}

// about says what is sent and what is not.
func (f *folderUpload) about(cx *core.Scope, sending func() []FolderFile) core.Node {
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	switch {
	case f.parts.Loading():
		return core.HStack(core.Style{Gap: 8}, ui.Spinner{Size: 14, Label: locales.ReadingFolder(cx)}, core.Text{Content: locales.ReadingFolder(cx), TestID: "folder-reading", Style: muted})
	case f.parts.Err() != nil:
		return core.Text{Content: kit.Explain(cx, f.parts.Err()), Role: core.RoleAlert, TestID: "folder-problem", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
	}
	files, taken := 0, 0
	var large, links []string
	for _, p := range f.ready() {
		files, taken = files+len(p.found.Files), taken+len(p.taken)
		for _, file := range p.found.TooLarge {
			large = append(large, p.name+file.Path)
		}
		for _, link := range p.found.Links {
			links = append(links, p.name+link)
		}
	}
	var rows []core.Node
	if files == 0 {
		rows = append(rows, core.Text{Content: locales.NothingToUpload(cx), TestID: "folder-nothing", Style: ui.TypeBody})
	} else {
		rows = append(rows, core.Text{TestID: "folder-size", Style: ui.TypeLabel, ContentFunc: func() string {
			size, list := int64(0), sending()
			for _, file := range list {
				size += file.Size
			}
			return locales.FolderHas(cx, len(list), kit.Bytes(cx, float64(size)))
		}}, fileList(cx, sending))
	}
	if taken > 0 {
		label := locales.AlreadyThere(cx, taken)
		rows = append(rows, kit.Field{Label: label, Control: ui.Tabs[bool]{Variant: ui.TabsSegmented, Equal: true, Label: label, Value: f.replace.Get, OnChange: f.replace.Set, TestID: "folder-taken", Options: []ui.Option[bool]{
			{Value: false, Label: locales.LeaveThem(cx), TestID: "folder-leave"}, {Value: true, Label: locales.Replace(cx), TestID: "folder-replace"}}}})
	}
	if len(large) > 0 {
		rows = append(rows, core.VStack(core.Style{Gap: 2}, core.Text{Content: locales.TooLargeLeft(cx, kit.Bytes(cx, float64(MaxUpload))), Style: muted},
			core.Text{Content: few(cx, large), Style: ui.TypeCaption, TestID: "folder-large"}))
	}
	if len(links) > 0 {
		rows = append(rows, core.Text{Content: locales.LinksLeft(cx, links[0]), Style: muted, TestID: "folder-links"})
	}
	return core.VStack(core.Style{Gap: 12}, rows...)
}

// fileList is what is sent. Only the rows that show are built.
func fileList(cx *core.Scope, files func() []FolderFile) core.Node {
	return ui.List{TestID: "folder-files", Label: locales.FilesToUpload(cx), EstimatedSize: 30, Count: func() int { return len(files()) }, Key: func(i int) any { return files()[i].Path },
		Style:     core.Style{Height: core.Pt(180), FlexShrink: core.NoShrink, BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
		ListStyle: core.Style{Padding: core.All(core.Zero)}, RowStyle: core.Style{Padding: core.Symmetric(6, 10), CornerRadius: core.Zero},
		Row: func(cx *core.Scope, row core.ListRow) core.Node {
			// The list may ask for a row that was just taken away, before it drops the cell.
			one := func() (f FolderFile) {
				if all := files(); row.Index() < len(all) {
					f = all[row.Index()]
				}
				return f
			}
			return core.HStack(core.Style{Gap: 12, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), JustifyContent: core.JustifySpaceBetween},
				core.Text{ContentFunc: func() string { return one().Path }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				core.Text{ContentFunc: func() string { return kit.Bytes(cx, float64(one().Size)) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})})
		}}
}

// transfer is the folders as one of the transfers.
func (f *folderUpload) transfer() transfer {
	b := &batch{under: f.prefix, keys: map[string]bool{}}
	var names []string
	for _, p := range core.Untracked(f.cx, f.ready) {
		if files := p.files(f.replace.GetUntracked()); len(files) > 0 {
			b.parts = append(b.parts, FolderUpload{Folder: p.dir, Files: files, Prefix: f.prefix + p.name})
			names = append(names, cmp.Or(f.prefix+p.name, f.bucket.Name))
			for _, file := range files {
				b.keys[f.prefix+p.name+file.Path] = true
			}
		}
	}
	bucket := f.bucket.Ref
	return transfer{Kind: upload, Bucket: bucket, Name: strings.Join(names, ", "), batch: b, work: func(ctx context.Context, c *Client, report func(sent, total int64)) error {
		return b.send(ctx, c, f.AccountID, bucket, report)
	}}
}

// batch is folders on their way to a bucket.
type batch struct {
	// under is the folder of the bucket they go to, which their files' names in a list leave out.
	under string
	// keys are those of all its files.
	keys map[string]bool
	// parts have the files that are not stored yet, so that a second send tries what failed in the first.
	parts []FolderUpload
	now   atomic.Pointer[batchProgress]
}

// batchProgress is how far a batch's last send is, Of its files.
type batchProgress struct {
	FolderProgress
	Of int
}

// progress is zero for no batch, and for one that never started.
func (b *batch) progress() batchProgress {
	if b != nil {
		if now := b.now.Load(); now != nil {
			return *now
		}
	}
	return batchProgress{}
}

func (b *batch) send(ctx context.Context, c *Client, accountID string, bucket Ref, report func(sent, total int64)) error {
	var before batchProgress
	size := int64(0)
	for _, p := range b.parts {
		before.Of += len(p.Files)
		for _, f := range p.Files {
			size += f.Size
		}
	}
	b.now.Store(&before)
	report(0, size)
	var failed []FileError
	for i := range b.parts {
		p := &b.parts[i]
		start := b.progress()
		p.Progress = func(now FolderProgress) {
			b.now.Store(&batchProgress{FolderProgress{start.Files + now.Files, start.Failed + now.Failed, start.Sent + now.Sent}, start.Of})
			report(start.Sent+now.Sent, size)
		}
		err := c.UploadFolder(ctx, accountID, bucket, *p)
		left, some := errors.AsType[*FolderError](err)
		if err != nil && !some {
			return err
		}
		p.Files = nil
		if some {
			for _, f := range left.Failed {
				p.Files = append(p.Files, f.FolderFile)
				f.Path = strings.TrimPrefix(p.Prefix, b.under) + f.Path
				failed = append(failed, f)
			}
		}
	}
	if len(failed) > 0 {
		return &FolderError{failed}
	}
	return nil
}

// canRetry reports whether sending what failed with err again could end better.
func canRetry(err error) bool {
	if left, ok := errors.AsType[*FolderError](err); ok {
		return slices.ContainsFunc(left.Failed, func(f FileError) bool { return canRetry(f.Err) })
	}
	return !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrKey)
}

// showLeft lists what of a folder failed with err.
func (t *transfers) showLeft(err error) {
	if left, ok := errors.AsType[*FolderError](err); ok {
		t.left.Set(left.Failed)
		t.listing.Set(true)
	}
}

func (t *transfers) leftDialog(cx *core.Scope) core.Node {
	return kit.Info{Open: t.listing, Title: locales.NotUploadedTitle(cx), TestID: "left", Children: []core.Node{
		ui.List{TestID: "left-files", Label: locales.NotUploadedTitle(cx), EstimatedSize: 50, Count: func() int { return len(t.left.Get()) }, Key: func(i int) any { return t.left.Get()[i].Path },
			Style:     core.Style{Height: core.Pt(240), FlexShrink: core.NoShrink, BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
			ListStyle: core.Style{Padding: core.All(core.Zero)}, RowStyle: core.Style{Padding: core.Symmetric(6, 10), CornerRadius: core.Zero},
			Row: func(cx *core.Scope, row core.ListRow) core.Node {
				one := func() (f FileError) {
					if all := t.left.Get(); row.Index() < len(all) {
						f = all[row.Index()]
					}
					return f
				}
				return core.VStack(core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					core.Text{ContentFunc: func() string { return one().Path }, Style: ui.TypeLabel},
					core.Text{ContentFunc: func() string {
						if err := one().Err; err != nil {
							return explain(cx, err)
						}
						return ""
					}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
			}}}}
}
