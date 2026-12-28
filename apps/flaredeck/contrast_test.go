package main

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// TestContrast holds the words of every service's first page, and of the first row there, to WCAG's 4.5:1 against what they stand on, in the app's colours by day and by night.
func TestContrast(t *testing.T) {
	onlyHeadless(t)
	for _, dark := range []bool{false, true} {
		paper := theme().Light.Background
		if dark {
			paper = theme().Dark.Background
		}
		for _, s := range console.Services() {
			t.Run(s.ID+"/dark="+strconv.FormatBool(dark), func(t *testing.T) {
				t.Parallel()
				app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
					cx.SetTheme(theme())
					return core.View{Style: core.Style{FlexGrow: 1, Background: core.ColorBackground, Color: core.ColorText}, Children: []core.Node{
						console.View{Session: cftest.Demo().Session(), Selected: core.NewSignal(cx, s.ID)}}}
				}, nsgotest.Size(1000, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
				app.WaitFor("id:service-"+s.ID, 5*time.Second)
				legible(t, app, s.ID, paper)
				for _, row := range app.Query("role:button") {
					if id := row.Props.TestID; strings.Contains(id, "-") && row.Parent != nil && !strings.HasPrefix(id, "service-") && len(row.Children) > 1 {
						app.Press("id:" + id)
						legible(t, app, id, paper)
						break
					}
				}
			})
		}
	}
}

// legible checks the texts that show and can be used, once the page has what it asked for.
func legible(t *testing.T, app *nsgotest.App, page string, paper core.Color) {
	t.Helper()
	app.Advance(time.Second)
	app.WaitForGone("id:loading", 5*time.Second)
	var walk func(n *nsgotest.LayoutNode)
	walk = func(n *nsgotest.LayoutNode) {
		v := n.View
		if n.Hidden || v.Props.Disabled {
			return
		}
		if c := v.TextStyle.Color; v.Kind == nsgotest.KindText && strings.TrimSpace(v.Text) != "" && c != 0 && !c.IsDeferred() {
			back := behind(v, paper)
			if got := contrast(c.Over(back), back); got < 4.5 {
				t.Errorf("%s: %q has a contrast of %.2f", page, v.Text, got)
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(app.LayoutTree())
}

// behind is the colour v stands on: its own and its parents' backgrounds, one over the other.
func behind(v *nsgotest.View, paper core.Color) core.Color {
	if v == nil {
		return paper
	}
	back := behind(v.Parent, paper)
	if c := v.Style.Background; c != 0 && !c.IsDeferred() {
		return c.Over(back)
	}
	return back
}

// contrast is WCAG's ratio of two opaque colours.
func contrast(a, b core.Color) float64 {
	light := func(c core.Color) float64 {
		part := func(x float64) float64 {
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		red, green, blue, _ := c.Components()
		return 0.2126*part(red) + 0.7152*part(green) + 0.0722*part(blue)
	}
	x, y := light(a), light(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
