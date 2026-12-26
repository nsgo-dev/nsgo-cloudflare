package stream

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	typed "github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream/locales"
)

const fromAddress = "address"

// settleIn is how long an uploaded video may take to get its name and its limits.
const settleIn = 30 * time.Second

// uploading is the dialog that stores a video: a file, or one that Cloudflare fetches from the web.
type uploading struct {
	*page
	open    *core.Signal[bool]
	source  *core.Signal[string]
	file    *core.Signal[*core.File]
	address *core.Signal[string]
	name    *core.Signal[string]
	signed  *core.Signal[bool]
	sent    *core.Signal[int64]
}

func newUploading(p *page) *uploading {
	cx := p.cx
	u := &uploading{page: p, open: core.NewSignal(cx, false), source: core.NewSignal(cx, fromFile), file: core.NewSignal[*core.File](cx, nil), address: core.NewSignal(cx, ""), name: core.NewSignal(cx, ""), signed: core.NewSignal(cx, false), sent: core.NewSignal(cx, int64(0))}
	core.Watch(cx, u.open.Get, func(open bool) {
		if !open {
			u.take(nil)
		}
	})
	cx.Cleanup(func() {
		if f := u.file.GetUntracked(); f != nil {
			discard(*f)
		}
	})
	return u
}

// discard removes the copy a phone's picker made of f.
func discard(f core.File) {
	if f.Temporary {
		_ = os.Remove(f.Path)
	}
}

// take has the dialog hold f and no other file.
func (u *uploading) take(f *core.File) {
	if old := u.file.GetUntracked(); old != nil {
		discard(*old)
	}
	u.file.Set(f)
}

// show opens the dialog, on a file that was dropped on the page if one was.
func (u *uploading) show(f *core.File) {
	u.cx.Batch(func() {
		u.source.Set(fromFile)
		u.take(f)
		u.address.Set("")
		u.name.Set("")
		u.signed.Set(false)
		u.sent.Set(0)
		u.open.Set(true)
	})
}

func (u *uploading) pick() {
	u.cx.PickFiles(core.PickFilesOptions{Types: []string{"video/*"}, TypesName: locales.Videos(u.cx)}, func(files []core.File, err error) {
		kit.Fail(u.cx, err)
		if len(files) == 0 {
			return
		}
		if !u.open.GetUntracked() {
			discard(files[0])
			return
		}
		u.take(&files[0])
	})
}

// webAddress is text as an address Cloudflare can fetch, "" when it is none.
func webAddress(text string) string {
	a, err := url.Parse(strings.TrimSpace(text))
	if err != nil || a.Scheme != "http" && a.Scheme != "https" || a.Host == "" {
		return ""
	}
	return typed.Address(a)
}

// chosen is a button that says which file is chosen, and chooses another.
func chosen(cx *core.Scope, file func() *core.File, pick func(), id string) core.Node {
	said := func() string {
		if f := file(); f != nil {
			return f.Name + ", " + kit.Bytes(cx, float64(f.Size))
		}
		return locales.ChooseFile(cx)
	}
	return ui.Button{Icon: lucide.Upload, Variant: ui.ButtonSecondary, OnPress: pick, TestID: id, TextFunc: said}
}

// lastPart is what the video at address is called, without the signature that the address may end with.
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
	web := func() bool { return u.source.Get() == fromAddress }
	large := func() bool { f := u.file.Get(); return f != nil && f.Size > MaxFile }
	of := ""
	return kit.Form{Open: u.open, Title: locales.UploadVideo(cx), Action: locales.Upload(cx), TestID: "upload-form", Reload: u.reload, Ends: kit.TellEnd(cx, kit.Uploading, func() string { return of }),
		Fields: []core.Node{
			ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.UploadFrom(cx), Value: u.source.Get, OnChange: u.source.Set, TestID: "upload-source", Options: []ui.Option[string]{
				{Value: fromFile, Label: locales.FromFile(cx), TestID: "from-file"}, {Value: fromAddress, Label: locales.WebAddress(cx), TestID: "from-address"}}},
			core.Show{When: web, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.WebAddress(cx), u.address, ui.Input{Placeholder: "https://example.com/video.mp4", AutoFocus: true, KeyboardType: core.KeyboardURL, TestID: "upload-address", Invalid: func() bool { return strings.TrimSpace(u.address.Get()) != "" && webAddress(u.address.Get()) == "" }})
			}, Else: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 6},
					kit.Field{Label: locales.File(cx), Control: chosen(cx, u.file.Get, u.pick, "choose-file"), Invalid: large, Rule: locales.TooLarge(cx, kit.Bytes(cx, float64(MaxFile)))},
					core.Show{When: func() bool { return u.sent.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
						return ui.Progress{Label: locales.UploadVideo(cx), TestID: "upload-progress", Value: func() float32 {
							if f := u.file.Get(); f != nil && f.Size > 0 {
								return min(100*float32(u.sent.Get())/float32(f.Size), 100)
							}
							return 0
						}}
					}})
			}},
			kit.TextField(locales.Name(cx), u.name, ui.Input{TestID: "upload-name"}),
			ui.FormRow{Title: locales.SignedOnly(cx), Detail: locales.SignedText(cx), Control: ui.Switch{Label: locales.SignedOnly(cx), Checked: u.signed.Get, OnChange: u.signed.Set, TestID: "upload-signed"}},
		},
		Valid: func() bool {
			if web() {
				return webAddress(u.address.Get()) != ""
			}
			return u.file.Get() != nil && !large()
		},
		Submit: func() func(ctx context.Context) error {
			name, signed := strings.TrimSpace(u.name.GetUntracked()), u.signed.GetUntracked()
			if core.Untracked(cx, web) {
				f := Fetch{Address: webAddress(u.address.GetUntracked()), Name: name, Signed: signed}
				of = cmp.Or(name, lastPart(f.Address))
				return func(ctx context.Context) error {
					_, err := u.client.Fetch(ctx, u.AccountID, f)
					return err
				}
			}
			u.sent.Set(0)
			f := *u.file.GetUntracked()
			of = cmp.Or(name, f.Name)
			return func(ctx context.Context) error {
				body, err := f.Open()
				if err != nil {
					return err
				}
				defer body.Close()
				last := int64(0)
				made, err := u.client.Upload(ctx, u.AccountID, Upload{File: body, Size: f.Size, Name: f.Name, Progress: func(sent int64) {
					// As often as a hundredth goes out: each is a message to the engine.
					if sent-last >= f.Size/100 || sent >= f.Size {
						last = sent
						u.cx.Post(func() { u.sent.Set(sent) })
					}
				}})
				if err != nil || name == "" && !signed {
					return err
				}
				// An upload in one request takes no settings. Nobody can watch the video before it is encoded. They follow it though the dialog was closed meanwhile, or a video for few would be there for everyone.
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleIn)
				defer cancel()
				_, err = u.client.Edit(ctx, u.AccountID, made.ID, func(v *Video) error {
					if name != "" {
						v.Name = name
					}
					v.Signed = signed
					return nil
				})
				if err != nil {
					// It is no failure of the form's: uploading the video again would store it twice.
					u.cx.Post(func() { kit.Fail(u.cx, errors.New(kit.Sentences(locales.SettingsLost(u.cx), kit.Explain(u.cx, err)))) })
				}
				return nil
			}
		},
		Done: func() {
			kit.Notify(u.cx, locales.Uploaded(u.cx))
			u.reload()
		}}
}

// dropZone opens the upload with a file dragged from another app over child.
func (p *page) dropZone(cx *core.Scope, child core.Node) core.Node {
	if kit.ReadOnlyKey.Use(cx) {
		return child
	}
	over := core.NewSignal(cx, false)
	return core.View{TestID: "drop", Style: ui.FillRest, OnFileDragEnter: func() { over.Set(true) }, OnFileDragLeave: func() { over.Set(false) },
		OnFileDrop: func(uris []string) {
			over.Set(false)
			if len(uris) == 0 {
				return
			}
			f, err := core.FileFromURL(uris[0])
			if err != nil || len(uris) > 1 {
				// It is the platform's word for a folder too.
				kit.Fail(cx, errors.New(locales.OneFile(cx)))
				return
			}
			p.upload.show(&f)
		},
		Children: []core.Node{child, core.Show{When: over.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{PointerEvents: core.PointerEventsNone, TestID: "drop-here", Style: core.Style{Position: core.Absolute, Top: core.Pt(6), Right: core.Pt(6), Bottom: core.Pt(6), Left: core.Pt(6),
				BorderWidth: 2, BorderColor: core.ColorAccent, CornerRadius: 10, Background: ui.Alpha(core.ColorAccent, 0.08)}}
		}}}}
}
