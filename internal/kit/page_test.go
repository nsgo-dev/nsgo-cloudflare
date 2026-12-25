package kit_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestUnderSystemHeader starts a page's body below the system's bar on a phone, which lies over the page.
func TestUnderSystemHeader(t *testing.T) {
	for name, body := range map[string]core.Node{
		"still":  core.Text{Content: "Body", TestID: "body"},
		"scroll": core.View{TestID: "body", Style: core.Style{FlexGrow: 1}, Children: []core.Node{kit.Scroll(core.Text{Content: "Body"})}},
	} {
		for _, os := range []core.OS{core.OSAndroid, core.OSIOS} {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				return kit.Single(cx, kit.Page{Title: "Title", Body: body})
			}, nsgotest.Size(400, 800), nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomPhone, Locale: "en-US", SafeArea: core.Edges{Top: 24}, HeaderHeight: 64, LargeHeaderHeight: 152}))
			if top := app.Find("id:body").Bounds().Origin.Y; top != 88 {
				t.Errorf("%s on %v: the body starts at %v, the bar ends at 88", name, os, top)
			}
		}
	}
}
