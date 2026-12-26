package kit_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestFormTallerThanWindow keeps the buttons of a form of many fields in the window, on a desktop and on a phone, and its last field in reach.
func TestFormTallerThanWindow(t *testing.T) {
	for _, width := range []core.Points{700, 360} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return kit.Root(cx, func(cx *core.Scope) core.Node {
					var fields []core.Node
					for i := range 20 {
						fields = append(fields, kit.TextField(fmt.Sprint("Field ", i), core.NewSignal(cx, ""), ui.Input{TestID: fmt.Sprint("field-", i)}))
					}
					return kit.Form{Open: core.NewSignal(cx, true), Title: "Row", TestID: "form", Fields: fields, Submit: func() func(context.Context) error { return func(context.Context) error { return nil } }}
				})
			}, nsgotest.Size(width, 600))
			app.WaitFor("id:form-submit", wait)
			app.Settle()
			if b := app.Find("id:form-submit").Bounds(); b.Origin.Y+b.Size.Height > 600 {
				t.Errorf("the button at %+v is below a window of 600", b)
			}
			app.ScrollIntoView("id:field-19")
			app.Settle()
			field, button := app.Find("id:field-19").Bounds(), app.Find("id:form-cancel").Bounds()
			if field.Origin.Y+field.Size.Height > button.Origin.Y {
				t.Errorf("the last field at %+v is under the button at %+v", field, button)
			}
		})
	}
}

// TestStrip brings the chosen tab into view without moving the page around the strip, and fades each end of it while tabs are past that.
func TestStrip(t *testing.T) {
	var tab *core.Signal[int]
	app := start(t, func(cx *core.Scope) core.Node {
		tab = core.NewSignal(cx, 0)
		var options []ui.Option[int]
		for i := range 12 {
			options = append(options, ui.Option[int]{Value: i, Label: fmt.Sprint("A rather long tab ", i), TestID: fmt.Sprint("tab-", i)})
		}
		page := core.VStack(core.Style{Width: core.Pt(400)}, core.View{TestID: "above", Style: core.Style{Height: core.Pt(900)}}, kit.Strip(cx, ui.Tabs[int]{Variant: ui.TabsUnderline, Label: "Tabs", Value: tab.Get, OnChange: tab.Set, Options: options}), core.View{Style: core.Style{Height: core.Pt(900)}})
		return core.Scroll{Style: core.Style{FlexGrow: 1}, Children: []core.Node{page}}
	})
	app.Settle()
	fades := func() (start, end bool) {
		for v := app.Find("id:tab-0"); v != nil; v = v.Parent {
			if v.Style.Effects != nil && v.Style.Effects.Mask != nil {
				stops := v.Style.Effects.Mask.Stops
				_, _, _, first := stops[0].Color.Components()
				_, _, _, last := stops[len(stops)-1].Color.Components()
				return first == 0, last == 0
			}
		}
		return false, false
	}
	if start, end := fades(); start || !end {
		t.Errorf("the first tab is chosen: the start fades %v, the end %v", start, end)
	}
	app.Post(func() { tab.Set(11) })
	app.WaitUntil(wait, func() bool {
		b := app.Find("id:tab-11").Bounds()
		return b.Origin.X >= 0 && b.Origin.X+b.Size.Width <= 401
	})
	app.WaitUntil(wait, func() bool { start, end := fades(); return start && !end })
	if y := app.Find("id:above").Bounds().Origin.Y; y != 0 {
		t.Errorf("the page moved by %v", -y)
	}
}
