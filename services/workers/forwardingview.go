package workers

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// called tells a Tail Worker from another of the same name.
func (t TailWorker) called() string {
	name := t.Name
	if t.Namespace != "" {
		name = t.Namespace + "/" + name
	}
	if t.Environment != "" {
		name += " (" + t.Environment + ")"
	}
	return name
}

// forwarding is where else the events of the script's runs go, and the dialog that chooses the Workers that get them.
func (s *scriptPage) forwarding(cx *core.Scope) (section, dialog core.Node) {
	open, chosen := core.NewSignal(cx, false), core.NewSignalFunc[[]TailWorker](cx, nil, nil)
	// opened are the Tail Workers as the dialog found them.
	opened := core.NewSignalFunc[[]TailWorker](cx, nil, nil)
	section = ui.FormSection{Title: locales.Forwarding(cx), TestID: "forwarding", Footer: locales.PaidOnly(cx), Children: []core.Node{
		kit.Async[Forwarding]{Resource: s.forwarded, Style: core.Style{MinHeight: core.Pt(80)}, Then: func(cx *core.Scope, get func() Forwarding) core.Node {
			names := func() string {
				all := make([]string, 0, len(get().Tails))
				for _, t := range get().Tails {
					all = append(all, t.called())
				}
				if len(all) == 0 {
					return locales.NoneSet(cx)
				}
				return strings.Join(all, ", ")
			}
			return core.Group{
				kit.Row(ui.FormRow{Title: locales.TailWorkers(cx), Value: names, TestID: "tail-workers", OnPress: func() {
					was := core.Untracked(cx, get).Tails
					opened.Set(was)
					chosen.Set(was)
					open.Set(true)
				}}),
				ui.FormRow{Title: "Workers Logpush", Control: ui.Switch{Label: "Workers Logpush", TestID: "logpush", Disabled: s.task.Busy, Checked: func() bool { return get().Logpush }, OnChange: func(on bool) {
					s.task.Run(func(ctx context.Context) error { return s.client.SetLogpush(ctx, s.AccountID, s.name, on) }, func() {
						// The Tail Workers may have changed since the switch was pressed.
						now := core.Untracked(s.cx, func() Forwarding { f, _ := s.forwarded.Get(); return f })
						now.Logpush = on
						kit.Settle(s.cx, s.forwarded, now)
					})
				}}},
			}
		}}.Render(cx)}}
	// offered are the Workers that can get events, and those that do whatever they can.
	offered := func(was []TailWorker) []TailWorker {
		list := slices.Clone(was)
		scripts, _ := s.scripts.Get()
		for _, script := range scripts {
			if t := (TailWorker{Name: script.Name}); script.Name != s.name && slices.Contains(script.Handlers, "tail") && !slices.Contains(list, t) {
				list = append(list, t)
			}
		}
		return list
	}
	dialog = core.Dynamic(func(cx *core.Scope) core.Node {
		// The rows are those of the moment it opens. They stay as it closes, since the form then still has to see to a request it gives up.
		was := opened.Get()
		var rows core.Group
		for _, t := range core.Untracked(cx, func() []TailWorker { return offered(was) }) {
			rows = append(rows, ui.Checkbox{Text: t.called(), TestID: "tail-" + t.called(), Checked: func() bool { return slices.Contains(chosen.Get(), t) }, OnChange: func(on bool) {
				next := slices.DeleteFunc(slices.Clone(chosen.GetUntracked()), func(o TailWorker) bool { return o == t })
				if on {
					next = append(next, t)
				}
				chosen.Set(next)
			}})
		}
		if len(rows) == 0 {
			rows = append(rows, core.Text{Content: locales.NoTailWorker(cx), TestID: "no-tail-worker", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		same := func() bool {
			now := chosen.Get()
			return len(now) == len(was) && !slices.ContainsFunc(was, func(t TailWorker) bool { return !slices.Contains(now, t) })
		}
		clash := errors.New(locales.TailsChanged(cx))
		return kit.Form{Open: open, Title: locales.TailWorkers(cx), TestID: "tails", Fields: rows, Valid: func() bool { return !same() }, Submit: func() func(ctx context.Context) error {
			next := chosen.GetUntracked()
			return func(ctx context.Context) error {
				if err := s.client.SetTails(ctx, s.AccountID, s.name, was, next); !errors.Is(err, ErrTailsChanged) {
					return err
				}
				return clash
			}
		}, Done: s.forwarded.Refetch, Reload: s.forwarded.Refetch}
	})
	return section, dialog
}
