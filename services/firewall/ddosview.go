package firewall

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

func ddosText(cx *core.Scope, level string) string {
	switch level {
	case DDoSHigh:
		return locales.DdosHigh(cx)
	case DDoSMedium:
		return locales.DdosMedium(cx)
	case DDoSLow:
		return locales.DdosLow(cx)
	case DDoSOff:
		return locales.DdosOff(cx)
	}
	return level
}

// ddosRow leads to how sensitive the protection against HTTP floods is. A token may allow it and not the other rulesets, or the other way round, so it fails by itself.
func (t *managedTab) ddosRow(cx *core.Scope) core.Node {
	now := func() DDoS { d, _ := t.ddos.Get(); return d }
	open, opened := core.NewSignal(cx, false), core.NewSignal(cx, DDoS{})
	level, action := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	row := ui.FormRow{Title: locales.Ddos(cx), TestID: "ddos",
		DetailFunc: func() string {
			d := now()
			var parts []string
			if d.Action != "" {
				parts = append(parts, actionText(cx, d.Action))
			}
			if d.Changes > 0 {
				parts = append(parts, locales.RulesChanged(cx, d.Changes))
			}
			if d.Partial {
				parts = append(parts, locales.DdosPartial(cx))
			}
			return strings.Join(parts, " · ")
		},
		Value: func() string { return ddosText(cx, now().Sensitivity) },
		OnPress: func() {
			d := core.Untracked(cx, now)
			opened.Set(d)
			level.Set(d.Sensitivity)
			action.Set(d.Action)
			open.Set(true)
		}}
	form := core.Dynamic(func(cx *core.Scope) core.Node {
		was := opened.Get()
		wide := core.Style{Width: core.Pct(100)}
		changed := errors.New(locales.Changed(cx))
		return kit.Form{Open: open, Title: locales.Ddos(cx), TestID: "ddos-form", Reload: t.ddos.Refetch,
			Valid: func() bool { return level.Get() != was.Sensitivity || action.Get() != was.Action },
			Fields: []core.Node{
				kit.Field{Label: locales.Sensitivity(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
					levels := []string{DDoSHigh, DDoSMedium, DDoSLow, DDoSOff}
					if !slices.Contains(levels, level.Get()) {
						levels = append(levels, level.Get())
					}
					options := make([]ui.Option[string], len(levels))
					for i, l := range levels {
						options[i] = ui.Option[string]{Value: l, Label: ddosText(cx, l)}
					}
					return options
				}, Value: level.Get, OnChange: level.Set, Label: locales.Sensitivity(cx), Style: wide, TestID: "ddos-sensitivity"}},
				core.Show{When: func() bool { return level.Get() == DDoSOff }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.DdosOffText(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "ddos-off"}
				}},
				kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
					options := []ui.Option[string]{{Label: locales.OwnAction(cx)}}
					// Logging alone is for the plans with more of this protection.
					for _, a := range []string{Block, ManagedChallenge, InteractiveChallenge, Log} {
						if a != Log || was.Action == Log {
							options = append(options, ui.Option[string]{Value: a, Label: actionText(cx, a)})
						}
					}
					if a := was.Action; !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == a }) {
						options = append(options, ui.Option[string]{Value: a, Label: actionText(cx, a)})
					}
					return options
				}, Value: action.Get, OnChange: action.Set, Label: locales.Action(cx), Style: wide, TestID: "ddos-action"}},
			},
			Submit: func() func(ctx context.Context) error {
				next := was
				next.Sensitivity, next.Action = level.GetUntracked(), action.GetUntracked()
				return func(ctx context.Context) error {
					err := t.client.SetDDoS(ctx, t.ZoneID, was, next)
					if errors.Is(err, ErrDDoSChanged) {
						return changed
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(t.cx, locales.Saved(t.cx))
				t.ddos.Refetch()
			}}
	})
	return core.Group{form, core.Dynamic(func(cx *core.Scope) core.Node {
		if err := t.ddos.Err(); err != nil {
			return ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Ddos(cx), Detail: kit.Explain(cx, err), TestID: "ddos"}}}
		}
		return core.Show{When: func() bool { return now().Set != "" }, Then: func(*core.Scope) core.Node {
			return ui.FormSection{Children: []core.Node{kit.Row(row)}}
		}}
	})}
}
