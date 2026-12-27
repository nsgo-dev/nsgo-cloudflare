package r2

import (
	"cmp"
	"context"
	"errors"
	"mime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// pageSize is how many objects and folders a page of a folder's list has.
const pageSize = 500

// entry is a row of a folder: an object, or a folder whose Key is its prefix.
type entry struct {
	Object
	Folder bool
}

// contents is what of a folder has loaded.
type contents struct {
	entries []entry
	cursor  string
}

func (c contents) with(l Listing) contents {
	// Later pages go under earlier ones, so rows never move while someone reads them.
	c.entries = slices.Clone(c.entries)
	for _, f := range l.Folders {
		c.entries = append(c.entries, entry{Object: Object{Key: f}, Folder: true})
	}
	for _, o := range l.Objects {
		c.entries = append(c.entries, entry{Object: o})
	}
	c.cursor = l.Cursor
	return c
}

// folder is the state of a page of objects.
type folder struct {
	*view
	cx     *core.Scope
	bucket Bucket
	prefix string

	// filter is what the names start with; asked follows it once typing rests.
	filter, asked *core.Signal[string]
	loaded        *core.Resource[contents]
	list          *core.LinkedSignal[contents]
	// pages is how many pages the list has, which a reload brings back.
	pages    atomic.Int32
	more     *kit.Task
	selected *core.LinkedSignal[map[string]bool]
	confirm  *kit.Confirm

	open   *core.Signal[bool]
	opened *core.Signal[Object]

	// charts is whether the bucket's metrics show in place of the objects, and metrics is nil in a folder, which has none.
	charts  *core.Signal[bool]
	metrics *metrics

	// folders is the dialog that uploads whole folders.
	folders *folderUpload
}

func (v *view) objectsPage(cx *core.Scope, r route) base.NavPage {
	p := &folder{view: v, cx: cx, bucket: r.Bucket, prefix: r.Prefix, filter: core.NewSignal(cx, ""), asked: core.NewSignal(cx, ""), more: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		open: core.NewSignal(cx, false), opened: core.NewSignal(cx, Object{}), charts: core.NewSignal(cx, false)}
	p.load()
	kit.Steady(cx, func() bool { return len(p.selected.Get()) > 0 })
	p.folders = newFolderUpload(p)
	if r.Prefix == "" {
		wanted := false
		p.metrics = v.newMetrics(cx, r.Bucket.Ref, func() bool {
			wanted = wanted || p.charts.Get()
			return wanted
		})
	}

	body := kit.Async[contents]{Resource: p.loaded,
		// A filter that matches nothing keeps its field.
		IsEmpty: func(c contents) bool {
			return len(c.entries) == 0 && c.cursor == "" && p.asked.Get() == "" && p.filter.Get() == ""
		},
		Empty: kit.Blank{Icon: lucide.FolderOpen, Title: locales.NoObjects(cx), TestID: "empty"}, Then: func(cx *core.Scope, _ func() contents) core.Node { return p.table(cx) }}
	title := r.Bucket.Name
	if r.Prefix != "" {
		title = displayName(r.Prefix)
	}
	links, share := p.linkDialogs(cx, false)
	uploadLinks, shareUpload := p.linkDialogs(cx, true)
	files := p.dropZone(cx, p.path(cx), body)
	return kit.Page{Title: title, Back: v.back, TestID: "objects",
		Body: core.Group{p.tabs(cx, files), p.dialog(cx, share), links, uploadLinks, p.folders.dialog(cx), p.confirm},
		Actions: []core.Node{
			kit.Refresh(cx, func() bool {
				if p.charts.Get() {
					return p.metrics.loading()
				}
				return p.loaded.Loading()
			}, func() {
				if p.charts.GetUntracked() {
					p.metrics.refetch()
					return
				}
				p.loaded.Refetch()
			}),
			ui.IconButton{Icon: lucide.Settings, Label: locales.Settings(cx), TestID: "settings", OnPress: func() { v.nav.Push(route{Page: pageSettings, Bucket: r.Bucket}) }},
			p.menu(cx, func() { shareUpload("") }),
			kit.New(ui.Button{Text: locales.Upload(cx), Icon: lucide.Upload, OnPress: func() { p.pick(stored{}) }, TestID: "upload"}),
		}}.Screen(cx)
}

// tabs puts the choice between files and the bucket's metrics over what is chosen, or in a folder is files alone.
func (p *folder) tabs(cx *core.Scope, files core.Node) core.Node {
	if p.metrics == nil {
		return files
	}
	return core.Group{
		kit.Strip(cx, ui.Tabs[bool]{Variant: ui.TabsUnderline, Label: p.bucket.Name, TestID: "tabs", Value: p.charts.Get, OnChange: p.charts.Set, Options: []ui.Option[bool]{
			{Value: false, Label: locales.Objects(cx), TestID: "tab-objects"}, {Value: true, Label: locales.Metrics(cx), TestID: "tab-metrics"}}}),
		core.Show{When: p.charts.Get, Then: p.metrics.tab, Else: func(*core.Scope) core.Node { return files }},
	}
}

// load sets up the list and what follows it.
func (p *folder) load() {
	type source struct {
		filter  string
		version int
	}
	var stop func() bool
	core.Watch(p.cx, p.filter.Get, func(f string) {
		if stop != nil {
			stop()
		}
		stop = p.cx.AfterFunc(250*time.Millisecond, func() {
			if f != p.asked.GetUntracked() {
				p.pages.Store(1)
				p.asked.Set(f)
			}
		})
	})
	p.pages.Store(1)
	p.loaded = core.NewResource(p.cx, func() (source, bool) { return source{p.asked.Get(), p.objects.Get()}, true }, func(ctx context.Context, s source, _ core.ResourceInfo) (contents, error) {
		var c contents
		for range p.pages.Load() {
			l, err := p.client.Objects(ctx, p.AccountID, p.bucket.Ref, Query{Prefix: p.prefix + s.filter, Delimiter: Delimiter, Cursor: c.cursor, Limit: pageSize})
			if err != nil {
				return contents{}, err
			}
			if c = c.with(l); c.cursor == "" {
				break
			}
		}
		return c, nil
	})
	p.list = core.NewLinkedSignalFunc(p.cx, func() contents { c, _ := p.loaded.Get(); return c }, nil)
	// What a reload or a filter took away is no longer selected.
	p.selected = core.NewLinkedSignalFunc(p.cx, func() map[string]bool { p.loaded.Get(); return nil }, nil)
}

// loadMore adds the list's next page to it.
func (p *folder) loadMore() {
	from := p.list.GetUntracked()
	if from.cursor == "" || p.loaded.Loading() {
		return
	}
	q := Query{Prefix: p.prefix + p.asked.GetUntracked(), Delimiter: Delimiter, Cursor: from.cursor, Limit: pageSize}
	var l Listing
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		l, err = p.client.Objects(ctx, p.AccountID, p.bucket.Ref, q)
		return err
	}, func() {
		// A reload meanwhile started the list over.
		if now := p.list.GetUntracked(); now.cursor == q.Cursor {
			p.pages.Add(1)
			p.list.Set(now.with(l))
		}
	})
}

// path is the way up from a folder, which the bucket's top does not need.
func (p *folder) path(cx *core.Scope) core.Node {
	if p.prefix == "" {
		return nil
	}
	parts := strings.SplitAfter(p.prefix, Delimiter)
	parts = parts[:len(parts)-1]
	items := []string{p.bucket.Name}
	for _, part := range parts {
		items = append(items, displayName(part))
	}
	return core.HStack(core.Style{Padding: core.Edges{Top: 8, Left: kit.Gutter - 4, Right: kit.Gutter}},
		ui.Breadcrumbs{Items: items, OnSelect: func(i int) { p.view.open(p.bucket, strings.Join(parts[:i], "")) }, TestID: "path"})
}

// dropZone takes files and folders dragged from other apps over children.
func (p *folder) dropZone(cx *core.Scope, children ...core.Node) core.Node {
	over := core.NewSignal(cx, false)
	children = slices.DeleteFunc(children, func(n core.Node) bool { return n == nil })
	return core.View{TestID: "drop", Style: ui.FillRest, OnFileDragEnter: func() { over.Set(true) }, OnFileDragLeave: func() { over.Set(false) },
		OnFileDrop: func(uris []string) {
			over.Set(false)
			var files []core.File
			var dirs []core.Directory
			for _, uri := range uris {
				if d, err := core.DirectoryFromURL(uri); err == nil {
					dirs = append(dirs, d)
					continue
				}
				f, err := core.FileFromURL(uri)
				if err != nil {
					kit.Fail(cx, errors.New(locales.OnlyFiles(p.view.cx)))
					continue
				}
				files = append(files, f)
			}
			p.upload(files, stored{})
			p.folders.show(dirs)
		},
		Children: append(children, core.Show{When: over.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{PointerEvents: core.PointerEventsNone, TestID: "drop-here", Style: core.Style{Position: core.Absolute, Top: core.Pt(6), Right: core.Pt(6), Bottom: core.Pt(6), Left: core.Pt(6),
				BorderWidth: 2, BorderColor: core.ColorAccent, CornerRadius: 10, Background: ui.Alpha(core.ColorAccent, 0.08)}}
		}})}
}

func (p *folder) table(cx *core.Scope) core.Node {
	rows := func() []entry { return p.list.Get().entries }
	width := core.NewSignal(cx, core.Points(0))
	// The table stacks its rows below this width too. What it puts under a name would start under the checkbox, so the name's cell writes it itself.
	narrow := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	column := core.VStack(ui.FillRest,
		core.Dynamic(func(cx *core.Scope) core.Node {
			if len(p.selected.Get()) > 0 {
				return nil
			}
			return kit.Bar(kit.Search(cx, p.filter, locales.StartsWith(cx)))
		}),
		core.Show{When: func() bool { return len(p.selected.Get()) > 0 }, Then: p.selectionBar},
		kit.Table[entry]{TestID: "object", Label: locales.Objects(cx), Rows: rows, Key: func(e entry) string { return e.Key }, Name: func(e entry) string {
			if narrow.Get() && !e.Folder {
				return displayName(e.Key) + ", " + sizeText(cx, e) + ", " + kit.Ago(cx, e.Modified)
			}
			return displayName(e.Key)
		},
			Acts: func(e entry) []kit.Act {
				if e.Folder {
					return nil
				}
				return []kit.Act{kit.Picking(cx, p.selected.Get()[e.Key], func(on bool) { p.pickRow(e.Key, on) })}
			},
			OnOpen: func(e entry) {
				if e.Folder {
					p.nav.Push(route{Page: pageObjects, Bucket: p.bucket, Prefix: e.Key})
					return
				}
				p.opened.Set(e.Object)
				p.open.Set(true)
			},
			OnLoadMore: func() {
				// After a failure the button below asks again, not every scroll.
				if core.Untracked(cx, p.more.Err) == nil {
					p.loadMore()
				}
			},
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoObjectMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[entry]{
				{Title: locales.Name(cx), Flex: 4, Cell: func(cx *core.Scope, row func() entry) core.Node { return p.nameCell(cx, row, narrow.Get) }},
				{Title: locales.Type(cx), Flex: 1.5, Wide: true, Text: func(e entry) string { return typeText(cx, e) }},
				{Title: locales.Size(cx), Width: 72, End: true, Wide: true, Text: func(e entry) string { return sizeText(cx, e) }},
				{Title: locales.Modified(cx), Width: 104, Wide: true, Text: func(e entry) string { return kit.Ago(cx, e.Modified) }},
			}},
		core.Show{When: func() bool { return p.list.Get().cursor != "" }, Then: p.moreBar},
	)
	column.OnLayout = func(b core.Bounds) { width.Set(b.Size.Width) }
	return column
}

func typeText(cx *core.Scope, e entry) string {
	if e.Folder {
		return locales.Folder(cx)
	}
	kind, _, _ := strings.Cut(e.ContentType, ";")
	return kind
}

func sizeText(cx *core.Scope, e entry) string {
	if e.Folder {
		return ""
	}
	return kit.Bytes(cx, float64(e.Size))
}

func (p *folder) nameCell(cx *core.Scope, row func() entry, narrow func() bool) core.Node {
	name := func() string {
		e := row()
		if e.Key == p.prefix && !e.Folder {
			// Some tools keep a folder by an empty object of its own name.
			return displayName(e.Key) + Delimiter
		}
		return displayName(e.Key)
	}
	return core.HStack(core.Style{Gap: 10, MinWidth: core.Pt(0)},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if row().Folder {
				// As large as the checkbox of the other rows.
				return core.View{Style: core.Style{Width: core.Pt(16), Height: core.Pt(24)}}
			}
			return ui.Checkbox{LabelFunc: func() string { return locales.Select(cx, name()) }, TestID: "select", Checked: func() bool { return p.selected.Get()[row().Key] }, OnChange: func(on bool) { p.pickRow(core.Untracked(cx, row).Key, on) }}
		}),
		core.Icon{SVGFunc: func() *core.SVG { return entryIcon(row())() }, StyleFunc: func() core.Style {
			color := core.ColorTextMuted
			if row().Folder {
				color = core.ColorAccent
			}
			return core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink, Color: color}
		}},
		core.VStack(core.Style{Gap: 2, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			core.Text{ContentFunc: name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel},
			core.Show{When: func() bool { return narrow() && !row().Folder }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string {
					return sizeText(cx, row()) + " · " + kit.Ago(cx, row().Modified)
				}, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
			}}),
	)
}

func entryIcon(e entry) func() *core.SVG {
	kind := e.ContentType
	switch {
	case e.Folder:
		return lucide.Folder
	case strings.HasPrefix(kind, "image/"):
		return lucide.FileImage
	case strings.Contains(kind, "zip") || strings.Contains(kind, "tar") || strings.Contains(kind, "compressed"):
		return lucide.FileArchive
	case showsText(e.Object):
		return lucide.FileText
	}
	return lucide.File
}

func (p *folder) pickRow(key string, on bool) {
	p.selected.Update(func(old map[string]bool) map[string]bool {
		now := map[string]bool{}
		for k := range old {
			now[k] = true
		}
		if delete(now, key); on {
			now[key] = true
		}
		return now
	})
}

// selectionBar takes the filter's place while objects are selected.
func (p *folder) selectionBar(cx *core.Scope) core.Node {
	files := func() []string {
		var keys []string
		for _, e := range p.list.Get().entries {
			if !e.Folder {
				keys = append(keys, e.Key)
			}
		}
		return keys
	}
	count := func() int { return len(p.selected.Get()) }
	all := func() bool { return count() == len(files()) }
	text := func() string { return locales.Selected(cx, count()) }
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
			now := map[string]bool{}
			if on {
				for _, k := range core.Untracked(cx, files) {
					now[k] = true
				}
			}
			p.selected.Set(now)
		}},
		core.Text{ContentFunc: text, Style: ui.TypeBody, TestID: "selected"}, core.Spacer(),
		ui.Button{Text: locales.Deselect(cx), Variant: ui.ButtonGhost, OnPress: func() { p.selected.Set(nil) }, TestID: "deselect"},
		ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "delete-selected", OnPress: func() {
			var keys []string
			for _, k := range core.Untracked(cx, files) {
				if p.selected.GetUntracked()[k] {
					keys = append(keys, k)
				}
			}
			p.delete(keys)
		}},
	)
}

// moreBar ends a list that is not whole.
func (p *folder) moreBar(cx *core.Scope) core.Node {
	return core.HStack(core.Style{Gap: 12, Padding: core.Symmetric(6, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, JustifyContent: core.JustifySpaceBetween},
		core.Text{ContentFunc: func() string {
			if err := p.more.Err(); err != nil {
				return kit.Explain(cx, err)
			}
			return locales.LoadedSoFar(cx, len(p.list.Get().entries))
		}, TestID: "loaded", StyleFunc: func() core.Style {
			color := core.ColorTextMuted
			if p.more.Err() != nil {
				color = core.ColorDanger
			}
			return ui.TypeCaption.Merge(core.Style{Color: color, FlexShrink: core.Shrink(1)})
		}},
		ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, Busy: p.more.Busy, OnPress: p.loadMore, TestID: "load-more"})
}

// delete asks, and deletes the objects at keys.
func (p *folder) delete(keys []string) {
	cx := p.view.cx
	if len(keys) == 0 {
		return
	}
	title, text := locales.DeleteOne(cx, displayName(keys[0])), locales.CannotUndo(cx)
	if len(keys) > 1 {
		title = locales.DeleteMany(cx, len(keys))
	}
	work, done := p.pastCatalog(p.confirm, p.bucket.Ref, func(ctx context.Context, c *Client) error {
		n, err := c.DeleteObjects(ctx, p.AccountID, p.bucket.Ref, keys)
		if err != nil && n > 0 {
			// Those already gone leave the list; asking again deletes the rest.
			cx.Post(func() { bump(p.objects) })
		}
		return err
	}, func() {
		kit.Notify(cx, locales.Deleted(cx, len(keys)))
		bump(p.objects)
	})
	p.confirm.Ask(title, text, kit.DeleteLabel(cx), work, done)
}

func (p *folder) menu(cx *core.Scope, shareUpload func()) core.Node {
	open, going, path := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, "")
	making, storing := core.NewSignal(cx, false), core.NewSignal(cx, false)
	items := []core.Node{ui.MenuItem{Text: locales.NewFolder(cx), Icon: lucide.FolderPlus, TestID: "new-folder", OnSelect: func() { making.Set(true) }},
		ui.MenuItem{Text: locales.UploadFolder(cx), Icon: lucide.FolderUp, TestID: "upload-folder", OnSelect: p.folders.pick},
		ui.MenuItem{Text: locales.UploadAs(cx), Icon: lucide.Upload, TestID: "upload-as", OnSelect: func() { storing.Set(true) }}, ui.MenuItem{Text: locales.GoTo(cx), Icon: lucide.FolderInput, TestID: "go-to", OnSelect: func() {
			path.Set(p.prefix)
			going.Set(true)
		}}, ui.MenuItem{Text: locales.ShareUpload(cx), Icon: lucide.Link, TestID: "share-upload", OnSelect: shareUpload}, kit.InDashboard(cx, kit.DashBucket.In(p.AccountID, cmp.Or(p.bucket.Jurisdiction, "default"), p.bucket.Name))}
	if p.prefix != "" {
		items = append(items, ui.MenuItem{Text: locales.DeleteFolder(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-folder", OnSelect: p.deleteFolder})
	}
	target := func() string {
		if t := strings.TrimSpace(path.Get()); t != "" {
			return strings.TrimSuffix(t, Delimiter) + Delimiter
		}
		return ""
	}
	return core.Group{kit.More(open, locales.More(cx), items...), p.folderForm(cx, making), p.uploadForm(cx, storing),
		// A folder is only the start of its objects' keys, so any may be opened, and the first upload makes it.
		kit.Form{Open: going, Title: locales.GoToTitle(cx), Action: locales.Open(cx), TestID: "go-form", Reads: true,
			Submit: func() func(context.Context) error { return func(context.Context) error { return nil } },
			Done:   func() { p.view.open(p.bucket, core.Untracked(cx, target)) },
			Fields: []core.Node{kit.TextField(locales.Path(cx), path, ui.Input{Placeholder: "images/2026/", TestID: "go-path"})}}}
}

// folderForm asks for the name of a new folder in this one.
func (p *folder) folderForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name := core.NewSignal(cx, "")
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			name.Set("")
		}
	})
	trimmed := func() string { return strings.Trim(strings.TrimSpace(name.Get()), Delimiter) }
	loaded := func() { bump(p.objects) }
	var written func()
	return kit.Form{Open: open, Title: locales.NewFolderTitle(cx), Action: locales.Make(cx), TestID: "folder-form", Reload: loaded,
		Valid: func() bool { return trimmed() != "" },
		Submit: func() func(context.Context) error {
			key := p.prefix + core.Untracked(cx, trimmed) + Delimiter
			taken := errors.New(locales.FolderExists(cx))
			var write func(ctx context.Context) error
			write, written = p.pastCatalog(p.confirm, p.bucket.Ref, func(ctx context.Context, c *Client) error {
				err := c.CreateFolder(ctx, p.AccountID, p.bucket.Ref, key)
				if errors.Is(err, ErrFolderExists) {
					return taken
				}
				return err
			}, loaded)
			return write
		},
		Done:   func() { written() },
		Fields: []core.Node{kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "folder-name"})}}
}

// uploadForm asks how files are stored before it asks which.
func (p *folder) uploadForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	kind, class := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			kind.Set("")
			class.Set("")
		}
	})
	wrong := func() bool {
		t := strings.TrimSpace(kind.Get())
		if t == "" {
			return false
		}
		whole, _, err := mime.ParseMediaType(t)
		return err != nil || !strings.Contains(whole, "/")
	}
	text := kit.TextField(locales.Type(cx), kind, ui.Input{Placeholder: locales.TypeOfFile(cx), AutoFocus: true, Invalid: wrong, TestID: "upload-type"})
	text.Rule = locales.TypeRule(cx)
	return kit.Form{Open: open, Title: locales.UploadAsTitle(cx), Action: locales.ChooseFiles(cx), TestID: "upload-form",
		Valid:  func() bool { return !wrong() },
		Submit: func() func(context.Context) error { return func(context.Context) error { return nil } },
		Done:   func() { p.pick(stored{kind: strings.TrimSpace(kind.GetUntracked()), class: class.GetUntracked()}) },
		Fields: []core.Node{text,
			kit.Field{Label: locales.StorageClass(cx), Control: ui.Select[string]{Label: locales.StorageClass(cx), Value: class.Get, OnChange: class.Set, Style: core.Style{Width: core.Pct(100)}, TestID: "upload-class",
				Options: append([]ui.Option[string]{{Label: locales.ClassOfBucket(cx)}}, classOptions(cx)...)}},
		}}
}

func (p *folder) deleteFolder() {
	cx := p.view.cx
	name := displayName(p.prefix)
	work, done := p.deletion(p.confirm, p.bucket.Ref, locales.DeletingFolder(cx, name), func(ctx context.Context, c *Client) (Job, error) {
		return c.DeleteFolder(ctx, p.AccountID, p.bucket.Ref, p.prefix)
	}, func() {
		p.nav.Remove(func(r route) bool {
			return r.Page == pageObjects && r.Bucket.Ref == p.bucket.Ref && strings.HasPrefix(r.Prefix, p.prefix)
		})
	})
	p.confirm.AskTyped(name, locales.DeleteFolderTitle(cx, name), locales.DeleteFolderText(cx, p.prefix), kit.DeleteLabel(cx), work, done)
}

// deletion is what a confirmation runs to have Cloudflare delete many objects: start makes the job, which then shows among the transfers, and done follows.
func (v *view) deletion(confirm *kit.Confirm, bucket Ref, name string, start func(ctx context.Context, c *Client) (Job, error), done func()) (func(ctx context.Context) error, func()) {
	var job Job
	force := false
	return v.pastCatalog(confirm, bucket, func(ctx context.Context, c *Client) (err error) {
		force = c.pastCatalog
		job, err = start(ctx, c)
		return err
	}, func() {
		v.files.add(transfer{Kind: deletion, Bucket: bucket, Name: name, force: force, work: func(ctx context.Context, c *Client, report func(sent, total int64)) error {
			// A job that ended badly stays so: trying again takes another.
			if job.Done() && !job.OK() {
				again, err := start(ctx, c)
				if err != nil {
					return err
				}
				job = again
			}
			last, err := c.WaitJob(ctx, v.AccountID, bucket, job.ID, func(j Job) { report(j.Deleted, 0) })
			if errors.Is(err, ErrJobEnded) {
				job = last
			}
			return err
		}})
		if done != nil {
			done()
		}
	})
}

// pastCatalog is what a confirmation or a task runs to change a bucket: work, then done. Where Basin Catalog has tables in the bucket it asks through confirm before work runs again without the check.
func (v *view) pastCatalog(confirm *kit.Confirm, bucket Ref, work func(ctx context.Context, c *Client) error, done func()) (func(ctx context.Context) error, func()) {
	conflict := false
	return func(ctx context.Context) error {
			err := work(ctx, v.client)
			if conflict = errors.Is(err, ErrCatalog); conflict {
				return nil
			}
			return err
		}, func() {
			if !conflict {
				done()
				return
			}
			confirm.Ask(locales.CatalogTitle(v.cx), locales.CatalogText(v.cx, bucket.Name), locales.CatalogAction(v.cx),
				func(ctx context.Context) error { return work(ctx, v.client.WithoutCatalogCheck()) }, done)
		}
}
