package firewall

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// allowed is what the plan lets rate limiting rules have, and all there is while that is not known: Cloudflare then refuses what it does not take.
func (p *page) allowed() Allowance {
	if a, ok := p.allowance.Get(); ok {
		return a
	}
	return AllowanceOf("")
}

// full reports whether the zone has all the rate limiting rules its plan allows.
func (p *page) full() bool {
	set, _ := p.limits.rules.Get()
	most := p.allowed().Rules
	return most > 0 && len(set.Rules) >= most
}

// limitsView is the rate limiting rules, under what the plan allows once they are that many.
func (p *page) limitsView(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		core.Show{When: p.full, Then: func(cx *core.Scope) core.Node {
			return kit.Bar(core.Text{ContentFunc: func() string { return locales.Full(cx, p.allowed().Rules) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "limits-full"})
		}},
		p.limits.view(cx))
}

// limitText is when a rate limiting rule acts: "300 requests in 1 minute".
func limitText(cx *core.Scope, r Rule) string {
	switch {
	case r.Limit == nil:
		return ""
	case r.Limit.Score > 0:
		return locales.ScoreText(cx, r.Limit.Score, duration(cx, r.Limit.Period))
	}
	return locales.LimitText(cx, r.Limit.Requests, duration(cx, r.Limit.Period))
}

// newLimit is what the form of a new rate limiting rule starts with, which every plan allows.
func newLimit() Rule {
	return Rule{Action: Block, Enabled: true, Limit: &RateLimit{Period: 10 * time.Second, Timeout: 10 * time.Second, Characteristics: []string{ColoID, IP}}}
}

// byOther is the choice of characteristics written out.
const byOther = "other"

// limitPart is the fields of a rate limiting rule's form that say when the rule acts.
type limitPart struct {
	f   *rulePage
	old RateLimit
	// kept are the rule's characteristics without ColoID, which every rule has and the form therefore leaves out.
	kept []string
	// most is the number of requests, or the score of a rule that adds those up, whose header is header.
	most, header    *core.Signal[string]
	period, timeout *core.Signal[time.Duration]
	// by is IP, Visitor or byOther, and others the characteristics then, one per line.
	by, others *core.Signal[string]
	counts     *core.Signal[bool]
	counting   *core.Signal[string]
	originOnly *core.Signal[bool]
}

func newLimitPart(f *rulePage, cx *core.Scope) *limitPart {
	old := *f.old.Limit
	most := ""
	if n := max(old.Requests, old.Score); n > 0 {
		most = strconv.Itoa(n)
	}
	keys := slices.DeleteFunc(slices.Clone(old.Characteristics), func(key string) bool { return key == ColoID })
	by := byOther
	if len(keys) == 1 && (keys[0] == IP || keys[0] == Visitor) {
		by = keys[0]
	}
	return &limitPart{f: f, old: old, kept: keys, most: core.NewSignal(cx, most), header: core.NewSignal(cx, old.ScoreHeader), period: core.NewSignal(cx, old.Period), timeout: core.NewSignal(cx, old.Timeout),
		by: core.NewSignal(cx, by), others: core.NewSignal(cx, strings.Join(keys, "\n")), counts: core.NewSignal(cx, old.Counting != ""), counting: core.NewSignal(cx, old.Counting), originOnly: core.NewSignal(cx, old.OriginOnly)}
}

// keys are the characteristics as the form has them.
func (l *limitPart) keys() []string {
	keys := []string{ColoID}
	if by := l.by.Get(); by != byOther {
		return append(keys, by)
	}
	// One that is an expression can run over lines, which must not become several for being looked at.
	if l.others.Get() == strings.Join(l.kept, "\n") {
		return append(keys, l.kept...)
	}
	for line := range strings.Lines(l.others.Get()) {
		if key := strings.TrimSpace(line); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// lasts reports whether the rule can go on acting for a time of the user's choice. A challenge does so on the largest plan alone.
func (l *limitPart) lasts() bool { return l.f.action.Get() == Block || l.f.allowed().Throttle }

// timeouts are the times the rule can act for, given its period.
func (l *limitPart) timeouts() []time.Duration {
	if !l.lasts() {
		return []time.Duration{0}
	}
	a := l.f.allowed()
	list := slices.DeleteFunc(slices.Clone(a.Timeouts), func(d time.Duration) bool { return d < l.period.Get() })
	if a.Throttle {
		list = append([]time.Duration{0}, list...)
	}
	return list
}

// acts is how long the rule acts: the time picked, or the shortest there is when the period or the action no longer goes with that one. What the rule had stays until one of the two changes, whatever the plan is said to allow.
func (l *limitPart) acts() time.Duration {
	picked := l.timeout.Get()
	if picked == l.old.Timeout && l.period.Get() == l.old.Period && l.f.action.Get() == l.f.old.Action {
		return picked
	}
	if list := l.timeouts(); !slices.Contains(list, picked) && len(list) > 0 {
		return slices.Min(slices.DeleteFunc(list, func(d time.Duration) bool { return d == 0 && len(list) > 1 }))
	}
	return picked
}

// value is the limit as the form has it now.
func (l *limitPart) value() RateLimit {
	v := l.old
	n, _ := input.Number(l.most.Get())
	if l.old.Score > 0 {
		v.Score, v.ScoreHeader = n, typed(l.header.Get(), l.old.ScoreHeader)
	} else {
		v.Requests = n
	}
	v.Period, v.Timeout, v.OriginOnly = l.period.Get(), l.acts(), l.originOnly.Get()
	if keys := l.keys(); !sameKeys(keys, l.old.Characteristics) {
		v.Characteristics = keys
	}
	v.Counting = ""
	if l.counts.Get() {
		v.Counting = typed(l.counting.Get(), l.old.Counting)
	}
	return v
}

func (l *limitPart) counted() bool {
	n, ok := input.Number(l.most.Get())
	return ok && n > 0
}

func (l *limitPart) valid() bool {
	return l.counted() && len(l.keys()) > 1 && (l.old.Score == 0 || strings.TrimSpace(l.header.Get()) != "") && (!l.counts.Get() || strings.TrimSpace(l.counting.Get()) != "")
}

// sameKeys reports whether a and b tell visitors apart by the same, in whatever order.
func sameKeys(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func sameLimit(a, b RateLimit) bool {
	return a.Requests == b.Requests && a.Score == b.Score && a.ScoreHeader == b.ScoreHeader && a.Period == b.Period && a.Timeout == b.Timeout && a.Counting == b.Counting && a.OriginOnly == b.OriginOnly && sameKeys(a.Characteristics, b.Characteristics)
}

// mergeLimit is merge for the limit of now.
func mergeLimit(now *Rule, old, next RateLimit) bool {
	if now.Limit == nil {
		return false
	}
	l := *now.Limit
	if !sameKeys(next.Characteristics, old.Characteristics) && !sameKeys(next.Characteristics, l.Characteristics) {
		if !sameKeys(l.Characteristics, old.Characteristics) {
			return false
		}
		l.Characteristics = next.Characteristics
	}
	ok := set(&l.Requests, old.Requests, next.Requests) && set(&l.Score, old.Score, next.Score) && set(&l.ScoreHeader, old.ScoreHeader, next.ScoreHeader) && set(&l.Period, old.Period, next.Period) &&
		set(&l.Timeout, old.Timeout, next.Timeout) && set(&l.Counting, old.Counting, next.Counting) && set(&l.OriginOnly, old.OriginOnly, next.OriginOnly)
	now.Limit = &l
	return ok
}

// fields are what the rule's expression can ask about.
func (l *limitPart) fields() []string {
	if list := l.f.allowed().Fields; list != nil {
		return list
	}
	return fields
}

// choices are times to pick from, with the one that is picked though it is none of them.
func choices(cx *core.Scope, times []time.Duration, picked time.Duration) []ui.Option[time.Duration] {
	if !slices.Contains(times, picked) {
		times = append(slices.Clone(times), picked)
		slices.Sort(times)
	}
	options := make([]ui.Option[time.Duration], len(times))
	for i, d := range times {
		label := duration(cx, d)
		if d == 0 {
			label = locales.Throttle(cx)
		}
		options[i] = ui.Option[time.Duration]{Value: d, Label: label}
	}
	return options
}

// count is the fields of what counts, up to how many, and whom it is counted for.
func (l *limitPart) count(cx *core.Scope) core.Node {
	half := func(n core.Node) core.Node {
		return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{n}}
	}
	full := core.Style{Width: core.Pct(100)}
	most := locales.Requests(cx)
	if l.old.Score > 0 {
		most = locales.Score(cx)
	}
	limit := []core.Node{core.HStack(core.Style{Gap: 12, MaxWidth: core.Pt(420), AlignItems: core.AlignStart},
		half(kit.Field{Label: most, Rule: locales.BadCount(cx), Invalid: func() bool { return l.most.Get() != "" && !l.counted() },
			Control: ui.Input{Label: most, Value: l.most.Get, OnChange: l.most.Set, KeyboardType: core.KeyboardNumber, Placeholder: "100", TestID: "limit-most"}}),
		half(kit.Field{Label: locales.Period(cx), Control: ui.Select[time.Duration]{OptionsFunc: func() []ui.Option[time.Duration] {
			return choices(cx, l.f.allowed().Periods, l.period.Get())
		}, Value: l.period.Get, OnChange: l.period.Set, Label: locales.Period(cx), Style: full, TestID: "limit-period"}}))}
	if l.old.Score > 0 {
		limit = append(limit, kit.TextField(locales.ScoreHeader(cx), l.header, ui.Input{TestID: "limit-header"}))
	}
	by := func() []ui.Option[string] {
		a, now := l.f.allowed(), l.by.Get()
		options := []ui.Option[string]{{Value: IP, Label: locales.Ip(cx)}}
		if a.Visitors || now == Visitor {
			options = append(options, ui.Option[string]{Value: Visitor, Label: locales.IpVisitor(cx)})
		}
		if a.Anything || now == byOther {
			options = append(options, ui.Option[string]{Value: byOther, Label: locales.OtherKeys(cx)})
		}
		return options
	}
	return core.VStack(core.Style{Gap: 20},
		core.VStack(core.Style{Gap: 20}, limit...),
		kit.Field{Label: locales.Counts(cx), Control: ui.Select[string]{OptionsFunc: by, Value: l.by.Get, OnChange: l.by.Set, Label: locales.Counts(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "limit-by"}},
		core.Show{When: func() bool { return l.by.Get() == byOther }, Then: func(cx *core.Scope) core.Node {
			return kit.TextField(locales.Keys(cx), l.others, ui.Input{Multiline: true, Placeholder: `http.request.headers["x-api-key"]`, Style: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "limit-keys"})
		}},
		// What was ticked before the plan was known stays in sight: it would be sent, or keep the rule from being saved, all the same.
		core.Show{When: func() bool {
			return l.f.allowed().Counting || l.old.Counting != "" || l.old.OriginOnly || l.counts.Get() || l.originOnly.Get()
		}, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 12},
				ui.Checkbox{Text: locales.OriginOnly(cx), Checked: l.originOnly.Get, OnChange: l.originOnly.Set, TestID: "limit-origin"},
				ui.Checkbox{Text: locales.CountOther(cx), Checked: l.counts.Get, OnChange: l.counts.Set, TestID: "limit-counts"},
				core.Show{When: l.counts.Get, Then: func(cx *core.Scope) core.Node {
					return kit.Field{Label: locales.Counting(cx), Control: expressionEditor(cx, l.counting, locales.Counting(cx), `http.request.uri.path eq "/login" and http.response.code eq 401`, "limit-counting", func() []string { return append(slices.Clone(l.fields()), answered...) })}
				}})
		}})
}

// duration is the field of how long the rule acts.
func (l *limitPart) duration(cx *core.Scope) core.Node {
	return kit.Field{Label: locales.Timeout(cx), Control: ui.Select[time.Duration]{OptionsFunc: func() []ui.Option[time.Duration] { return choices(cx, l.timeouts(), l.acts()) },
		Value: l.acts, OnChange: l.timeout.Set, Label: locales.Timeout(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "limit-timeout"}}
}
