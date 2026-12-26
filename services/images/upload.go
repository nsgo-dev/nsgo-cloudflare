package images

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images/locales"
)

const (
	fromFiles   = "files"
	fromAddress = "address"
	// maxID is how long an image's own ID may be.
	maxID = 1024
)

// uploading is the dialog that stores pictures: files, which leave it as each is stored, or one from the web.
type uploading struct {
	*page
	open    *core.Signal[bool]
	source  *core.Signal[string]
	files   *core.Signal[[]core.File]
	address *core.Signal[string]
	id      *core.Signal[string]
	private *core.Signal[bool]
	// stored counts those of this opening.
	stored int
}

func newUploading(p *page) *uploading {
	cx := p.cx
	u := &uploading{page: p, open: core.NewSignal(cx, false), source: core.NewSignal(cx, fromFiles), files: core.NewSignalFunc(cx, []core.File(nil), nil), address: core.NewSignal(cx, ""), id: core.NewSignal(cx, ""), private: core.NewSignal(cx, false)}
	discardAll := func() {
		for _, f := range u.files.GetUntracked() {
			discard(f)
		}
	}
	core.Watch(cx, u.open.Get, func(open bool) {
		if open {
			return
		}
		discardAll()
		u.files.Set(nil)
		if u.stored > 0 {
			p.reload()
		}
	})
	cx.Cleanup(discardAll)
	return u
}

// discard removes the copy a phone's picker made of f.
func discard(f core.File) {
	if f.Temporary {
		_ = os.Remove(f.Path)
	}
}

// show opens the dialog on files, those dropped on the page.
func (u *uploading) show(files []core.File) {
	u.cx.Batch(func() {
		u.stored = 0
		u.source.Set(fromFiles)
		u.files.Set(files)
		u.address.Set("")
		u.id.Set("")
		u.private.Set(false)
		u.open.Set(true)
	})
}

// pick adds files to those the dialog has.
func (u *uploading) pick() {
	u.cx.PickFiles(core.PickFilesOptions{Types: []string{"image/*"}, TypesName: locales.Images(u.cx), Multiple: true}, func(files []core.File, err error) {
		kit.Fail(u.cx, err)
		if u.open.GetUntracked() {
			u.files.Set(slices.Concat(u.files.GetUntracked(), files))
			return
		}
		for _, f := range files {
			discard(f)
		}
	})
}

func (u *uploading) remove(i int) {
	files := slices.Clone(u.files.GetUntracked())
	discard(files[i])
	u.files.Set(slices.Delete(files, i, i+1))
}

// webAddress is text as an address Cloudflare can fetch, "" when it is none.
func webAddress(text string) string {
	a, err := url.Parse(strings.TrimSpace(text))
	if err != nil || a.Scheme != "http" && a.Scheme != "https" || a.Host == "" {
		return ""
	}
	return input.Address(a)
}

// lastPart is what the picture at address is called, without the signature that the address may end with.
func lastPart(address string) string {
	a, err := url.Parse(address)
	if err != nil {
		return ""
	}
	if name := path.Base(a.Path); name != "/" && name != "." {
		return name
	}
	return a.Host
}

func (u *uploading) render(cx *core.Scope) core.Node {
	one := func() bool { return u.source.Get() == fromAddress || len(u.files.Get()) == 1 }
	id := func() string {
		if !one() {
			return ""
		}
		return strings.TrimSpace(u.id.Get())
	}
	// Cloudflare refuses both together.
	clash := func() bool { return id() != "" && u.private.Get() }
	total, of := 0, ""
	return kit.Form{Open: u.open, Title: locales.UploadImages(cx), Action: locales.Upload(cx), TestID: "upload-form", Reload: u.reload, Ends: kit.TellEnd(cx, kit.Uploading, func() string { return of }),
		Fields: []core.Node{
			ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.UploadFrom(cx), Value: u.source.Get, OnChange: u.source.Set, TestID: "upload-source", Options: []ui.Option[string]{
				{Value: fromFiles, Label: locales.Files(cx), TestID: "from-files"}, {Value: fromAddress, Label: locales.WebAddress(cx), TestID: "from-address"}}},
			core.Show{When: func() bool { return u.source.Get() == fromAddress }, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.WebAddress(cx), u.address, ui.Input{Placeholder: "https://example.com/photo.jpg", AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: "upload-address", Invalid: func() bool { return strings.TrimSpace(u.address.Get()) != "" && webAddress(u.address.Get()) == "" }})
			}, Else: u.list},
			core.Show{When: one, Then: func(cx *core.Scope) core.Node {
				f := kit.TextField(locales.Id(cx), u.id, ui.Input{Placeholder: locales.Automatic(cx), TestID: "upload-id", Invalid: clash})
				f.Rule = locales.IdNotPrivate(cx)
				return f
			}},
			ui.FormRow{Title: locales.Private(cx), Detail: locales.PrivateText(cx), Control: ui.Switch{Label: locales.Private(cx), Checked: u.private.Get, OnChange: u.private.Set, TestID: "upload-private"}},
		},
		Valid: func() bool {
			if clash() || utf8.RuneCountInString(id()) > maxID {
				return false
			}
			if u.source.Get() == fromAddress {
				return webAddress(u.address.Get()) != ""
			}
			return len(u.files.Get()) > 0 && !slices.ContainsFunc(u.files.Get(), func(f core.File) bool { return f.Size > MaxFile })
		},
		Submit: func() func(ctx context.Context) error {
			up := core.Untracked(cx, func() Upload { return Upload{ID: id(), Private: u.private.Get()} })
			if u.source.GetUntracked() == fromAddress {
				up.Address, total = webAddress(u.address.GetUntracked()), 1
				of = lastPart(up.Address)
				return func(ctx context.Context) error {
					_, err := u.client.Upload(ctx, u.AccountID, up)
					return err
				}
			}
			files, large := u.files.GetUntracked(), errors.New(locales.TooLarge(cx, kit.Bytes(cx, MaxFile)))
			total = u.stored + len(files)
			if of = locales.Title(cx); len(files) == 1 {
				of = files[0].Name
			}
			return func(ctx context.Context) error {
				for _, f := range files {
					if err := u.send(ctx, up, f); errors.Is(err, ErrTooLarge) {
						return large
					} else if err != nil {
						return err
					}
					// What is stored leaves the dialog, so that a second try after a failure begins with what is left.
					u.cx.Post(func() {
						u.stored++
						if i := slices.IndexFunc(u.files.GetUntracked(), func(o core.File) bool { return o.Path == f.Path }); i >= 0 {
							u.remove(i)
						}
					})
				}
				return nil
			}
		},
		Done: func() {
			kit.Notify(u.cx, locales.Uploaded(u.cx, total))
			if u.source.GetUntracked() == fromAddress {
				u.reload()
			}
		}}
}

func (u *uploading) send(ctx context.Context, up Upload, f core.File) error {
	body, err := f.Open()
	if err != nil {
		return err
	}
	defer body.Close()
	up.File, up.Name = body, f.Name
	_, err = u.client.Upload(ctx, u.AccountID, up)
	return err
}

// list is the files the dialog has, and the button that adds to them.
func (u *uploading) list(cx *core.Scope) core.Node {
	row := func(cx *core.Scope, f func() core.File) core.Node {
		muted := ui.TypeCaption.Merge(core.Style{FlexShrink: core.NoShrink})
		return core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(32)},
			core.Text{ContentFunc: func() string { return f().Name }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			core.Text{ContentFunc: func() string {
				if f().Size > MaxFile {
					return locales.TooLarge(cx, kit.Bytes(cx, MaxFile))
				}
				return kit.Bytes(cx, float64(f().Size))
			}, StyleFunc: func() core.Style {
				if f().Size > MaxFile {
					return muted.Merge(core.Style{Color: core.ColorDanger})
				}
				return muted.Merge(core.Style{Color: core.ColorTextMuted})
			}},
			ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, f().Name) }, TestID: "upload-remove", OnPress: func() {
				path := core.Untracked(cx, f).Path
				if i := slices.IndexFunc(u.files.GetUntracked(), func(o core.File) bool { return o.Path == path }); i >= 0 {
					u.remove(i)
				}
			}})
	}
	return core.VStack(core.Style{Gap: 4},
		core.Each(u.files.Get, func(f core.File) string { return f.Path }, func(cx *core.Scope, f func() core.File, _ func() int) core.Node { return row(cx, f) }),
		ui.Button{Text: locales.ChooseFiles(cx), Icon: lucide.ImagePlus, Variant: ui.ButtonSecondary, OnPress: u.pick, TestID: "choose-files", Style: core.Style{AlignSelf: core.AlignStart}})
}

// dropZone opens the upload with files dragged from other apps over child.
func (p *page) dropZone(cx *core.Scope, child core.Node) core.Node {
	if kit.ReadOnlyKey.Use(cx) {
		return child
	}
	over := core.NewSignal(cx, false)
	return core.View{TestID: "drop", Style: ui.FillRest, OnFileDragEnter: func() { over.Set(true) }, OnFileDragLeave: func() { over.Set(false) },
		OnFileDrop: func(uris []string) {
			over.Set(false)
			var files []core.File
			for _, uri := range uris {
				f, err := core.FileFromURL(uri)
				if err != nil {
					// It is the platform's word for a folder too.
					kit.Fail(cx, errors.New(locales.OnlyFiles(cx)))
					continue
				}
				files = append(files, f)
			}
			if len(files) > 0 {
				p.upload.show(files)
			}
		},
		Children: []core.Node{child, core.Show{When: over.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{PointerEvents: core.PointerEventsNone, TestID: "drop-here", Style: core.Style{Position: core.Absolute, Top: core.Pt(6), Right: core.Pt(6), Bottom: core.Pt(6), Left: core.Pt(6),
				BorderWidth: 2, BorderColor: core.ColorAccent, CornerRadius: 10, Background: ui.Alpha(core.ColorAccent, 0.08)}}
		}}}}
}
