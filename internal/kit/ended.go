package kit

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Ended is something the user waits for that came to its end, or that stopped working.
type Ended struct {
	// ID is the thing's, the same however often its end is told.
	ID            string
	Title, Detail string
	Failed        bool
}

// Watch is what a console wants to hear of the ends of what takes long.
type Watch struct {
	Tell func(Ended)
	// Away reports whether nobody looks at the window now.
	Away func() bool
}

var watchKey = core.NewKey[*Watch]("nsgo-cloudflare watch", nil)

// ProvideWatch has the views under cx tell w.
func ProvideWatch(cx *core.Scope, w *Watch) { watchKey.Provide(cx, w) }

// Tell tells the console of an end.
func Tell(cx *core.Scope, e Ended) {
	if w := watchKey.Use(cx); w != nil {
		w.Tell(e)
	}
}

// Work is a kind of what takes long.
type Work string

const (
	Deploying Work = "deployment"
	Building  Work = "build"
	Uploading Work = "upload"
	Importing Work = "import"
	Exporting Work = "export"
	Encoding  Work = "encoding"
	Crawling  Work = "crawl"
	Scanning  Work = "scan"
)

// TellWork is Tell for work of name, called id where there may be several at a time.
func TellWork(cx *core.Scope, work Work, id, name, detail string, failed bool) {
	how := "well"
	if failed {
		how = "badly"
	}
	Tell(cx, Ended{ID: string(work) + "/" + id, Title: core.Untracked(cx, func() string { return locales.Ended(cx, string(work), name, how) }), Detail: detail, Failed: failed})
}

// TellEnd is an Ends for work of name.
func TellEnd(cx *core.Scope, work Work, name func() string) func(error) {
	return func(err error) {
		detail := ""
		if err != nil {
			detail = core.Untracked(cx, func() string { return Explain(cx, err) })
		}
		of := core.Untracked(cx, name)
		TellWork(cx, work, of, of, detail, err != nil)
	}
}

// ended tells ends of a run that nobody gave up.
func ended(ends func(error), err error) {
	if ends != nil && session.KindOf(err) != session.KindCanceled {
		ends(err)
	}
}

// WhileAway runs work each d for as long as cx lasts while nobody looks and the console wants to hear of ends.
func WhileAway(cx *core.Scope, d time.Duration, work func()) {
	w := watchKey.Use(cx)
	if w == nil {
		return
	}
	away, ticks := core.NewMemo(cx, w.Away), core.NewSignal(cx, 0)
	cx.Effect(func() {
		if !away.Get() {
			return
		}
		ticks.Get()
		cx.AfterFunc(d, func() {
			work()
			ticks.Update(func(n int) int { return n + 1 })
		})
	})
}
