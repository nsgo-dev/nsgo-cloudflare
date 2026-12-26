package email

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
)

// statusText is what the badge of the settings says.
func statusText(cx *core.Scope, s Settings) (string, ui.BadgeVariant) {
	switch {
	case !s.Enabled:
		return locales.Off(cx), ui.BadgeNeutral
	case s.Status == StatusReady || s.Status == StatusUnlocked || s.Status == "":
		return locales.On(cx), ui.BadgeSuccess
	case s.Status == StatusUnconfigured:
		return locales.NotSetUp(cx), ui.BadgeWarn
	case s.Misconfigured():
		return locales.Misconfigured(cx), ui.BadgeWarn
	}
	return s.Status, ui.BadgeNeutral
}

// change runs a request that changes the settings, and says done.
func (p *page) change(send func(ctx context.Context, zoneID string) (Settings, error), done string) {
	var now Settings
	p.routing.Run(p.sending(send, &now), func() { p.changed(now, done) })
}

func (p *page) sending(send func(ctx context.Context, zoneID string) (Settings, error), now *Settings) func(ctx context.Context) error {
	return func(ctx context.Context) (err error) {
		*now, err = send(ctx, p.ZoneID)
		return err
	}
}

func (p *page) changed(now Settings, done string) {
	kit.Notify(p.cx, done)
	p.settings.Mutate(now)
	p.settings.Refetch()
	p.rules.Refetch()
	if p.want(wantDNS) {
		p.dns.Refetch()
	}
}

func (p *page) turnOn() { p.change(p.client.Enable, locales.TurnedOn(p.cx)) }

func (p *page) turnOff() {
	var now Settings
	p.confirm.Ask(locales.TurnOffTitle(p.cx), locales.TurnOffText(p.cx, core.Untracked(p.cx, p.domain)), locales.TurnOff(p.cx), p.sending(p.client.Disable, &now), func() { p.changed(now, locales.TurnedOff(p.cx)) })
}

func (p *page) unlock() {
	var now Settings
	p.confirm.AskPlain(locales.UnlockTitle(p.cx), locales.UnlockText(p.cx, core.Untracked(p.cx, p.domain)), locales.UnlockAction(p.cx), p.sending(p.client.Unlock, &now), func() { p.changed(now, locales.RecordsUnlocked(p.cx)) })
}

func (p *page) settingsView(cx *core.Scope) core.Node {
	return kit.Async[Settings]{Resource: p.settings, Then: func(cx *core.Scope, get func() Settings) core.Node {
		return kit.Scroll(p.stateSection(cx, get), kit.Async[DNS]{Resource: p.dns, Style: core.Style{Padding: core.Symmetric(core.Zero, core.Zero)}, Then: func(cx *core.Scope, dns func() DNS) core.Node {
			return core.VStack(core.Style{Gap: 20},
				core.Dynamic(func(cx *core.Scope) core.Node { return p.othersSection(cx, dns().Others) }),
				core.Dynamic(func(cx *core.Scope) core.Node { return p.recordsSection(cx, dns(), get().Enabled) }))
		}})
	}}
}

func (p *page) stateSection(cx *core.Scope, get func() Settings) core.Node {
	control := func(id string, text func() string, variant func() ui.BadgeVariant, end core.Node) core.Node {
		return core.HStack(core.Style{Gap: 12}, badge(id, text, variant), end)
	}
	return ui.FormSection{Children: []core.Node{
		ui.FormRow{Title: locales.Routing(cx), Control: control("status", func() string { t, _ := statusText(cx, get()); return t }, func() ui.BadgeVariant { _, v := statusText(cx, get()); return v },
			ui.Switch{Label: locales.Routing(cx), Checked: func() bool { return get().Enabled }, Disabled: p.routing.Busy, TestID: "routing", OnChange: func(on bool) {
				if on {
					p.turnOn()
				} else {
					p.turnOff()
				}
			}})},
		core.Show{When: func() bool { return get().Enabled }, Then: func(cx *core.Scope) core.Node {
			locked := func() bool { return get().Locked() }
			return ui.FormRow{Title: locales.Lock(cx), Control: control("lock-state", func() string {
				if locked() {
					return locales.Locked(cx)
				}
				return locales.Unlocked(cx)
			}, func() ui.BadgeVariant { return ui.BadgeNeutral },
				ui.Button{Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Busy: p.routing.Busy, TestID: "lock", TextFunc: func() string {
					if locked() {
						return locales.UnlockAction(cx)
					}
					return locales.LockAction(cx)
				}, OnPress: func() {
					if core.Untracked(cx, locked) {
						p.unlock()
					} else {
						p.change(p.client.Enable, locales.RecordsLocked(p.cx))
					}
				}})}
		}},
	}}
}

// othersSection is the MX records that stand in the way.
func (p *page) othersSection(cx *core.Scope, others []Record) core.Node {
	if len(others) == 0 {
		return core.Group{}
	}
	rows := make([]core.Node, len(others))
	for i, r := range others {
		rows[i] = ui.FormRow{Title: r.Content, Detail: recordTitle(cx, r), TestID: "other"}
	}
	return ui.FormSection{Title: locales.Others(cx), Footer: locales.OthersText(cx), Children: rows, TestID: "others"}
}

func (p *page) recordsSection(cx *core.Scope, dns DNS, enabled bool) core.Node {
	var rows []core.Node
	for _, r := range dns.Records {
		rows = append(rows, recordRow(cx, r))
	}
	if enabled && dns.Missing() {
		rows = append(rows, ui.FormRow{Title: locales.AddMissing(cx), Variant: ui.FormRowAccent, Disabled: p.routing.Busy, TestID: "add-missing", OnPress: func() { p.change(p.client.Enable, locales.RecordsAdded(p.cx)) }})
	}
	section := ui.FormSection{Title: locales.Records(cx), Children: rows, TestID: "records"}
	if !dns.Checked {
		section.Footer = locales.Unchecked(cx)
	}
	return section
}

// recordTitle names a record: "MX example.com · priority 10".
func recordTitle(cx *core.Scope, r Record) string {
	title := r.Type + " " + r.Name
	if r.Type == "MX" {
		title += " · " + locales.Priority(cx, kit.Count(cx, float64(r.Priority)))
	}
	return title
}

func recordRow(cx *core.Scope, r Record) core.Node {
	mono := ui.TypeBody.Merge(core.Style{FontFamily: ui.Mono, FontSize: 12, Color: core.ColorTextMuted})
	below := []core.Node{core.Text{Content: r.Content, MaxLines: 2, Style: mono}}
	control := []core.Node{}
	state, variant := "", ui.BadgeNeutral
	switch r.State {
	case StateFound:
		state, variant = locales.Found(cx), ui.BadgeSuccess
	case StateMissing:
		state, variant = locales.Missing(cx), ui.BadgeWarn
	case StateDiffers:
		state, variant = locales.Differs(cx), ui.BadgeWarn
		below = append(below, core.Text{Content: locales.Now(cx, r.Now), Style: mono, TestID: "record-now"})
		if include := r.Includes(); len(include) > 0 {
			advice := locales.Merge(cx, strings.Join(include, " "))
			if strings.Contains(r.Now, "\n") {
				advice = locales.OneSpf(cx)
			}
			below = append(below, core.Text{Content: advice, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorText}), TestID: "record-advice"})
		}
	}
	if state != "" {
		control = append(control, badge("record-state", func() string { return state }, func() ui.BadgeVariant { return variant }))
	}
	control = append(control, kit.CopyButton(cx, recordTitle(cx, r), func() string { return r.Content }))
	return ui.FormRow{Title: recordTitle(cx, r), Below: core.VStack(core.Style{Gap: 4}, below...), Control: core.HStack(core.Style{Gap: 8}, control...), TestID: "record"}
}
