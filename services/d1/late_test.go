package d1_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

// TestLeaveAsExportEnds leaves the page after the file is whole and before the page heard of it: nobody is left to hand the file to, so it goes.
func TestLeaveAsExportEnds(t *testing.T) {
	s := late.New(cftest.Demo())
	var shown *core.Signal[bool]
	var dir string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		shown, dir = core.NewSignal(cx, true), cx.CacheDir()
		return core.Show{When: shown.Get, Then: func(*core.Scope) core.Node { return d1.View{Session: s.Session(), AccountID: account} }}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	download := s.Hold(http.MethodGet, ".sql")
	app.Press("id:export")
	download.Given()
	files := func() []string {
		names, _ := filepath.Glob(filepath.Join(dir, "d1-export-*"))
		return names
	}
	written := func() bool {
		for _, name := range files() {
			if i, err := os.Stat(name); err == nil && i.Size() > 0 {
				return true
			}
		}
		return false
	}
	// The engine's goroutine is held here, so that what the export posts to the page finds it gone.
	app.Post(func() {
		download.Arrive()
		for end := time.Now().Add(wait); !written() && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		shown.Set(false)
	})
	app.WaitUntil(wait, func() bool { return len(files()) == 0 })
	if len(app.Saves) > 0 {
		t.Fatalf("the page that is gone saves %+v", app.Saves)
	}
}
