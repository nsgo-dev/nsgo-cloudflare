package workflows

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

// retentionForm is the dialog that changes how long a workflow's instances are kept.
type retentionForm struct {
	open *core.Signal[bool]
	// success and failed hold a time.Duration's text, that of 0 for the default.
	success, failed *core.Signal[string]
	// was is what they changed from: what the workflow had as the form opened, or what somebody else made of it once the user was told.
	was *core.Signal[Retention]
}

func newRetentionForm(cx *core.Scope) retentionForm {
	return retentionForm{open: core.NewSignal(cx, false), success: core.NewSignal(cx, ""), failed: core.NewSignal(cx, ""), was: core.NewSignal(cx, Retention{})}
}

func (f *retentionForm) filled() Retention {
	success, _ := time.ParseDuration(f.success.Get())
	failed, _ := time.ParseDuration(f.failed.Get())
	return Retention{Success: success, Error: failed}
}

// own is what the workflow's newest version sets by itself.
func (w *workflowPage) own() Retention {
	if versions, _ := w.versions.Get(); len(versions) > 0 {
		return versions[0].Retention
	}
	return Retention{}
}

func (w *workflowPage) editRetention() {
	now := core.Untracked(w.cx, w.own)
	w.keeping.success.Set(now.Success.String())
	w.keeping.failed.Set(now.Error.String())
	w.keeping.was.Set(now)
	w.keeping.open.Set(true)
}

// moved has the form change now, which somebody else made of the retention. A field the user left alone follows it.
func (f *retentionForm) moved(now Retention) {
	was := f.was.GetUntracked()
	if f.success.GetUntracked() == was.Success.String() {
		f.success.Set(now.Success.String())
	}
	if f.failed.GetUntracked() == was.Error.String() {
		f.failed.Set(now.Error.String())
	}
	f.was.Set(now)
}

func (w *workflowPage) retentionDialog(cx *core.Scope) core.Node {
	f := &w.keeping
	field := func(id, label string, value *core.Signal[string], set func(Retention) time.Duration) core.Node {
		return kit.Field{Label: label, Control: ui.Select[string]{Label: label, Value: value.Get, OnChange: value.Set, TestID: id, Style: core.Style{Width: core.Pct(100)}, OptionsFunc: func() []ui.Option[string] {
			const day = 24 * time.Hour
			lengths := []time.Duration{0, time.Hour, day, 3 * day, 7 * day, 14 * day, MaxRetention}
			if now := set(f.was.Get()); !slices.Contains(lengths, now) {
				lengths = append(lengths, now)
				slices.Sort(lengths)
			}
			options := make([]ui.Option[string], len(lengths))
			for i, d := range lengths {
				options[i] = ui.Option[string]{Value: d.String(), Label: orElse(cx, d, locales.Default(cx)), TestID: id + "-" + strconv.Itoa(int(d.Hours()))}
			}
			return options
		}}}
	}
	changed := errors.New(locales.ChangedElsewhere(cx))
	var saved Retention
	return kit.Form{Open: f.open, Title: locales.Retention(cx), TestID: "retention-form", Reload: w.versions.Refetch,
		Fields: []core.Node{
			field("retention-success", locales.CompleteOrTerminated(cx), f.success, func(r Retention) time.Duration { return r.Success }),
			field("retention-error", locales.Errored(cx), f.failed, func(r Retention) time.Duration { return r.Error }),
			core.Text{Content: locales.NewVersionNote(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return f.filled() != f.was.Get() },
		Submit: func() func(ctx context.Context) error {
			was, now := f.was.GetUntracked(), core.Untracked(cx, f.filled)
			return func(ctx context.Context) error {
				found, err := w.client.SetRetention(ctx, w.AccountID, w.name, was, now)
				if errors.Is(err, ErrChanged) {
					w.cx.Post(func() {
						f.moved(found)
						w.versions.Refetch()
					})
					return changed
				}
				saved = found
				return err
			}
		},
		Done: func() {
			kit.Notify(w.page.cx, locales.RetentionSaved(w.page.cx))
			if versions, _ := w.versions.Get(); len(versions) > 0 {
				versions = slices.Clone(versions)
				versions[0].Retention = saved
				w.versions.Mutate(versions)
			}
			w.versions.Refetch()
		}}
}
