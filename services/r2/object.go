package r2

import (
	"context"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

const (
	// maxPicture is the largest image a preview loads, maxText how much of a text.
	maxPicture = 8 << 20
	maxText    = 256 << 10
)

// textTypes are the content types besides text/* that read as text.
var textTypes = []string{"json", "xml", "yaml", "javascript", "ecmascript", "toml", "x-sh", "sql", "graphql"}

// textNames are extensions of text whose uploads often say nothing of it.
var textNames = []string{".txt", ".md", ".json", ".yaml", ".yml", ".toml", ".ini", ".conf", ".log", ".csv", ".tsv", ".xml", ".html", ".css", ".js", ".ts", ".tsx", ".jsx", ".go", ".rs", ".py", ".sh", ".sql", ".env"}

// showsImage reports whether a preview shows o as a picture, of the kinds every platform decodes, WebP and the like included.
func showsImage(o Object) bool {
	kind, _, _ := strings.Cut(o.ContentType, ";")
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
		return o.Size <= maxPicture
	}
	return false
}

func showsText(o Object) bool {
	if strings.HasPrefix(o.ContentType, "text/") {
		return true
	}
	for _, t := range textTypes {
		if strings.Contains(o.ContentType, t) {
			return true
		}
	}
	if o.ContentType != "" && !strings.HasPrefix(o.ContentType, "application/octet-stream") {
		return false
	}
	ext := strings.ToLower(path.Ext(o.Key))
	for _, e := range textNames {
		if ext == e {
			return true
		}
	}
	return false
}

// preview is what of an object the dialog shows.
type preview struct {
	picture []byte
	text    string
	// cut says that the object goes on after text, binary that it is no text after all.
	cut, binary bool
}

func (p *folder) preview(ctx context.Context, o Object) (preview, error) {
	d, err := p.client.Download(ctx, p.AccountID, p.bucket.Ref, o.Key)
	if err != nil {
		return preview{}, err
	}
	defer d.Body.Close()
	if showsImage(o) {
		data, err := io.ReadAll(io.LimitReader(d.Body, maxPicture))
		return preview{picture: data}, err
	}
	data, err := io.ReadAll(io.LimitReader(d.Body, maxText+1))
	if err != nil {
		return preview{}, err
	}
	out := preview{cut: len(data) > maxText}
	if out.cut {
		data = data[:maxText]
		// The end may fall inside a character.
		for i := 0; i < utf8.UTFMax && !utf8.Valid(data); i++ {
			data = data[:len(data)-1]
		}
	}
	out.text = string(data)
	out.binary = !utf8.ValidString(out.text) || strings.ContainsRune(out.text, 0)
	return out, nil
}

// besideButton is the room over and under a text whose first line stands in the middle of the button beside it.
const besideButton core.Points = 5

// dialog shows the object that was opened. share asks for a link to it.
func (p *folder) dialog(cx *core.Scope, share func(key string)) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		o := p.opened.Get()
		if o.Key == "" {
			return nil
		}
		// A value may take several lines: its label stands beside the first, above being its distance from the row's top.
		title := func(label string, above core.Points) core.Node {
			return core.Text{Content: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Width: core.Pt(96), FlexShrink: core.NoShrink, Margin: core.Edges{Top: above}})}
		}
		meta := func(label, text string) core.Node {
			return core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart}, title(label, 1),
				core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
		}
		children := []core.Node{}
		if o.Size > 0 && (showsImage(o) || showsText(o)) {
			children = append(children, p.previewBox(cx, o))
		}
		children = append(children, core.VStack(core.Style{Gap: 6},
			core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart}, title(locales.Key(cx), besideButton+1),
				core.Text{Content: o.Key, Selectable: core.SelectableOn, TestID: "object-key", Style: ui.TypeCode.Merge(core.Style{Margin: core.Symmetric(besideButton, 0), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				kit.CopyButton(cx, locales.Key(cx), func() string { return o.Key })),
			p.publicRow(cx, o, func(value ...core.Node) core.Node {
				return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(28), AlignItems: core.AlignStart}, append([]core.Node{title(locales.PublicLink(cx), besideButton+1)}, value...)...)
			}),
			meta(locales.Size(cx), kit.Bytes(cx, float64(o.Size))),
			meta(locales.Type(cx), o.ContentType),
			meta(locales.Modified(cx), kit.Time(cx, o.Modified)),
			meta(locales.StorageClass(cx), className(cx, o.StorageClass)),
			meta("ETag", o.ETag),
		), ui.Button{Text: locales.ShareLink(cx), Icon: lucide.Link, Variant: ui.ButtonSecondary, Style: core.Style{AlignSelf: core.AlignStart}, TestID: "object-link", OnPress: func() {
			p.open.Set(false)
			share(o.Key)
		}})
		kit.Covers(cx, p.open.Get)
		return ui.Dialog{Open: p.open.Get, OnOpenChange: func(open bool, _ base.Reason) { p.open.Set(open) }, Title: displayName(o.Key), TestID: "object-info", StyleFunc: kit.DialogWidth(cx, 600), Children: children,
			Footer: []core.Node{
				ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "object-delete", OnPress: func() {
					p.open.Set(false)
					p.delete([]string{o.Key})
				}},
				core.Spacer(),
				ui.Button{Text: locales.Close(cx), Variant: ui.ButtonSecondary, OnPress: func() { p.open.Set(false) }, TestID: "object-close"},
				ui.Button{Text: locales.Download(cx), Icon: lucide.Download, TestID: "object-download", OnPress: func() {
					p.open.Set(false)
					p.download(p.bucket.Ref, o)
				}},
			}}
	})
}

// previewHeight is the room of a preview, the same while it loads so that the dialog keeps still.
const previewHeight core.Points = 220

func (p *folder) previewBox(cx *core.Scope, o Object) core.Node {
	loaded := core.NewResource(cx, func() (string, bool) { return o.Key, p.open.Get() }, func(ctx context.Context, _ string, _ core.ResourceInfo) (preview, error) { return p.preview(ctx, o) })
	box := core.Style{Height: core.Pt(previewHeight), BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: 8, Overflow: core.Hidden}
	return core.View{Style: box, TestID: "preview", Children: []core.Node{
		kit.Async[preview]{Resource: loaded, Then: func(cx *core.Scope, get func() preview) core.Node {
			got := core.Untracked(cx, get)
			switch {
			case got.picture != nil:
				return ui.Image{Source: core.ImageSource{Data: got.picture}, Label: displayName(o.Key), ResizeMode: core.ScaleDown, TestID: "preview-image", Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: ui.ColorInset, CornerRadius: core.Zero}}
			case got.binary:
				return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
					core.Text{Content: locales.NoPreview(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "no-preview"}}}
			}
			children := []core.Node{editor.Editor{Value: func() string { return got.text }, Language: path.Ext(o.Key), ReadOnly: true, SoftWrap: true, NoActiveLine: true, ScrollBeyondLastLine: -1, Label: displayName(o.Key), TestID: "preview-text", Style: ui.FillRest}}
			if got.cut {
				children = append(children, core.Text{Content: locales.PreviewCut(cx, kit.Bytes(cx, maxText)), TestID: "preview-cut",
					Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(6, 10), Background: ui.ColorInset})})
			}
			return core.VStack(ui.FillRest, children...)
		}},
	}}
}
