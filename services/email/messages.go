package email

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
)

// asked is what the activity tab chose: messages of a period, and of one status unless that is empty.
type asked struct {
	period Period
	status string
}

// batch is the messages as far as they are loaded, with the query of the first ones and whether there may be more.
type batch struct {
	query MessageQuery
	list  []Message
	more  bool
}

// activity is the mail that came to the zone: how much, and message by message.
type activity struct {
	*kit.Metrics
	p      *page
	volume *core.Resource[Volume]
	status *core.Signal[string]
	first  *core.Resource[batch]
	more   *kit.Task
	open   *core.Signal[bool]
	shown  *core.Signal[Message]
}

func newActivity(p *page) *activity {
	cx := p.cx
	a := &activity{Metrics: kit.NewMetrics(cx), p: p, status: core.NewSignal(cx, ""), more: kit.NewTask(cx), open: core.NewSignal(cx, false), shown: core.NewSignal(cx, Message{})}
	wanted := p.when(wantActivity)
	period := func() (Period, bool) { _, ok := wanted(); return Period(a.Period.Get()), ok }
	a.volume = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Volume, error) {
		return p.client.Volume(ctx, p.ZoneID, at)
	})
	a.first = core.NewResource(cx, func() (asked, bool) { at, ok := period(); return asked{at, a.status.Get()}, ok }, func(ctx context.Context, q asked, _ core.ResourceInfo) (batch, error) {
		now := time.Now()
		times, _, _, _ := q.period.times(now)
		b := batch{query: MessageQuery{Since: times[0], Until: now, Status: q.status}}
		var err error
		b.list, err = p.client.Messages(ctx, p.ZoneID, b.query)
		b.more = len(b.list) >= MessageLimit
		b.list = fresh(nil, b.list)
		return b, err
	})
	metric := func(id string, title func(cx *core.Scope) string, color core.Color, outcomes ...Outcome) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: color,
			Total: kit.TotalOf(a.volume, func(v Volume) (float64, bool) { return v.Sum(outcomes...).Total, true }),
			Body: kit.BodyOf(a.volume, func(v Volume) (kit.Series, bool) {
				sum := v.Sum(outcomes...)
				return kit.Series{Hourly: v.Period == Last24Hours, Times: v.Times, Values: sum.Values}, sum.Total > 0
			})}
	}
	a.All = []kit.Metric{
		metric("passed", func(cx *core.Scope) string { return locales.Passed(cx) }, core.ColorAccent, OutcomeForwarded, OutcomeHandled, OutcomeDelivered),
		metric("dropped", func(cx *core.Scope) string { return locales.Dropped(cx) }, core.ColorTextMuted, OutcomeDropped),
		metric("rejected", func(cx *core.Scope) string { return locales.Rejected(cx) }, core.ColorWarning, OutcomeRejected),
		metric("failed", func(cx *core.Scope) string { return locales.Failed(cx) }, core.ColorDanger, OutcomeDeliveryFailed, OutcomeError),
	}
	return a
}

// fresh are the messages of next that neither had nor next itself has before.
func fresh(had, next []Message) []Message {
	seen := map[string]bool{}
	for _, m := range had {
		seen[m.Key()] = true
	}
	list := []Message{}
	for _, m := range next {
		if !seen[m.Key()] {
			seen[m.Key()] = true
			list = append(list, m)
		}
	}
	return list
}

func (a *activity) loading() bool { return a.volume.Loading() || a.first.Loading() }

func (a *activity) refetch() {
	a.volume.Refetch()
	a.first.Refetch()
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (a *activity) loaded() (now batch, ok bool) {
	a.p.cx.Untrack(func() {
		now, ok = a.first.Get()
		ok = ok && !a.first.Loading()
	})
	return now, ok
}

func (a *activity) loadMore() {
	last, ok := a.loaded()
	if !ok || !last.more {
		return
	}
	q := last.query.Older(last.list)
	var next []Message
	a.more.Run(func(ctx context.Context) (err error) {
		next, err = a.p.client.Messages(ctx, a.p.ZoneID, q)
		return err
	}, func() {
		// Another choice or a refresh may have started the list over, and these follow what it no longer holds.
		if now, ok := a.loaded(); ok && now.query == last.query && len(now.list) == len(last.list) {
			a.first.Mutate(batch{query: last.query, list: slices.Concat(last.list, fresh(last.list, next)), more: len(next) >= q.Limit})
		}
	})
}

// outcomeText is what became of a message, in Cloudflare's own word where this package has none.
func outcomeText(cx *core.Scope, status string) string {
	switch OutcomeOf(status) {
	case OutcomeForwarded:
		return locales.Forwarded(cx)
	case OutcomeHandled:
		return locales.Handled(cx)
	case OutcomeDelivered:
		return locales.Delivered(cx)
	case OutcomeDropped:
		return locales.Dropped(cx)
	case OutcomeRejected:
		return locales.Rejected(cx)
	case OutcomeDeliveryFailed:
		return locales.DeliveryFailed(cx)
	case OutcomeError:
		return locales.Error(cx)
	}
	if status == "" {
		return locales.Unknown(cx)
	}
	return status
}

func outcomeVariant(status string) ui.BadgeVariant {
	switch OutcomeOf(status) {
	case OutcomeForwarded, OutcomeHandled, OutcomeDelivered:
		return ui.BadgeSuccess
	case OutcomeRejected:
		return ui.BadgeWarn
	case OutcomeDeliveryFailed, OutcomeError:
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

func (a *activity) view(cx *core.Scope) core.Node {
	kit.Steady(cx, func() bool { b, _ := a.first.Get(); return len(b.list) > MessageLimit })
	// others are the counts that no number above the chart has.
	others := func() string {
		v, _ := a.volume.Get()
		var parts []string
		for _, c := range v.Counts {
			if OutcomeOf(c.Status) == OutcomeOther {
				parts = append(parts, outcomeText(cx, c.Status)+" "+kit.Count(cx, c.Total))
			}
		}
		return strings.Join(parts, " · ")
	}
	return kit.Scroll(
		core.VStack(core.Style{Gap: 8}, a.Metrics, core.Show{When: func() bool { return others() != "" }, Then: func(*core.Scope) core.Node { return caption("others-count", others) }}),
		core.VStack(core.Style{Gap: 6},
			core.HStack(core.Style{Gap: 12, Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween},
				core.Text{Content: locales.Recent(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
				ui.Select[string]{OptionsFunc: func() []ui.Option[string] { return a.statuses(cx) }, Value: a.status.Get, OnChange: a.status.Set, Label: locales.Outcome(cx), Style: core.Style{Width: core.Pt(160)}, TestID: "outcome"}),
			kit.Async[batch]{Resource: a.first, IsEmpty: func(b batch) bool { return len(b.list) == 0 }, Style: core.Style{Padding: core.Symmetric(core.Zero, core.Zero)},
				Empty: kit.Blank{Icon: lucide.Inbox, Title: locales.NoMessages(cx), TestID: "no-messages"},
				Then: func(cx *core.Scope, get func() batch) core.Node {
					return core.VStack(core.Style{Gap: 12},
						ui.FormSection{TestID: "messages", Children: []core.Node{core.Each(func() []Message { return get().list }, Message.Key, func(cx *core.Scope, item func() Message, _ func() int) core.Node {
							return a.row(cx, core.Untracked(cx, item))
						})}},
						core.Show{When: func() bool { return get().more }, Then: func(cx *core.Scope) core.Node {
							return core.HStack(core.Style{JustifyContent: core.JustifyCenter}, ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: a.more.Busy, OnPress: a.loadMore, TestID: "load-more"})
						}})
				}}),
	)
}

// statuses are the choices of the filter: what the period's counts have, and the one chosen.
func (a *activity) statuses(cx *core.Scope) []ui.Option[string] {
	list := []ui.Option[string]{{Value: "", Label: locales.AllOutcomes(cx)}}
	v, _ := a.volume.Get()
	now := a.status.Get()
	seen := now == ""
	for _, c := range v.Counts {
		if c.Status != "" {
			list = append(list, ui.Option[string]{Value: c.Status, Label: outcomeText(cx, c.Status)})
			seen = seen || c.Status == now
		}
	}
	if !seen {
		list = append(list, ui.Option[string]{Value: now, Label: outcomeText(cx, now)})
	}
	return list
}

// sender names who wrote m: a bounce has no address.
func sender(cx *core.Scope, m Message) string {
	if m.From == "" || m.From == "<>" {
		return locales.NoSender(cx)
	}
	return m.From
}

func (a *activity) row(cx *core.Scope, m Message) core.Node {
	outcome := func() string { return outcomeText(cx, m.Status) }
	when := func() string { return kit.Ago(cx, m.Time) }
	r := ui.FormRow{Title: sender(cx, m), TitleMaxLines: 1, Detail: locales.ToAddress(cx, m.To), TestID: "message",
		Control: core.VStack(core.Style{Gap: 3, AlignItems: core.AlignEnd}, badge("message-outcome", outcome, func() ui.BadgeVariant { return outcomeVariant(m.Status) }), caption("", when)),
		OnPress: func() {
			a.shown.Set(m)
			a.open.Set(true)
		}}
	reason := func() string { return m.Reason }
	if m.Reason != "" {
		r.Below = core.Text{Content: m.Reason, MaxLines: 2, Style: ui.TypeCaption, TestID: "message-reason"}
	}
	return kit.Row(r, outcome, when, reason)
}

// ruleName is the rule a message met, by the address it is for. The analytics write its ID as a UUID, which may have dashes where the rules have none.
func (a *activity) ruleName(cx *core.Scope, id string) string {
	all, _ := a.p.rules.Get()
	same := func(r Rule) bool {
		return r.ID != "" && strings.EqualFold(strings.ReplaceAll(id, "-", ""), strings.ReplaceAll(r.ID, "-", ""))
	}
	if same(all.CatchAll) {
		return locales.CatchAll(cx)
	}
	for _, r := range all.List {
		if same(r) {
			return matchText(cx, r, false)
		}
	}
	return id
}

// info shows the whole of a message.
func (a *activity) info(cx *core.Scope) core.Node {
	m := a.shown.Get()
	var rows, checks []core.Node
	add := func(list *[]core.Node, title, value string) {
		if value != "" {
			*list = append(*list, ui.FormRow{Title: title, Value: func() string { return value }})
		}
	}
	rows = append(rows, ui.FormRow{Title: locales.Outcome(cx), Control: badge("", func() string { return outcomeText(cx, m.Status) }, func() ui.BadgeVariant { return outcomeVariant(m.Status) })})
	if m.Reason != "" {
		rows = append(rows, ui.FormRow{Title: locales.Reason(cx), Detail: m.Reason})
	}
	rows = append(rows, kit.Value(cx, locales.From(cx), func() string { return sender(cx, m) }), kit.Value(cx, locales.To(cx), func() string { return m.To }))
	add(&rows, locales.Time(cx), kit.Time(cx, m.Time))
	add(&rows, locales.Action(cx), actionWord(cx, m.Action))
	if m.RuleID != "" {
		rows = append(rows, ui.FormRow{Title: locales.Rule(cx), Value: func() string { return a.ruleName(cx, m.RuleID) }})
	}
	if m.ID != "" {
		rows = append(rows, kit.Value(cx, "Message-ID", func() string { return m.ID }))
	}
	add(&checks, "SPF", checkText(cx, m.SPF))
	add(&checks, "DKIM", checkText(cx, m.DKIM))
	add(&checks, "DMARC", checkText(cx, m.DMARC))
	if m.Spam {
		add(&checks, locales.Spam(cx), locales.Yes(cx))
	}
	title := strings.TrimSpace(m.Subject)
	if title == "" {
		title = locales.NoSubject(cx)
	}
	children := []core.Node{ui.FormSection{Children: rows}}
	if len(checks) > 0 {
		children = append(children, ui.FormSection{Title: locales.Checks(cx), Children: checks})
	}
	return kit.Info{Open: a.open, Title: title, TestID: "message-info", Children: tall(children...)}
}

// checkText is what a check found, in Cloudflare's own word where this package has none.
func checkText(cx *core.Scope, result string) string {
	switch result {
	case "pass":
		return locales.CheckPass(cx)
	case "fail":
		return locales.CheckFail(cx)
	case "none":
		return locales.CheckNone(cx)
	}
	return result
}

// actionWord is what a rule did with a message, in Cloudflare's own word where it is none of a rule's.
func actionWord(cx *core.Scope, action string) string {
	switch action {
	case Forward:
		return locales.ActionForward(cx)
	case Worker:
		return locales.ActionWorker(cx)
	case Drop:
		return locales.Drop(cx)
	}
	return action
}
