package workflows

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// longestWait is what the time between two polls grows to while they fail.
const longestWait = time.Minute

// poll keeps a page up to date while something on it runs: it asks again every so often and shows what changed, with no sign of loading, and rests while the app is in the background.
type poll struct {
	cx   *core.Scope
	task *kit.Task
	// failed is why the last one did not work, and fails how many in a row did not.
	failed *core.Signal[error]
	fails  int
	// shown counts what the page showed, for dropping an answer to a question asked before that.
	shown int
	busy  func() bool
	again func()
	ask   func() (work func(ctx context.Context) error, done func())
}

// newPoll asks after every, not at all while that is 0 or busy says that the page loads by itself, which again has it do anew. watch reads what the page shows. ask reads what to ask for and returns the request with what shows its answer.
func newPoll(cx *core.Scope, every func() time.Duration, busy func() bool, again, watch func(), ask func() (work func(ctx context.Context) error, done func())) *poll {
	p := &poll{cx: cx, task: kit.NewTask(cx), failed: core.NewSignal[error](cx, nil), busy: busy, again: again, ask: ask}
	cx.Effect(func() {
		watch()
		busy()
		p.shown++
		p.fails = 0
		p.failed.Set(nil)
	})
	cx.Effect(func() {
		if err := p.task.Err(); err != nil {
			p.fails++
			p.failed.Set(err)
		}
	})
	cx.Effect(func() {
		watch()
		p.failed.Get()
		wait := every()
		if wait == 0 || busy() || p.task.Busy() || cx.Env().Lifecycle() == core.LifecycleBackground {
			return
		}
		stop := cx.AfterFunc(min(wait<<min(p.fails, 6), max(wait, longestWait)), p.now)
		cx.Cleanup(func() { stop() })
	})
	return p
}

// now asks at once, giving up a question that is still out, as after an action whose effect it might not show.
func (p *poll) now() {
	if core.Untracked(p.cx, p.busy) {
		// What the page loads was asked for before the action, and would show what was.
		p.again()
		return
	}
	p.task.Stop()
	shown := p.shown
	work, done := p.ask()
	p.task.RunQuiet(work, func() {
		if p.shown == shown {
			done()
		}
	})
}
