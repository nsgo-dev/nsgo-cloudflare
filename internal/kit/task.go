package kit

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Task runs requests that change something, one at a time: Busy drives a button's spinner, and a second Run while one goes does nothing, so a double press never sends a request twice.
type Task struct {
	cx   *core.Scope
	busy *core.Signal[bool]
	err  *core.Signal[error]
	// now is the run that goes, nil between runs.
	now *run
}

type run struct{ cancel context.CancelFunc }

// NewTask returns a task that lives as long as cx: leaving the page cancels what it runs.
func NewTask(cx *core.Scope) *Task {
	return &Task{cx: cx, busy: core.NewSignal(cx, false), err: core.NewSignal[error](cx, nil)}
}

// Busy reports whether the task runs.
func (t *Task) Busy() bool { return t.busy.Get() }

// Err is why the last run failed, nil while one goes. A dialog shows it beside its fields.
func (t *Task) Err() error { return t.err.Get() }

// Reset forgets the last failure, as when a dialog opens again.
func (t *Task) Reset() { t.err.Set(nil) }

// Stop gives up the run that goes, if one does, and is ready for another. Its request may have been answered already: done still follows a success, and a failure that is not its own ending shows as a toast.
func (t *Task) Stop() bool {
	if t.now == nil {
		return false
	}
	t.now.cancel()
	t.now = nil
	t.busy.Set(false)
	return true
}

// Follow ties t to a dialog: opening it forgets the last failure, and closing it gives up the request it sent, which Cloudflare may have carried out all the same.
func (t *Task) Follow(open *core.Signal[bool]) {
	t.cx.Effect(func() {
		if open.Get() {
			t.Reset()
		} else if t.Stop() {
			if toaster := toasterKey.Use(t.cx); toaster != nil {
				toaster.Show(ui.ToastContent{Title: locales.Stopped(t.cx)})
			}
		}
	})
}

// Run calls work on a goroutine of its own, then done on the graph's goroutine when it succeeded, and shows a failure as a toast. work must touch no signals.
func (t *Task) Run(work func(ctx context.Context) error, done func()) { t.run(work, done, false) }

// RunQuiet is Run leaving a failure to Err, for a dialog that shows it itself.
func (t *Task) RunQuiet(work func(ctx context.Context) error, done func()) { t.run(work, done, true) }

func (t *Task) run(work func(ctx context.Context) error, done func(), quiet bool) {
	if t.busy.GetUntracked() {
		return
	}
	t.err.Set(nil)
	t.busy.Set(true)
	var ctx context.Context
	t.cx.Run(func() { ctx = t.cx.Context() })
	r := &run{}
	ctx, r.cancel = context.WithCancel(ctx)
	t.now = r
	go func() {
		err := work(ctx)
		r.cancel()
		t.cx.Post(func() {
			stopped := t.now != r
			if !stopped {
				t.now = nil
				t.busy.Set(false)
			}
			if err == nil {
				if done != nil {
					done()
				}
				return
			}
			if !stopped {
				t.err.Set(err)
			}
			if stopped || !quiet {
				Fail(t.cx, err)
			}
		})
	}()
}
