package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Strip is tabs that scroll sideways where they do not fit, as on a phone, with the chosen one brought into view. Either end fades while more of them are past it, as nothing else would tell when a tab ends right at the edge. Underlined tabs get the line of the page they stand over.
func Strip[T comparable](cx *core.Scope, tabs ui.Tabs[T]) core.Node {
	labels := map[T]*core.Ref{}
	tabs.Options = slices.Clone(tabs.Options)
	for i, o := range tabs.Options {
		labels[o.Value] = &core.Ref{}
		tabs.Options[i].Content = core.Text{Content: o.Label, MaxLines: 1, Ref: labels[o.Value]}
	}
	style := core.Style{FlexShrink: core.NoShrink}
	if tabs.Variant == ui.TabsUnderline {
		style.Borders, style.BorderColor = core.Edges{Bottom: 1}, ui.ColorLine
	}
	room, content, offset := core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, core.Points(0))
	before := core.NewMemo(cx, func() bool { return offset.Get() > 1 })
	more := core.NewMemo(cx, func() bool { return content.Get()-room.Get()-offset.Get() > 1 })
	scroll, all, shown := &core.Ref{}, &core.Ref{}, false
	cx.Effect(func() {
		ref, past := labels[tabs.Value()], content.Get()-room.Get()
		if ref == nil || room.Get() == 0 || past <= 0 {
			return
		}
		label, ok := ref.Bounds()
		row, placed := all.Bounds()
		if !ok || !placed {
			return
		}
		// Only the strip scrolls: Ref.Reveal would move the page around it too.
		at := label.Origin.X - row.Origin.X + (label.Size.Width-room.Get())/2
		scroll.ScrollTo(core.Point{X: min(max(at, 0), past)}, shown)
		shown = true
	})
	return core.View{Style: style, OnLayout: func(b core.Bounds) { room.Set(b.Size.Width) }, Children: []core.Node{
		core.Scroll{Ref: scroll, Horizontal: true, HideIndicator: true, OnScroll: func(e core.ScrollEvent) { offset.Set(e.Offset.X) }, StyleFunc: func() core.Style {
			if !before.Get() && !more.Get() {
				return core.Style{}
			}
			// Evenly placed, so that the outer ones take a tenth of the strip to go.
			colors := slices.Repeat([]core.Color{core.RGB(0x000000)}, 11)
			if before.Get() {
				colors[0] = core.RGBA(0x000000, 0)
			}
			if more.Get() {
				colors[10] = core.RGBA(0x000000, 0)
			}
			angle := float32(90)
			if cx.Env().RTL() {
				angle = 270
			}
			mask := core.LinearGradient(angle, colors...)
			return core.Style{Mask: &mask}
		}, Children: []core.Node{core.View{Ref: all, OnLayout: func(b core.Bounds) { content.Set(b.Size.Width) }, Children: []core.Node{tabs}}}},
	}}
}
