package r2_test

import (
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/exampletest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// An app has one bucket as a page of its own: Item opens it over the list of all, and Back leads from there to where the app came from.
func ExampleView() {
	s := cftest.Demo().Session()
	app := func(cx *core.Scope) core.Node {
		open := core.NewSignal(cx, false)
		return core.Dynamic(func(*core.Scope) core.Node {
			if !open.Get() {
				return ui.Button{Text: "Our backups", OnPress: func() { open.Set(true) }}
			}
			return r2.View{Session: s, AccountID: cftest.AccountID, Item: "acme-backups", Back: func() { open.Set(false) }}
		})
	}

	// An app gives it to nsgo.SetMainView. This window is in memory, as a test's is.
	window, end := exampletest.Show(app)
	defer end()
	window.Press("text:Our backups")
	window.WaitFor("text:db", 5*time.Second)
	fmt.Println("the bucket's folder shows")
	window.Back()
	window.WaitFor("text:acme-assets", 5*time.Second)
	fmt.Println("the other buckets show")
	window.Press("id:leave")
	window.WaitFor("text:Our backups", 5*time.Second)
	fmt.Println("the app's own page shows")
	// Output:
	// the bucket's folder shows
	// the other buckets show
	// the app's own page shows
}
