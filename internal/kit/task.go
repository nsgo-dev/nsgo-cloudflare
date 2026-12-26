package kit

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Task runs requests that change something, one at a time: Busy drives a button's spinner, and a second Run while one goes does nothing, so a double press never sends a request twice.
type Task struct {
	// Ends, unless nil, hears how each run ended that nobody gave up, after done.
	Ends func(err error)
	cx   *core.Scope
	busy *core.Signal[bool]
	err  *core.Signal[error]
	// now is the run that goes, nil between runs.
	now *run
	// unsure is set from when a run starts until it is known how it ended.
	unsure bool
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
func (t *Task) Reset() {
	t.err.Set(nil)
	t.unsure = false
}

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

// Unsure reports whether the last run may have changed something though it did not succeed: it still goes, was given up, or lost its answer, where a refusal changes nothing. What shows the thing is then to load again, or the user would make it twice.
func (t *Task) Unsure() bool { return t.unsure }

// unsure reports whether the request that ended with err may have been carried out.
func unsure(err error) bool {
	if e, ok := session.AsAPIError(err); ok {
		return e.Status >= http.StatusInternalServerError
	}
	if session.KindOf(err) == session.KindReadOnly {
		return false
	}
	// Nothing goes out before there is a connection to a host that proved who it is.
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return false
	}
	op, ok := errors.AsType[*net.OpError](err)
	return !ok || op.Op != "dial" && op.Op != "proxyconnect"
}

// lost reports whether err is that of a change that went out and got no answer. Trying it again could make a second one.
func lost(err error) bool {
	e, ok := errors.AsType[*url.Error](err)
	// The analytics, those of Analytics Engine, whether domains are for sale, the stored logs and what a request would meet are asked for with a POST.
	return ok && !strings.EqualFold(e.Op, http.MethodGet) && !strings.HasSuffix(e.URL, "/graphql") && !strings.HasSuffix(e.URL, "/analytics_engine/sql") && !strings.HasSuffix(e.URL, "/registrar/domain-check") && !strings.HasSuffix(e.URL, "/request-tracer/trace") && !strings.Contains(e.URL, "/workers/observability/telemetry/") && unsure(err)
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
	t.now, t.unsure = r, true
	go func() {
		err := work(ctx)
		r.cancel()
		t.cx.Post(func() {
			stopped := t.now != r
			if !stopped {
				t.now = nil
				t.busy.Set(false)
				t.unsure = err != nil && unsure(err)
			}
			if !stopped {
				defer ended(t.Ends, err)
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
