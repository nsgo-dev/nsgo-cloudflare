package r2

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// lockSection lists the bucket's lock rules, each with a switch.
func (p *settings) lockSection(cx *core.Scope, locks *core.Resource[Rules[LockRule]], add *core.Signal[bool], edit core.Node) core.Node {
	return ui.FormSection{Title: locales.Locks(cx), Footer: locales.LocksNote(cx), TestID: "locks", Children: []core.Node{
		rows(cx, locks, func(cx *core.Scope, get func() Rules[LockRule]) core.Node {
			return ruleRows(cx, locales.NoLocks(cx), func() []LockRule { return get().Rules }, func(r LockRule) core.Node {
				return ui.FormRow{Title: r.ID, Detail: keysText(cx, r.Prefix, "") + " · " + retentionText(cx, r.Condition), TestID: "lock-" + r.ID, Control: core.HStack(core.Style{Gap: 8, FlexShrink: core.NoShrink},
					ui.IconButton{Icon: lucide.Trash, Label: locales.RemoveDomain(cx, r.ID), TestID: "lock-remove", OnPress: func() {
						p.confirm.Ask(locales.RemoveDomainTitle(p.cx, r.ID), locales.RemoveLockText(p.cx), locales.Remove(p.cx),
							func(ctx context.Context) error { return p.client.RemoveLock(ctx, p.AccountID, p.bucket.Ref, r.ID) }, locks.Refetch)
					}},
					ui.Switch{Label: r.ID, Checked: func() bool { return r.Enabled }, Disabled: p.task.Busy, TestID: "lock-switch", OnChange: func(on bool) {
						p.task.Run(func(ctx context.Context) error {
							return p.client.SetLockEnabled(ctx, p.AccountID, p.bucket.Ref, r.ID, on)
						}, locks.Refetch)
					}},
				)}
			})
		}),
		ui.FormRow{Title: locales.AddLock(cx), Variant: ui.FormRowAccent, OnPress: func() { add.Set(true) }, TestID: "add-lock"},
		edit,
	}}
}

// retentionText says how long an object is kept.
func retentionText(cx *core.Scope, r Retention) string {
	switch r.Type {
	case RetainAge:
		return locales.KeptFor(cx, span(cx, r.Age()))
	case RetainDate:
		day, _, _ := strings.Cut(r.Date, "T")
		if t, err := time.Parse(time.DateOnly, day); err == nil {
			day = kit.Date(cx, t, "yMMMd")
		}
		return locales.KeptUntil(cx, day)
	case RetainForever:
		return locales.KeptForever(cx)
	}
	return r.Type
}

// maxDays is as many as fit in a time.Duration, some 290 years.
const maxDays = 100_000

// lockForm asks for a new rule.
func (p *settings) lockForm(cx *core.Scope, open *core.Signal[bool], done func()) core.Node {
	name, prefix, kind := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, RetainAge)
	days, until := core.NewSignal(cx, 0.0), core.NewSignal(cx, base.DateValue{})
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			name.Set("")
			prefix.Set("")
			kind.Set(RetainAge)
			days.Set(30)
			until.Set(base.DateValue{})
		}
	})
	full := core.Style{Width: core.Pct(100)}
	return kit.Form{Open: open, Title: locales.AddLock(cx), Action: locales.Add(cx), TestID: "lock-form", Reload: done, Done: done,
		Valid: func() bool {
			return strings.TrimSpace(name.Get()) != "" && (kind.Get() != RetainDate || !until.Get().Start.IsZero())
		},
		Submit: func() func(ctx context.Context) error {
			rule := LockRule{ID: strings.TrimSpace(name.GetUntracked()), Enabled: true, Prefix: prefix.GetUntracked(), Condition: Retention{Type: kind.GetUntracked()}}
			switch rule.Condition.Type {
			case RetainAge:
				rule.Condition.MaxAge = int64(math.Round(days.GetUntracked())) * 24 * 60 * 60
			case RetainDate:
				// As in lifecycle rules a day starts with UTC's.
				rule.Condition.Date = until.GetUntracked().Start.Format(time.DateOnly) + "T00:00:00Z"
			}
			taken := errors.New(locales.LockExists(cx))
			return func(ctx context.Context) error {
				err := p.client.AddLock(ctx, p.AccountID, p.bucket.Ref, rule)
				if errors.Is(err, ErrLockExists) {
					return taken
				}
				return err
			}
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "lock-name"}),
			kit.TextField(locales.KeyStarts(cx), prefix, ui.Input{Placeholder: "legal/", TestID: "lock-prefix"}),
			kit.Field{Label: locales.Keep(cx), Control: ui.Select[string]{Label: locales.Keep(cx), Value: kind.Get, OnChange: kind.Set, Style: full, TestID: "lock-kind", Options: []ui.Option[string]{
				{Value: RetainAge, Label: locales.ForDays(cx)}, {Value: RetainDate, Label: locales.UntilDate(cx)}, {Value: RetainForever, Label: locales.Forever(cx)}}}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch kind.Get() {
				case RetainAge:
					return kit.Field{Label: locales.Days(cx), Control: ui.NumberInput{Label: locales.Days(cx), Value: days.Get, OnChange: days.Set, Min: 1, Max: maxDays, Step: 1, Precision: 1, Style: full, TestID: "lock-days"}}
				case RetainDate:
					return kit.Field{Label: locales.Date(cx), Control: ui.DatePicker{Label: locales.Date(cx), Value: until.Get, OnChange: until.Set, Style: full, TestID: "lock-date",
						DisabledMatcher: func(day time.Time) bool { return day.Before(cx.Now()) }}}
				}
				return nil
			}),
		}}
}
