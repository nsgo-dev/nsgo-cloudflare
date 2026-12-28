package kit_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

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

// TestToastUnderHeader leaves the way back in reach while a toast shows, on a desktop's narrow window and under the bars of phones.
func TestToastUnderHeader(t *testing.T) {
	// A wide window has room beside the title, and a dialog's own right below.
	wide := toastOf(t, 1120, core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"})
	if top := wide.Find("role:button Close").WindowFrame().Origin.Y; top > 44 {
		t.Errorf("in a wide window the toast's button is at %v", top)
	}
	for name, env := range map[string]core.Environment{
		"desktop": {OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"},
		"iPhone":  {OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US", SafeArea: core.Edges{Top: 59}, HeaderHeight: 44},
		"Android": {OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "en-US", SafeArea: core.Edges{Top: 24}, HeaderHeight: 64},
	} {
		app := toastOf(t, 360, env)
		bar := env.SafeArea.Top + max(44, env.HeaderHeight)
		if top := app.Find("role:button Close").WindowFrame().Origin.Y; top < bar {
			t.Errorf("%s: the toast's button is at %v, over the bar that ends at %v", name, top, bar)
		}
	}
}

// toastOf is a page over which a toast shows.
func toastOf(t *testing.T, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return kit.Root(cx, func(cx *core.Scope) core.Node {
			return kit.Single(cx, kit.Page{Title: "Title", Back: func() {}, Body: ui.Button{Text: "Save", TestID: "save", OnPress: func() { kit.Notify(cx, "Saved") }}})
		})
	}, nsgotest.Size(width, 720), nsgotest.Environment(env))
	app.Press("id:save")
	app.WaitFor("text:Saved", 5*time.Second)
	app.Advance(time.Second)
	return app
}
