package r2

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type transferKind uint8

const (
	upload transferKind = iota
	download
	deletion
)

type transferState uint8

const (
	waiting transferState = iota
	running
	failed
	// checking is an upload whose name may be taken in the bucket. taken is one whose is, until the user says whether to replace what has it.
	checking
	taken
)

// transfer is a file or a folder of them on its way, or Cloudflare deleting a folder.
type transfer struct {
	ID     int
	Kind   transferKind
	Bucket Ref
	// Name is an object's key, or what a deletion is called.
	Name  string
	State transferState
	// Sent of Total bytes are through; a deletion counts objects, with no total.
	Sent, Total int64
	// Through is how many of a folder's files are.
	Through batchProgress
	Err     error

	// exists asks whether something in the bucket has the upload's name, and is nil once that is settled.
	exists func(ctx context.Context) (bool, error)
	// work runs on a goroutine of its own, sends its requests with c and reports from it.
	work func(ctx context.Context, c *Client, report func(sent, total int64)) error
	// batch has the files of a folder's upload, and is nil for all else.
	batch *batch
	// force changes the bucket even where Basin Catalog has tables in it.
	force bool
	// done runs once work succeeded, release once nothing needs the transfer's files anymore; either may be nil.
	done, release func()
	// cancel is set while exists or work runs, and ended closed once work has.
	cancel context.CancelFunc
	ended  chan struct{}
}

// sameObject reports whether both are uploads to one key, as those of two folders may be.
func (i transfer) sameObject(o transfer) bool {
	return i.Kind == upload && o.Kind == upload && (i.batch != nil && o.batch != nil || i.Bucket == o.Bucket && (i.stores(o.Name) || o.stores(i.Name)))
}

// stores reports whether an upload has a file for key.
func (i transfer) stores(key string) bool {
	if i.batch != nil {
		return i.batch.keys[key]
	}
	return i.Name == key
}

// object is where an upload goes.
type object struct {
	bucket Ref
	key    string
}

// transfers is the tray under the pages: what is on its way, a few files at a time, and what failed until it is dismissed.
type transfers struct {
	cx     *core.Scope
	client *Client
	items  *core.Signal[[]transfer]
	last   int
	// live are those whose work has not returned, also when they were taken off the list.
	live map[int]transfer
	// asked are the uploads the dialog asks about while asking holds.
	asked   *core.Signal[[]transfer]
	asking  *core.Signal[bool]
	confirm *kit.Confirm
	// uploaded and deleted count what ended well since the tray last had none of them going.
	uploaded, deleted int
	// lost is what the first of the uploads failed for since then, and into the bucket of the last.
	lost error
	into string
	// left is what of a folder failed, while the dialog that lists it shows.
	left    *core.Signal[[]FileError]
	listing *core.Signal[bool]
	// changed runs after a batch of uploads or a deletion changed a bucket.
	changed func()
}

func newTransfers(cx *core.Scope, client *Client, changed func()) *transfers {
	t := &transfers{cx: cx, client: client, items: core.NewSignalFunc[[]transfer](cx, nil, nil), live: map[int]transfer{}, asked: core.NewSignalFunc[[]transfer](cx, nil, nil),
		asking: core.NewSignal(cx, false), confirm: kit.NewConfirm(cx), left: core.NewSignalFunc[[]FileError](cx, nil, nil), listing: core.NewSignal(cx, false), changed: changed}
	// What failed only waits to be dismissed.
	kit.Hold(cx, func() bool {
		return slices.ContainsFunc(t.items.GetUntracked(), func(item transfer) bool { return item.State != failed && item.Kind != deletion })
	})
	cx.Cleanup(func() {
		for _, item := range t.items.GetUntracked() {
			if _, live := t.live[item.ID]; !live && item.release != nil {
				item.release()
			}
		}
		// Nothing posted to a scope that is gone runs, so finish will not come for these.
		for _, item := range t.live {
			if item.release != nil {
				go func() {
					<-item.ended
					item.release()
				}()
			}
		}
	})
	return t
}

// coming are the objects that uploads are on their way to.
func (t *transfers) coming() map[object]bool {
	coming := map[object]bool{}
	for _, item := range t.items.GetUntracked() {
		switch {
		case item.Kind != upload || item.State == failed:
		case item.batch != nil:
			for key := range item.batch.keys {
				coming[object{item.Bucket, key}] = true
			}
		default:
			coming[object{item.Bucket, item.Name}] = true
		}
	}
	return coming
}

func (t *transfers) add(items ...transfer) {
	list, coming := slices.Clone(t.items.GetUntracked()), t.coming()
	for _, item := range items {
		t.last++
		item.ID = t.last
		if item.Kind == upload {
			at := object{item.Bucket, item.Name}
			// What is on its way there already is replaced as much as what the bucket has.
			if item.State == checking && coming[at] {
				item.State, item.exists = taken, nil
			}
			coming[at] = true
		}
		list = append(list, item)
	}
	t.items.Set(list)
	t.start()
	t.ask()
}

// update changes the transfer of id, and reports whether it was still there.
func (t *transfers) update(id int, change func(*transfer)) bool {
	list := slices.Clone(t.items.GetUntracked())
	i := slices.IndexFunc(list, func(item transfer) bool { return item.ID == id })
	if i >= 0 {
		change(&list[i])
		t.items.Set(list)
	}
	return i >= 0
}

// remove takes the transfer of id off the list and reports whether it was there.
func (t *transfers) remove(id int) bool {
	old := t.items.GetUntracked()
	list := slices.DeleteFunc(slices.Clone(old), func(item transfer) bool { return item.ID == id })
	t.items.Set(list)
	return len(list) < len(old)
}

// start sends as many waiting transfers on their way, and asks about as many names, as may go at once. A deletion is Cloudflare's work and does not count.
func (t *transfers) start() {
	asking := 0
	var going []transfer
	for _, item := range t.items.GetUntracked() {
		switch {
		case item.State == checking && item.cancel != nil:
			asking++
		case item.State == running && item.Kind != deletion:
			going = append(going, item)
		}
	}
	for _, item := range t.items.GetUntracked() {
		switch {
		case item.State == checking && item.cancel == nil && asking < parallel:
			asking++
			t.check(item)
		case item.State != waiting:
		case item.Kind == deletion:
			t.run(item)
		// Two uploads to one key at once would leave whichever ends last.
		case len(going) < parallel && !slices.ContainsFunc(going, item.sameObject):
			going = append(going, item)
			t.run(item)
		}
	}
}

func (t *transfers) context() (context.Context, context.CancelFunc) {
	var parent context.Context
	t.cx.Run(func() { parent = t.cx.Context() })
	return context.WithCancel(parent)
}

// check finds out whether the upload's name is taken.
func (t *transfers) check(item transfer) {
	ctx, cancel := t.context()
	t.update(item.ID, func(i *transfer) { i.cancel, i.Err = cancel, nil })
	go func() {
		exists, err := item.exists(ctx)
		cancel()
		t.cx.Post(func() {
			t.update(item.ID, func(i *transfer) {
				switch i.cancel = nil; {
				case err != nil:
					i.State, i.Err = failed, err
				case exists:
					i.State, i.exists = taken, nil
				default:
					i.State, i.exists = waiting, nil
				}
			})
			t.start()
			t.ask()
			t.settle()
		})
	}()
}

// ask asks about all the uploads whose names are taken in one question, once every name is known.
func (t *transfers) ask() {
	if t.asking.GetUntracked() {
		return
	}
	var found []transfer
	for _, item := range t.items.GetUntracked() {
		switch item.State {
		case checking:
			return
		case taken:
			found = append(found, item)
		}
	}
	if len(found) > 0 {
		t.asked.Set(found)
		t.asking.Set(true)
	}
}

// answer replaces what has the names of the uploads asked about, or gives them up.
func (t *transfers) answer(replace bool) {
	t.asking.Set(false)
	for _, item := range t.asked.GetUntracked() {
		if replace {
			t.update(item.ID, func(i *transfer) { i.State = waiting })
		} else {
			t.stop(item.ID)
		}
	}
	t.start()
	t.ask()
}

func (t *transfers) run(item transfer) {
	ctx, cancel := t.context()
	item.ended = make(chan struct{})
	t.live[item.ID] = item
	t.update(item.ID, func(i *transfer) { i.State, i.cancel, i.Err = running, cancel, nil })
	client := t.client
	if item.force {
		client = client.WithoutCatalogCheck()
	}
	// Drawing every piece of a file would keep the window busy: what was reported last shows a few times a second.
	var sent, total atomic.Int64
	go func() {
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		type state struct {
			sent    int64
			through batchProgress
		}
		var shown state
		for {
			select {
			case <-item.ended:
				return
			case <-tick.C:
				now, of := state{sent.Load(), item.batch.progress()}, total.Load()
				if now != shown {
					shown = now
					t.cx.Post(func() {
						t.update(item.ID, func(i *transfer) { i.Sent, i.Total, i.Through = now.sent, of, now.through })
					})
				}
			}
		}
	}()
	go func() {
		err := item.work(ctx, client, func(now, of int64) { sent.Store(now); total.Store(of) })
		cancel()
		close(item.ended)
		t.cx.Post(func() { t.finish(item, err) })
	}()
}

func (t *transfers) finish(item transfer, err error) {
	delete(t.live, item.ID)
	if item.Kind == upload {
		t.into = item.Bucket.Name
	}
	// Those of a folder are in the bucket also when others failed or the rest was stopped.
	t.uploaded += item.batch.progress().Files
	if err != nil && session.KindOf(err) != session.KindCanceled && t.update(item.ID, func(i *transfer) { i.State, i.cancel, i.Err = failed, nil, err }) {
		if item.Kind == upload && t.lost == nil {
			t.lost = err
		}
		t.start()
		t.settle()
		return
	}
	if t.remove(item.ID); err == nil {
		switch item.Kind {
		case upload:
			if item.batch == nil {
				t.uploaded++
			}
		case deletion:
			t.deleted++
		}
		if item.done != nil {
			item.done()
		}
	}
	if item.release != nil {
		item.release()
	}
	t.start()
	t.settle()
}

// settle tells of a batch once none of it is still going.
func (t *transfers) settle() {
	going := func(kind transferKind) bool {
		return slices.ContainsFunc(t.items.GetUntracked(), func(i transfer) bool { return i.Kind == kind && i.State != failed && i.State != taken })
	}
	changed := false
	if (t.uploaded > 0 || t.lost != nil) && !going(upload) {
		// Any of them that failed is what the user comes back for.
		why := ""
		if t.lost != nil {
			why = core.Untracked(t.cx, func() string { return explain(t.cx, t.lost) })
		}
		kit.TellWork(t.cx, kit.Uploading, t.into, t.into, why, t.lost != nil)
		t.lost = nil
	}
	if t.uploaded > 0 && !going(upload) {
		kit.Notify(t.cx, locales.Uploaded(t.cx, t.uploaded))
		t.uploaded, changed = 0, true
	}
	if t.deleted > 0 && !going(deletion) {
		kit.Notify(t.cx, locales.FolderDeleted(t.cx))
		t.deleted, changed = 0, true
	}
	if changed {
		t.changed()
	}
}

// stop cancels a transfer that goes or waits, and dismisses one that failed.
func (t *transfers) stop(id int) {
	list := t.items.GetUntracked()
	i := slices.IndexFunc(list, func(item transfer) bool { return item.ID == id })
	if i < 0 {
		return
	}
	item := list[i]
	t.remove(id)
	if item.State == running {
		// finish releases its files, once nothing reads them.
		item.cancel()
		return
	}
	if item.cancel != nil {
		item.cancel()
	}
	if item.release != nil {
		item.release()
	}
	t.settle()
}

func (t *transfers) stopAll() {
	for _, item := range t.items.GetUntracked() {
		// Cloudflare goes on deleting whether anyone watches or not.
		if item.Kind != deletion || item.State == failed {
			t.stop(item.ID)
		}
	}
}

// retry goes on with a transfer that failed. Where Basin Catalog was in the way it asks first, once for all of the bucket's.
func (t *transfers) retry(id int) {
	again := func(i *transfer) {
		i.Through = batchProgress{}
		if i.State, i.Sent, i.Err = waiting, 0, nil; i.exists != nil {
			i.State = checking
		}
	}
	list := t.items.GetUntracked()
	at := slices.IndexFunc(list, func(item transfer) bool { return item.ID == id })
	if at < 0 {
		return
	}
	if !errors.Is(list[at].Err, ErrCatalog) {
		t.update(id, again)
		t.start()
		return
	}
	bucket := list[at].Bucket
	t.confirm.Ask(locales.CatalogTitle(t.cx), locales.CatalogText(t.cx, bucket.Name), locales.CatalogAction(t.cx), func(context.Context) error { return nil }, func() {
		for _, item := range t.items.GetUntracked() {
			if item.State == failed && item.Bucket == bucket && errors.Is(item.Err, ErrCatalog) {
				t.update(item.ID, func(i *transfer) {
					again(i)
					i.force = true
				})
			}
		}
		t.start()
	})
}

// Render implements core.Node.
func (t *transfers) Render(cx *core.Scope) core.Node {
	count := core.NewMemo(cx, func() int { return len(t.items.Get()) })
	return core.Group{t.question(cx), t.confirm, t.leftDialog(cx), core.Show{When: func() bool { return count.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "transfers", Role: core.RoleStatus, Style: core.Style{Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, Background: ui.ColorInset, FlexShrink: core.NoShrink}, Children: []core.Node{
			core.Show{When: func() bool { return count.Get() > 1 }, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{Padding: core.Edges{Top: 6, Left: kit.Gutter, Right: kit.Gutter}, JustifyContent: core.JustifySpaceBetween},
					core.Text{ContentFunc: func() string { return locales.Transfers(cx, count.Get()) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
					ui.Button{Text: locales.CancelAll(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, OnPress: t.stopAll, TestID: "cancel-all"})
			}},
			core.Scroll{Style: core.Style{MaxHeight: core.Pt(188)}, Children: []core.Node{
				// Someone may drop thousands of files at once: only the rows that show are built.
				core.List{Viewport: core.ListViewportParent, EstimatedSize: 44, Count: count.Get, Key: func(i int) any { return t.items.Get()[i].ID }, Row: func(cx *core.Scope, r core.ListRow) core.Node {
					item := func() transfer {
						if all, i := t.items.Get(), r.Index(); i < len(all) {
							return all[i]
						}
						return transfer{}
					}
					id := core.NewMemo(cx, func() int { return item().ID })
					return core.Dynamic(func(cx *core.Scope) core.Node {
						id.Get()
						return t.row(cx, item)
					})
				}},
			}},
		}}
	}}}
}

// few is names on lines of their own, and how many more there are than a dialog has room for.
func few(cx *core.Scope, names []string) string {
	if n := len(names); n > 8 {
		names = append(names[:7:7], locales.AndMore(cx, n-7))
	}
	return strings.Join(names, "\n")
}

// question asks whether to replace what has the names of uploads.
func (t *transfers) question(cx *core.Scope) core.Node {
	kit.Covers(cx, t.asking.Get)
	return ui.Dialog{Open: t.asking.Get, OnOpenChange: func(open bool, _ base.Reason) {
		if !open && t.asking.GetUntracked() {
			t.answer(false)
		}
	}, Role: core.RoleAlertDialog, NoCloseOnBackdropPress: true, TestID: "replace",
		TitleFunc: func() string {
			asked := t.asked.Get()
			if len(asked) == 1 {
				return locales.ReplaceOne(cx, asked[0].Name)
			}
			return locales.ReplaceMany(cx, len(asked))
		},
		DescriptionFunc: func() string {
			asked := t.asked.Get()
			if len(asked) == 1 {
				return locales.CannotUndo(cx)
			}
			var names []string
			for _, item := range asked {
				names = append(names, item.Name)
			}
			return few(cx, names)
		},
		Footer: []core.Node{
			ui.Button{Text: kit.CancelLabel(cx), Variant: ui.ButtonSecondary, OnPress: func() { t.answer(false) }, TestID: "replace-cancel"},
			ui.Button{Text: locales.Replace(cx), Variant: ui.ButtonDanger, OnPress: func() { t.answer(true) }, TestID: "replace-action"},
		}}
}

func (t *transfers) row(cx *core.Scope, item func() transfer) core.Node {
	first := core.Untracked(cx, item)
	icon := map[transferKind]func() *core.SVG{upload: lucide.Upload, download: lucide.Download, deletion: lucide.Trash}[first.Kind]
	if first.batch != nil {
		icon = lucide.FolderUp
	}
	hasFailed := core.NewMemo(cx, func() bool { return item().State == failed })
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})
	return core.HStack(core.Style{Gap: 10, Padding: core.Symmetric(6, kit.Gutter), MinHeight: core.Pt(44)},
		core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorTextMuted, FlexShrink: core.NoShrink}},
		core.VStack(core.Style{Gap: 5, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween},
				core.Text{Content: first.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				core.Text{ContentFunc: func() string { return t.progressText(cx, item()) }, Style: muted}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if hasFailed.Get() {
					return core.Text{ContentFunc: func() string {
						if err := item().Err; err != nil {
							return explain(cx, err)
						}
						return ""
					}, Role: core.RoleAlert, TestID: "transfer-error", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
				}
				return ui.Progress{Label: first.Name, Value: func() float32 {
					if i := item(); i.Total > 0 {
						return float32(100 * float64(i.Sent) / float64(i.Total))
					}
					return 0
				}, Indeterminate: func() bool { i := item(); return i.State == running && i.Total == 0 }}
			}),
		),
		core.Show{When: func() bool { return first.batch != nil && hasFailed.Get() }, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.List, Label: locales.ShowLeft(cx), OnPress: func() { t.showLeft(core.Untracked(cx, item).Err) }, TestID: "transfer-left"}
		}},
		core.Show{When: func() bool { i := item(); return i.State == failed && canRetry(i.Err) }, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.RotateCw, Label: locales.TryAgain(cx), OnPress: func() { t.retry(first.ID) }, TestID: "transfer-retry"}
		}},
		core.Show{When: func() bool { return first.Kind != deletion || hasFailed.Get() }, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.X, LabelFunc: func() string {
				if hasFailed.Get() {
					return locales.Dismiss(cx)
				}
				if first.batch != nil {
					return locales.Stop(cx)
				}
				return kit.CancelLabel(cx)
			}, OnPress: func() { t.stop(first.ID) }, TestID: "transfer-stop"}
		}},
	)
}

func (t *transfers) progressText(cx *core.Scope, i transfer) string {
	switch {
	case i.State == failed:
		return ""
	case i.State != running:
		return locales.Waiting(cx)
	case i.Kind == deletion:
		return locales.DeletedSoFar(cx, int(i.Sent))
	case i.Through.Failed > 0:
		return locales.FilesOfFailed(cx, kit.Count(cx, float64(i.Through.Files)), i.Through.Of, kit.Count(cx, float64(i.Through.Failed)))
	case i.Through.Of > 0:
		return locales.FilesOf(cx, kit.Count(cx, float64(i.Through.Files)), i.Through.Of)
	case i.Total > 0:
		return locales.SentOf(cx, kit.Bytes(cx, float64(i.Sent)), kit.Bytes(cx, float64(i.Total)))
	}
	return ""
}

// stored is how files are stored: with a content type other than their own, and in another storage class than the bucket's, unless empty.
type stored struct{ kind, class string }

// pick asks for files to upload to the folder.
func (p *folder) pick(as stored) {
	p.cx.PickFiles(core.PickFilesOptions{Multiple: true, Button: locales.Upload(p.cx)}, func(files []core.File, err error) {
		kit.Fail(p.cx, err)
		p.upload(files, as)
	})
}

// discard removes the copy a phone's picker made of f.
func discard(f core.File) {
	if f.Temporary {
		_ = os.Remove(f.Path)
	}
}

// upload puts files among the transfers, which ask about those whose names are taken in the folder.
func (p *folder) upload(files []core.File, as stored) {
	var items []transfer
	for _, f := range files {
		key := p.prefix + f.Name
		item := transfer{Kind: upload, Bucket: p.bucket.Ref, Name: key, Total: f.Size, release: func() { discard(f) }, work: func(ctx context.Context, c *Client, report func(sent, total int64)) error {
			if f.Size > MaxUpload {
				return ErrTooLarge
			}
			body, err := f.Open()
			if err != nil {
				return err
			}
			defer body.Close()
			_, err = c.Upload(ctx, p.AccountID, p.bucket.Ref, Upload{Key: key, Body: body, Size: f.Size, ContentType: cmp.Or(as.kind, f.MIME), StorageClass: as.class, Progress: func(sent int64) { report(sent, f.Size) }})
			return err
		}}
		if f.Size <= MaxUpload {
			item.State, item.exists = checking, func(ctx context.Context) (bool, error) { return p.client.Exists(ctx, p.AccountID, p.bucket.Ref, key) }
		}
		items = append(items, item)
	}
	p.files.add(items...)
}

// fileName is a name a file system takes for an object.
func fileName(key string) string {
	name := Name(key)
	if runtime.GOOS == "windows" {
		name = strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`\/:*?"<>|`, r) {
				return '_'
			}
			return r
		}, name)
	}
	return kit.FileName(name, "object")
}

// download asks where to and streams the object there. Phones choose where only once the file is whole.
func (v *view) download(bucket Ref, o Object) {
	cx, name := v.cx, fileName(o.Key)
	item := func(path string, done, release func()) transfer {
		return transfer{Kind: download, Bucket: bucket, Name: o.Key, Total: o.Size, done: done, release: release, work: func(ctx context.Context, c *Client, report func(sent, total int64)) error {
			return c.DownloadTo(ctx, v.AccountID, bucket, o.Key, path, func(received, _ int64) { report(received, o.Size) })
		}}
	}
	cx.ChooseSaveDestination(core.SaveOptions{Name: name, MIME: o.ContentType}, func(path string, err error) {
		switch {
		case err == nil && path != "":
			v.files.add(item(path, func() { kit.Notify(cx, locales.Downloaded(cx, name)) }, nil))
		case errors.Is(err, errors.ErrUnsupported):
			dir, err := os.MkdirTemp(cx.CacheDir(), "r2-")
			if err != nil {
				kit.Fail(cx, err)
				return
			}
			path := filepath.Join(dir, "object")
			// The save takes the file after the transfer is over, so it cleans up itself.
			saving := false
			v.files.add(item(path, func() {
				saving = true
				cx.SaveFile(core.SaveOptions{Path: path, Name: name, MIME: o.ContentType}, func(_ bool, _ string, err error) {
					_ = os.RemoveAll(dir)
					kit.Fail(cx, err)
				})
			}, func() {
				if !saving {
					_ = os.RemoveAll(dir)
				}
			}))
		default:
			kit.Fail(cx, err)
		}
	})
}
