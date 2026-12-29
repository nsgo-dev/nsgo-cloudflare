package aigateway

import (
	"bytes"
	"cmp"
	"context"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// logPage is a request that went through a gateway: what is known of it, and what it sent and was answered, or the event Workers Logs has of it.
type logPage struct {
	cx                       *core.Scope
	log                      Log
	request, response, event *core.Resource[Body]
	width                    *core.Signal[core.Points]
	// rating is what someone thinks of the answer, and rated what keeps another.
	rating *core.Resource[Rating]
	rate   func(ctx context.Context, r Rating) error
	rated  *kit.Task
}

func newLogPage(cx *core.Scope, client *Client, gateway string, l Log) *logPage {
	p := &logPage{cx: cx, log: l, width: core.NewSignal(cx, core.Points(0))}
	if l.Event != nil {
		p.event = core.NewResource(cx, nil, func(context.Context, struct{}, core.ResourceInfo) (Body, error) {
			return Body{Data: l.Event, ContentType: "application/json"}, nil
		})
		return p
	}
	load := func(get func(ctx context.Context, id, logID string) (Body, error)) *core.Resource[Body] {
		return core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Body, error) {
			if l.BodiesSkipped {
				return Body{}, nil
			}
			return get(ctx, gateway, l.ID)
		})
	}
	p.rating = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Rating, error) {
		return client.Rating(ctx, gateway, l)
	})
	p.rate, p.rated = func(ctx context.Context, r Rating) error { return client.Rate(ctx, gateway, l.ID, r) }, kit.NewTask(cx)
	p.request, p.response = load(client.RequestBody), load(client.ResponseBody)
	return p
}

// wideEnough is the least width of a page whose facts stand beside the bodies.
const wideEnough core.Points = 720

func (p *logPage) page(cx *core.Scope, back func()) base.NavPage {
	wide := core.NewMemo(cx, func() bool { return cmp.Or(p.width.Get(), cx.Env().Window().Width) >= wideEnough })
	return kit.Page{Title: modelText(p.log), Back: back, TestID: "log-page", Body: core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { p.width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			var bodies []core.Node
			if p.event != nil {
				bodies = append(bodies, p.body(cx, locales.Event(cx), "event", p.event))
			} else {
				bodies = append(bodies, p.body(cx, locales.Request(cx), "request", p.request), p.body(cx, locales.Response(cx), "response", p.response))
			}
			if !wide.Get() {
				return kit.Scroll(append([]core.Node{p.facts(cx)}, bodies...)...)
			}
			column := core.Style{Gap: 20, Padding: core.All(16)}
			return core.HStack(ui.FillRest.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch}),
				core.Scroll{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{core.VStack(column, bodies...)}},
				core.Scroll{Style: core.Style{Width: core.Pt(300), FlexShrink: core.NoShrink, Borders: core.Edges{Left: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{core.VStack(column, p.facts(cx))}})
		})}}}.Screen(cx)
}

func (p *logPage) facts(cx *core.Scope) core.Node {
	l := p.log
	rows := []core.Node{ui.FormRow{Title: locales.Status(cx), Control: core.HStack(core.Style{Gap: 6}, statusBadge(cx, func() Log { return l }))}}
	value := func(title, text string) {
		if text != "" {
			rows = append(rows, ui.FormRow{Title: title, Value: func() string { return text }})
		}
	}
	value(locales.Provider(cx), ProviderName(l.Provider))
	value(locales.Duration(cx), durationText(cx, l.Duration))
	if l.TokensIn > 0 || l.TokensOut > 0 {
		value(locales.TokensIn(cx), kit.Count(cx, float64(l.TokensIn)))
		value(locales.TokensOut(cx), kit.Count(cx, float64(l.TokensOut)))
	}
	value(locales.Cost(cx), costText(l.Cost))
	value(locales.Time(cx), kit.Time(cx, l.Time))
	// Long values go under their names, whole, since they are there to be copied.
	long := func(title, text string) {
		if text != "" {
			rows = append(rows, ui.FormRow{Title: title, Detail: text, DetailStyle: ui.TypeCode, Control: kit.CopyButton(cx, title, func() string { return text })})
		}
	}
	long(locales.Model(cx), l.Model)
	long(locales.Path(cx), l.Path)
	long(locales.LogID(cx), l.ID)
	if l.Metadata != "{}" && l.Metadata != "null" {
		long(locales.Metadata(cx), l.Metadata)
	}
	if p.rating != nil {
		rows = append(rows, ui.FormRow{Title: locales.Rating(cx), Control: core.HStack(core.Style{Gap: 4}, p.thumb(cx, Good), p.thumb(cx, Bad)), TestID: "rating"})
	}
	return ui.FormSection{Children: rows, TestID: "facts"}
}

// thumb rates the answer r, and takes that back when it is what it has.
func (p *logPage) thumb(cx *core.Scope, r Rating) core.Node {
	now := func() Rating { v, _ := p.rating.Get(); return v }
	button := ui.IconButton{Icon: lucide.ThumbsUp, Label: locales.GoodAnswer(cx), TestID: "rate-good"}
	if r == Bad {
		button = ui.IconButton{Icon: lucide.ThumbsDown, Label: locales.BadAnswer(cx), TestID: "rate-bad"}
	}
	button.Selected = func() bool { return now() == r }
	button.Disabled = func() bool { return p.rating.Loading() || p.rated.Busy() }
	button.OnPress = func() {
		next := r
		if core.Untracked(p.cx, now) == r {
			next = Unrated
		}
		p.rated.Run(func(ctx context.Context) error { return p.rate(ctx, next) }, func() { kit.Settle(p.cx, p.rating, next) })
	}
	return button
}

// shownBytes is how much of a body the page shows. Laying out a text of megabytes would freeze it; Copy and Save have the whole.
const shownBytes = 20_000

func (p *logPage) body(cx *core.Scope, title, name string, r *core.Resource[Body]) core.Node {
	loaded := func() Body { b, _ := r.Get(); return b }
	return core.View{Style: core.Style{Gap: 6}, TestID: name, Children: []core.Node{
		core.HStack(core.Style{Gap: 4, MinHeight: core.Pt(28)},
			core.Text{Content: title, Style: ui.TypeTitle}, core.Spacer(),
			core.Show{When: func() bool { return len(loaded().Data) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{Gap: 4},
					core.Text{ContentFunc: func() string { return kit.Bytes(cx, float64(len(loaded().Data))) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
					core.Show{When: func() bool { return utf8.Valid(loaded().Data) }, Then: func(cx *core.Scope) core.Node {
						return kit.CopyButton(cx, title, func() string { return pretty(loaded().Data) })
					}},
					ui.IconButton{Icon: lucide.Download, Label: locales.SaveNamed(cx, title), TestID: "save-" + name, OnPress: func() {
						b := core.Untracked(p.cx, loaded)
						p.cx.SaveFile(core.SaveOptions{Name: name + "-" + p.log.ID + extension(b), MIME: b.ContentType, Data: b.Data}, func(_ bool, _ string, err error) { kit.Fail(p.cx, err) })
					}})
			}}),
		kit.Async[Body]{Resource: r, IsEmpty: func(b Body) bool { return len(b.Data) == 0 }, Style: core.Style{Padding: core.All(core.Zero), MinHeight: core.Pt(120)},
			Empty: note(locales.NotStored(cx), "not-stored"), Then: func(cx *core.Scope, get func() Body) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					data := get().Data
					if !utf8.Valid(data) {
						return note(locales.Binary(cx), "binary")
					}
					text := pretty(data)
					shown := cut(text, shownBytes)
					nodes := []core.Node{core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.All(12)}, Children: []core.Node{
						core.Text{Content: shown, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: name + "-text"}}}}
					if len(shown) < len(text) {
						nodes = append(nodes, core.Text{Content: locales.Shown(cx, kit.Bytes(cx, float64(len(shown))), kit.Bytes(cx, float64(len(text)))), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: name + "-cut"})
					}
					return core.VStack(core.Style{Gap: 6}, nodes...)
				})
			}},
	}}
}

func note(text, id string) core.Node {
	return core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: id}
}

// pretty indents JSON, and leaves other text, such as a stream's, as it is.
func pretty(data []byte) string {
	var out bytes.Buffer
	if segjson.Indent(&out, data, "", "  ") != nil {
		return string(data)
	}
	return out.String()
}

// cut is the start of text of at most size bytes, ending between two characters.
func cut(text string, size int) string {
	if len(text) <= size {
		return text
	}
	for size > 0 && !utf8.RuneStart(text[size]) {
		size--
	}
	return text[:size]
}

// extension names a saved body's kind.
func extension(b Body) string {
	switch {
	case gjson.ValidBytes(b.Data):
		return ".json"
	case strings.HasPrefix(b.ContentType, "image/"), strings.HasPrefix(b.ContentType, "audio/"):
		_, kind, _ := strings.Cut(b.ContentType, "/")
		return "." + kind
	case utf8.Valid(b.Data):
		return ".txt"
	}
	return ".bin"
}
