package images

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images/locales"
)

// detail is an image's page.
type detail struct {
	*page
	cx  *core.Scope
	key int
	// id is the image's, which another privacy changes.
	id    *core.Signal[string]
	image *core.Resource[Image]
	save  *kit.Task

	// The dialog edits a copy of old.
	editing           *core.Signal[bool]
	old               *core.Signal[Image]
	creator, metadata *core.Signal[string]
	private           *core.Signal[bool]
}

func newDetail(p *page, cx *core.Scope, r route) *detail {
	d := &detail{page: p, cx: cx, key: r.key, id: r.id, save: kit.NewTask(cx), editing: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, r.image, nil), creator: core.NewSignal(cx, ""), metadata: core.NewSignal(cx, ""), private: core.NewSignal(cx, false)}
	d.image = core.NewResourceWithValue(cx, r.image, func() (string, bool) { return d.id.Get(), true }, func(ctx context.Context, id string, _ core.ResourceInfo) (Image, error) {
		return p.client.Get(ctx, p.AccountID, id)
	})
	return d
}

func (d *detail) now() Image {
	i, _ := d.image.Get()
	return i
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	open := core.NewSignal(cx, false)
	return kit.Page{TitleFunc: func() string { return name(d.now()) }, Back: func() { d.nav.Pop(1) }, TestID: "image-page",
		Body: core.Group{kit.Async[Image]{Resource: d.image, Then: func(cx *core.Scope, _ func() Image) core.Node { return d.sections(cx) }}, d.form(cx)},
		Actions: []core.Node{
			kit.Refresh(cx, d.image.Loading, d.image.Refetch),
			kit.More(open, locales.More(cx),
				ui.MenuItem{Text: locales.Download(cx), Icon: lucide.Download, TestID: "download", OnSelect: d.download},
				kit.InDashboard(cx, kit.DashImages.In(d.AccountID)),
				ui.MenuItem{Text: locales.DeleteImage(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.delete}),
			ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: d.edit},
		}}.Screen(cx)
}

func (d *detail) sections(cx *core.Scope) core.Node {
	shown := core.NewMemo(cx, func() string { return d.now().ID })
	return kit.Scroll(
		core.Dynamic(func(cx *core.Scope) core.Node {
			shown.Get()
			i := core.Untracked(cx, d.now)
			return core.View{Role: core.RoleImage, Label: name(i), TestID: "picture", Children: []core.Node{d.picture(cx, i, core.Style{Width: core.Pct(100), Height: core.Pt(260)}, core.ScaleDown)}}
		}),
		ui.FormSection{Children: []core.Node{
			long(cx, locales.Id(cx), func() string { return d.now().ID }),
			core.Show{When: func() bool { return d.now().Creator != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Creator(cx), DetailFunc: func() string { return d.now().Creator }}
			}},
			ui.FormRow{Title: locales.UploadedAt(cx), Value: func() string { return kit.Time(cx, d.now().Uploaded) }},
			ui.FormRow{Title: locales.Private(cx), Value: func() string { return kit.OnOff(cx, d.now().Private) }},
			core.Show{When: func() bool { return d.now().Metadata != nil }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Metadata(cx), Below: core.Text{TestID: "metadata", Selectable: core.SelectableOn, ContentFunc: func() string { return indented(d.now().Metadata) }, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}}
			}},
		}},
		ui.FormSection{Title: locales.Addresses(cx), Children: []core.Node{
			core.Show{When: d.signs, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.NeedsSignature(cx), TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "needs-signature"}
			}},
			core.Each(func() []string { return d.now().Addresses }, func(a string) string { return a }, func(cx *core.Scope, address func() string, _ func() int) core.Node {
				a := core.Untracked(cx, address)
				return long(cx, VariantOf(a), func() string { return a })
			}),
		}},
	)
}

// signs reports whether some of the image's addresses take a signature.
func (d *detail) signs() bool {
	i := d.now()
	variants, _ := d.variants.Get()
	return i.Private && slices.ContainsFunc(i.Addresses, func(a string) bool {
		return !slices.ContainsFunc(variants, func(v Variant) bool { return v.Public && v.ID == VariantOf(a) })
	})
}

// long is a row of something to copy that has its room under its title.
func long(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Below: core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, title, text)}
}

func indented(raw json.RawMessage) string {
	var wide bytes.Buffer
	if json.Indent(&wide, raw, "", "  ") != nil {
		return string(raw)
	}
	return wide.String()
}

func (d *detail) download() {
	i := core.Untracked(d.cx, d.now)
	var data []byte
	d.save.Run(func(ctx context.Context) error {
		original, err := d.client.Original(ctx, d.AccountID, i.ID)
		if err != nil {
			return err
		}
		defer original.Close()
		data, err = io.ReadAll(original)
		return err
	}, func() {
		d.cx.SaveFile(core.SaveOptions{Name: kit.FileName(VariantOf(name(i)), "image"), Data: data}, func(_ bool, _ string, err error) { kit.Fail(d.cx, err) })
	})
}

func (d *detail) delete() {
	i := core.Untracked(d.cx, d.now)
	d.confirm.Ask(locales.DeleteTitle(d.cx, name(i)), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
		func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, i.ID) }, func() {
			kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
			d.reload()
			d.nav.Remove(func(r route) bool { return r.key == d.key })
		})
}

func (d *detail) edit() {
	i := core.Untracked(d.cx, d.now)
	d.old.Set(i)
	d.creator.Set(i.Creator)
	d.metadata.Set(indented(i.Metadata))
	d.private.Set(i.Private)
	d.editing.Set(true)
}

// object is text as the JSON object that metadata is, false when it is none or too large. Without text it is an empty one.
func object(text string) (json.RawMessage, bool) {
	if strings.TrimSpace(text) == "" {
		return json.RawMessage("{}"), true
	}
	var fields map[string]json.RawMessage
	var small bytes.Buffer
	if json.Unmarshal([]byte(text), &fields) != nil || fields == nil || json.Compact(&small, []byte(text)) != nil || small.Len() > MaxMetadata {
		return nil, false
	}
	return small.Bytes(), true
}

// alike reports whether two metadata say the same, whatever the order and the spaces.
func alike(a, b json.RawMessage) bool {
	plain := func(raw json.RawMessage) string {
		fields := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &fields)
		}
		out, _ := json.Marshal(fields)
		return string(out)
	}
	return plain(a) == plain(b)
}

func (d *detail) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := d.old.Get()
		var made Image
		// changed is what the fields say differs from old.
		changed := func() (c Change, ok bool) {
			metadata, ok := object(d.metadata.Get())
			if creator := strings.TrimSpace(d.creator.Get()); creator != old.Creator {
				c.Creator = &creator
			}
			if ok && !alike(metadata, old.Metadata) {
				c.Metadata = metadata
			}
			if private := d.private.Get(); private != old.Private {
				c.Private = &private
			}
			return c, ok && (c.Creator != nil || c.Metadata != nil || c.Private != nil)
		}
		return kit.Form{Open: d.editing, Title: locales.EditImage(cx), TestID: "image-form", Reload: func() {
			// An image whose access did change has another ID, which only the list tells.
			d.image.Refetch()
			d.images.Refetch()
		},
			Fields: []core.Node{
				kit.TextField(locales.Creator(cx), d.creator, ui.Input{AutoFocus: true, TestID: "image-creator"}),
				kit.Field{Label: locales.Metadata(cx), Rule: locales.MetadataRule(cx, MaxMetadata), Invalid: func() bool { _, ok := object(d.metadata.Get()); return !ok },
					Control: ui.Input{Value: d.metadata.Get, OnChange: d.metadata.Set, Multiline: true, Label: locales.Metadata(cx), Placeholder: `{"album": "2026"}`, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "image-metadata", Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(96), MaxHeight: core.Pt(240)}}},
				ui.FormRow{Title: locales.Private(cx), Detail: locales.PrivateText(cx), Control: ui.Switch{Label: locales.Private(cx), Checked: d.private.Get, OnChange: d.private.Set, TestID: "image-private"}},
				core.Show{When: func() bool { return d.private.Get() != old.Private }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.NewId(cx), Role: core.RoleStatus, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "new-id"}
				}},
			},
			Valid: func() bool { _, ok := changed(); return ok },
			Submit: func() func(ctx context.Context) error {
				change := core.Untracked(cx, func() Change { c, _ := changed(); return c })
				elsewhere := errors.New(locales.Changed(cx))
				return func(ctx context.Context) error {
					now, err := d.client.Get(ctx, d.AccountID, old.ID)
					if err != nil {
						return err
					}
					if change.Creator != nil && now.Creator != old.Creator || change.Metadata != nil && !alike(now.Metadata, old.Metadata) || change.Private != nil && now.Private != old.Private {
						return elsewhere
					}
					made, err = d.client.Edit(ctx, d.AccountID, old.ID, change)
					return err
				}
			},
			Done: func() {
				kit.Notify(d.cx, locales.Saved(d.cx))
				if made.ID == "" {
					d.image.Refetch()
				} else {
					d.id.Set(made.ID)
					kit.Settle(d.cx, d.image, made)
				}
				d.images.Refetch()
			}}
	})
}
