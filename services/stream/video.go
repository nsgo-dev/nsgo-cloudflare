package stream

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	typed "github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream/locales"
)

// looksEvery is how long a page waits before it looks again at what Cloudflare still works on.
const looksEvery = 5 * time.Second

// detail is a video's page.
type detail struct {
	*page
	cx    *core.Scope
	key   int
	id    string
	video *core.Resource[Video]

	captions *core.Resource[[]Caption]
	adding   *core.Signal[bool]
	files    *core.Resource[[]Download]
	making   *kit.Task

	// The dialog edits a copy of old.
	editing *core.Signal[bool]
	old     *core.Signal[Video]
	name    *core.Signal[string]
	signed  *core.Signal[bool]
	origins *kit.Tags
}

func newDetail(p *page, cx *core.Scope, key int, v Video) *detail {
	d := &detail{page: p, cx: cx, key: key, id: v.ID, adding: core.NewSignal(cx, false), making: kit.NewTask(cx), editing: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, v, nil), name: core.NewSignal(cx, ""), signed: core.NewSignal(cx, false), origins: kit.NewTags(cx, nil, cleanOrigins)}
	d.video = core.NewResourceWithValue(cx, v, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Video, error) {
		return p.client.Get(ctx, p.AccountID, v.ID)
	})
	playable := core.NewMemo(cx, func() bool { return d.now().State == Ready })
	source := func() (struct{}, bool) { return struct{}{}, playable.Get() }
	d.captions = kit.NewResource(cx, p.Session, p.AccountID+"/"+v.ID, source, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Caption, error) {
		return p.client.Captions(ctx, p.AccountID, v.ID)
	})
	d.files = kit.NewResource(cx, p.Session, p.AccountID+"/"+v.ID, source, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Download, error) {
		return p.client.Downloads(ctx, p.AccountID, v.ID)
	})
	watch(cx, d.video, Video.Busy, func(ctx context.Context) (Video, error) { return p.client.Get(ctx, p.AccountID, v.ID) })
	was := v.State
	core.Watch(cx, func() State { return d.now().State }, func(now State) {
		if slices.Contains([]State{Awaited, Fetching, Queued, Encoding}, was) && (now == Ready || now == Failed) {
			v := core.Untracked(cx, d.now)
			kit.TellWork(cx, kit.Encoding, v.ID, name(v), v.Problem, now == Failed)
		}
		was = now
	})
	watch(cx, d.captions, func(l []Caption) bool {
		return slices.ContainsFunc(l, func(c Caption) bool { return c.Status == Working })
	}, func(ctx context.Context) ([]Caption, error) {
		return p.client.Captions(ctx, p.AccountID, v.ID)
	})
	watch(cx, d.files, func(l []Download) bool {
		return slices.ContainsFunc(l, func(o Download) bool { return o.Status == Working })
	}, func(ctx context.Context) ([]Download, error) {
		return p.client.Downloads(ctx, p.AccountID, v.ID)
	})
	return d
}

// watch asks for r again every so often while busy says that it is to change by itself. It gives up when that fails, until the page's own refresh.
func watch[T any](cx *core.Scope, r *core.Resource[T], busy func(T) bool, get func(ctx context.Context) (T, error)) {
	task := kit.NewTask(cx)
	cx.Effect(func() {
		if r.Loading() {
			task.Reset()
		}
	})
	cx.Effect(func() {
		now, ok := r.Get()
		if !ok || !busy(now) || r.Loading() || r.Err() != nil || task.Busy() || task.Err() != nil || cx.Env().Lifecycle() == core.LifecycleBackground {
			return
		}
		stop := cx.AfterFunc(looksEvery, func() {
			var next T
			task.RunQuiet(func(ctx context.Context) (err error) {
				next, err = get(ctx)
				return err
			}, func() { kit.Settle(cx, r, next) })
		})
		cx.Cleanup(func() { stop() })
	})
}

func (d *detail) now() Video {
	v, _ := d.video.Get()
	return v
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	section, sign, file := d.addresses(cx, func() watching {
		v := d.now()
		w := watching{id: v.ID, hls: v.HLS, dash: v.DASH, signed: v.Signed, embed: v.Embed}
		if v.State == Ready || v.State == Live {
			w.player = v.Player()
		}
		return w
	})
	return kit.Page{TitleFunc: func() string { return name(d.now()) }, Back: func() { d.nav.Pop(1) }, TestID: "video-page",
		Body: core.Group{kit.Async[Video]{Resource: d.video, Then: func(cx *core.Scope, _ func() Video) core.Node { return d.sections(cx, section, file) }}, d.form(cx), d.captionForm(cx), sign},
		Actions: []core.Node{
			kit.Refresh(cx, d.video.Loading, func() {
				d.video.Refetch()
				d.captions.Refetch()
				d.files.Refetch()
			}),
			kit.MoreWhile(locales.More(cx),
				kit.Choice{When: func() bool { v := d.now(); return v.Watch != "" && !v.Signed && v.State == Ready }, Item: ui.MenuItem{Text: locales.WatchIt(cx), Icon: lucide.Play, TestID: "watch", OnSelect: func() { cx.OpenURL(core.Untracked(cx, d.now).Watch, nil) }}},
				kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashStream.In(d.AccountID))},
				kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{Text: locales.DeleteVideo(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.delete}}),
			ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: d.edit},
		}}.Screen(cx)
}

func (d *detail) sections(cx *core.Scope, addresses core.Node, file func(address string) string) core.Node {
	drawn := core.NewMemo(cx, func() string {
		v := d.now()
		if v.Signed {
			return "signed"
		}
		return v.Thumbnail
	})
	while := func(when func(Video) bool, title string, value func(Video) string) core.Node {
		return core.Show{When: func() bool { return when(d.now()) }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: title, Value: func() string { return value(d.now()) }}
		}}
	}
	return kit.Scroll(
		core.Dynamic(func(cx *core.Scope) core.Node {
			drawn.Get()
			v := core.Untracked(cx, d.now)
			return core.View{Role: core.RoleImage, Label: name(v), TestID: "picture", Children: []core.Node{d.picture(cx, v, core.Style{Width: core.Pct(100), Height: core.Pt(220)}, core.ScaleDown)}}
		}),
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.State(cx), Control: stateBadge(cx, d.now), DetailFunc: func() string { return d.now().Problem }},
			while(func(v Video) bool { return v.Length > 0 }, locales.Length(cx), func(v Video) string { return clock(v.Length) }),
			while(func(v Video) bool { return v.Width > 0 && v.Height > 0 }, locales.Dimensions(cx), func(v Video) string {
				return kit.Count(cx, float64(v.Width)) + " × " + kit.Count(cx, float64(v.Height))
			}),
			while(func(v Video) bool { return v.Size > 0 }, locales.Size(cx), func(v Video) string { return kit.Bytes(cx, float64(v.Size)) }),
			while(func(v Video) bool { return true }, locales.Created(cx), func(v Video) string { return kit.Time(cx, v.Created) }),
			while(func(v Video) bool { return v.Creator != "" }, locales.Creator(cx), func(v Video) string { return v.Creator }),
			while(func(v Video) bool { return !v.Deletes.IsZero() }, locales.Deletes(cx), func(v Video) string { return kit.Time(cx, v.Deletes) }),
			while(func(v Video) bool { return true }, locales.SignedOnly(cx), func(v Video) string { return kit.OnOff(cx, v.Signed) }),
			ui.FormRow{Title: locales.Origins(cx), DetailFunc: func() string { return originsText(cx, d.now().Origins) }, TestID: "origins"},
			long(cx, locales.Id(cx), func() string { return d.id }),
		}},
		addresses,
		core.Show{When: func() bool { return d.now().State == Ready }, Then: func(cx *core.Scope) core.Node {
			return core.Group{d.captionSection(cx), d.fileSection(cx, file)}
		}},
	)
}

func originsText(cx *core.Scope, origins []string) string {
	if len(origins) == 0 {
		return locales.AnySite(cx)
	}
	return strings.Join(origins, ", ")
}

func (d *detail) delete() {
	v := core.Untracked(d.cx, d.now)
	d.confirm.Ask(locales.DeleteTitle(d.cx, name(v)), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
		func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, v.ID) }, func() {
			kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
			d.reload()
			d.drop(d.key)
		})
}

func (d *detail) edit() {
	v := core.Untracked(d.cx, d.now)
	d.old.Set(v)
	d.page.cx.Batch(func() {
		d.name.Set(v.Name)
		d.signed.Set(v.Signed)
		d.origins.Set(v.Origins)
		d.editing.Set(true)
	})
}

// cleanOrigins makes sites of what is typed or pasted: names of hosts without a scheme or path, a wildcard and a port among them.
func cleanOrigins(tags, _ []string) []string {
	var out []string
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if _, rest, ok := strings.Cut(t, "://"); ok {
			t = rest
		}
		t, _, _ = strings.Cut(t, "/")
		// A browser names the site it is on in Punycode.
		host, port, there := strings.Cut(t, ":")
		if t = typed.ASCII(host); there {
			t += ":" + port
		}
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// alike reports whether two lists of sites allow the same.
func alike(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// originsField is where the sites that may show a video are entered.
func originsField(cx *core.Scope, tags *kit.Tags, id string) core.Node {
	return kit.Field{Label: locales.Origins(cx), Control: tags.Input(ui.TagInput{Label: locales.Origins(cx), Placeholder: locales.AnySite(cx), TestID: id})}
}

func (d *detail) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := d.old.Get()
		var saved Video
		return kit.Form{Open: d.editing, Title: locales.EditVideo(cx), TestID: "video-form", Reload: d.video.Refetch,
			Fields: []core.Node{
				kit.TextField(locales.Name(cx), d.name, ui.Input{AutoFocus: true, TestID: "video-name"}),
				ui.FormRow{Title: locales.SignedOnly(cx), Detail: locales.SignedText(cx), Control: ui.Switch{Label: locales.SignedOnly(cx), Checked: d.signed.Get, OnChange: d.signed.Set, TestID: "video-signed"}},
				originsField(cx, d.origins, "video-origins"),
			},
			Valid: func() bool {
				return strings.TrimSpace(d.name.Get()) != old.Name || d.signed.Get() != old.Signed || !alike(d.origins.Get(), old.Origins)
			},
			Submit: func() func(ctx context.Context) error {
				name, signed, origins := strings.TrimSpace(d.name.GetUntracked()), d.signed.GetUntracked(), core.Untracked(cx, d.origins.Get)
				elsewhere := errors.New(locales.Changed(cx))
				return func(ctx context.Context) (err error) {
					saved, err = d.client.Edit(ctx, d.AccountID, d.id, func(now *Video) error {
						if now.Name != old.Name || now.Signed != old.Signed || !alike(now.Origins, old.Origins) {
							return elsewhere
						}
						now.Name, now.Signed, now.Origins = name, signed, origins
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(d.cx, locales.Saved(d.cx))
				kit.Settle(d.cx, d.video, saved)
				d.videos.Refetch()
			}}
	})
}

// progressText is how far a download or captions are, "" once they are there.
func progressText(cx *core.Scope, p Progress, percent float64) string {
	switch {
	case p == Broken:
		return locales.Failed(cx)
	case p != Working:
		return ""
	case percent > 0:
		return locales.WorkingAt(cx, int(percent))
	}
	return locales.Working(cx)
}

// fileSection has the downloads. file is the address that opens one, "" while there is none.
func (d *detail) fileSection(cx *core.Scope, file func(address string) string) core.Node {
	readOnly := kit.ReadOnlyKey.Use(cx)
	of := func(kind Kind) (Download, bool) {
		list, _ := d.files.Get()
		at := slices.IndexFunc(list, func(o Download) bool { return o.Kind == kind })
		if at < 0 {
			return Download{}, false
		}
		return list[at], true
	}
	row := func(kind Kind, title, id string) core.Node {
		has := func() bool { _, ok := of(kind); return ok }
		address := func() string {
			if o, _ := of(kind); o.Status == Done && o.Address != "" {
				return file(o.Address)
			}
			return ""
		}
		about := func() string {
			o, _ := of(kind)
			if o.Status == Done && o.Address != "" && address() == "" {
				return locales.FileNeedsSignature(cx)
			}
			return progressText(cx, o.Status, o.Percent)
		}
		return ui.FormRow{Title: title, TestID: id, DetailFunc: about,
			Control: core.Show{When: has, Then: func(cx *core.Scope) core.Node {
				buttons := []core.Node{core.Show{When: func() bool { return address() != "" }, Then: func(cx *core.Scope) core.Node {
					return kit.CopyButton(cx, title, address)
				}}}
				if !readOnly {
					buttons = append(buttons, ui.IconButton{Icon: lucide.Trash, Label: locales.DeleteFile(cx, title), Disabled: d.making.Busy, TestID: id + "-delete", OnPress: func() {
						d.confirm.Ask(locales.DeleteTitle(cx, title), locales.DeleteFileText(cx), kit.DeleteLabel(cx), func(ctx context.Context) error { return d.client.DeleteDownload(ctx, d.AccountID, d.id, kind) }, d.files.Refetch)
					}})
				}
				return core.HStack(core.Style{Gap: 4}, buttons...)
			}, Else: func(cx *core.Scope) core.Node {
				if readOnly {
					return kit.Aside(func() string { return locales.NoFile(cx) })
				}
				return ui.Button{Text: locales.Create(cx), Label: locales.CreateFile(cx, title), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Disabled: func() bool { return d.making.Busy() || d.files.Loading() }, TestID: id + "-create", OnPress: func() {
					d.making.Run(func(ctx context.Context) error { return d.client.CreateDownload(ctx, d.AccountID, d.id, kind) }, d.files.Refetch)
				}}
			}}}
	}
	return ui.FormSection{Title: locales.Downloads(cx), TestID: "downloads", Children: []core.Node{
		kit.Trouble(cx, d.files.Err, d.files.Refetch),
		core.Show{When: func() bool { _, ok := d.files.Get(); return ok && d.files.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.Group{row(WithPicture, locales.Mp4(cx), "download-video"), row(SoundOnly, locales.M4a(cx), "download-audio")}
		}},
	}}
}
