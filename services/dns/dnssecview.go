package dns

import (
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// dnssecPage is a page of the view: whether DNSSEC is on, and what to give the registrar.
type dnssecPage struct {
	*page
	cx      *core.Scope
	state   *core.Resource[DNSSEC]
	task    *kit.Task
	confirm *kit.Confirm
}

func (p *page) dnssec(cx *core.Scope, back func()) kit.Page {
	d := &dnssecPage{page: p, cx: cx, task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	d.state = kit.NewResource(cx, p.Session, p.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (DNSSEC, error) {
		return p.client.DNSSEC(ctx, p.ZoneID)
	})
	return kit.Page{Title: "DNSSEC", TestID: "dnssec", Back: back, Actions: []core.Node{kit.Refresh(cx, d.state.Loading, d.state.Refetch)},
		Body: core.Group{d.confirm, kit.Async[DNSSEC]{Resource: d.state, Then: func(cx *core.Scope, get func() DNSSEC) core.Node {
			return kit.Scroll(d.status(cx, get), core.Show{When: func() bool { return get().DS != "" }, Then: func(cx *core.Scope) core.Node { return record(cx, get) }})
		}}}}
}

// on reports whether d is on, or meant to be.
func (d DNSSEC) on() bool { return d.Status != DNSSECDisabled && d.Status != DNSSECLeaving }

func (d *dnssecPage) status(cx *core.Scope, get func() DNSSEC) core.Node {
	return ui.FormSection{TestID: "dnssec-status", FooterFunc: func() string {
		switch get().Status {
		case DNSSECPending:
			return locales.DnssecPending(cx)
		case DNSSECLeaving:
			return locales.DnssecLeaving(cx)
		}
		return ""
	}, Children: []core.Node{
		ui.FormRow{Title: locales.Status(cx), Control: core.HStack(core.Style{Gap: 12},
			// A badge aligns itself to its row's start; the box puts it in the row's middle.
			core.View{Children: []core.Node{ui.Badge{TextFunc: func() string { return stateText(cx, get()) }, VariantFunc: func() ui.BadgeVariant { return stateBadge(get()) }, TestID: "dnssec-state"}}},
			ui.Button{Variant: ui.ButtonSecondary, Busy: d.task.Busy, TestID: "dnssec-switch", TextFunc: func() string {
				if get().on() {
					return locales.TurnOff(cx)
				}
				return locales.TurnOn(cx)
			}, OnPress: func() { d.set(!core.Untracked(cx, get).on()) }})},
	}}
}

func stateText(cx *core.Scope, d DNSSEC) string {
	switch d.Status {
	case DNSSECActive:
		return locales.DnssecOn(cx)
	case DNSSECPending:
		return locales.DnssecWaiting(cx)
	case DNSSECLeaving:
		return locales.DnssecEnding(cx)
	case DNSSECDisabled:
		return locales.DnssecOff(cx)
	case DNSSECError:
		return locales.DnssecError(cx)
	}
	return d.Status
}

func stateBadge(d DNSSEC) ui.BadgeVariant {
	switch d.Status {
	case DNSSECActive:
		return ui.BadgeSuccess
	case DNSSECPending, DNSSECLeaving:
		return ui.BadgeWarn
	case DNSSECError:
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

// set turns DNSSEC on at once. Before turning it off it says what has to come first: a DS record that outlives the signatures takes the domain away from everyone who checks them.
func (d *dnssecPage) set(on bool) {
	var now DNSSEC
	work := func(ctx context.Context) (err error) {
		now, err = d.client.SetDNSSEC(ctx, d.ZoneID, on)
		return err
	}
	done := func() {
		kit.Settle(d.cx, d.state, now)
		d.cx.Announce(stateText(d.cx, now))
	}
	if on {
		d.task.Run(work, done)
		return
	}
	d.confirm.Ask(locales.TurnOffTitle(d.cx), locales.TurnOffText(d.cx), locales.TurnOff(d.cx), work, done)
}

// record is the DS record whole, and in the parts that registrars have fields for.
func record(cx *core.Scope, get func() DNSSEC) core.Node {
	// long shows a value over several lines rather than cut.
	long := func(title string, text func() string) core.Node {
		return ui.FormRow{Title: title, DetailFunc: text, DetailStyle: ui.TypeCode, Control: kit.CopyButton(cx, title, text)}
	}
	// coded shows what a number stands for beside it, and copies the number.
	coded := func(title string, number, name func() string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return strings.TrimSpace(number() + " " + name()) }, Control: kit.CopyButton(cx, title, number)}
	}
	return core.Group{
		ui.FormSection{Title: locales.DsRecord(cx), TestID: "ds", Children: []core.Node{
			long(locales.WholeRecord(cx), func() string { return get().DS }),
			kit.Value(cx, locales.KeyTag(cx), func() string { return strconv.Itoa(get().KeyTag) }),
			coded(locales.Algorithm(cx), func() string { return get().Algorithm }, func() string { return get().KeyType }),
			coded(locales.DigestType(cx), func() string { return get().DigestType }, func() string { return get().DigestAlgorithm }),
			long(locales.Digest(cx), func() string { return get().Digest }),
		}},
		ui.FormSection{Title: locales.SigningKey(cx), TestID: "signing-key", Children: []core.Node{
			kit.Value(cx, locales.Flags(cx), func() string { return strconv.Itoa(get().Flags) }),
			long(locales.PublicKey(cx), func() string { return get().PublicKey }),
		}},
	}
}
