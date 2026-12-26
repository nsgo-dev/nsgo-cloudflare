package aigateway

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// settingsPage is the settings of a gateway, old, saved together.
type settingsPage struct {
	*overview
	*basics
	cx  *core.Scope
	old Gateway
	// elsewhere says that the gateway's logs are in Workers Logs, which LogLimit does nothing about.
	elsewhere        bool
	attempts         *core.Signal[int]
	delay            *core.Signal[string]
	backoff          *core.Signal[Backoff]
	keep             *core.Signal[string]
	oldest           *core.Signal[bool]
	prompts, answers *core.Signal[Guards]
	saving           *kit.Task
	confirm          *kit.Confirm
	// gone is set once the page is.
	gone bool
}

func newSettingsPage(cx *core.Scope, o *overview, g Gateway, elsewhere bool) *settingsPage {
	h := g.Handling
	if h.RetryAttempts == 0 {
		// What turning them on begins with.
		h.RetryDelay, h.RetryBackoff = time.Second, Exponential
	}
	s := &settingsPage{overview: o, basics: newBasics(cx, g.Settings), cx: cx, old: g, elsewhere: elsewhere, attempts: core.NewSignal(cx, h.RetryAttempts), delay: core.NewSignal(cx, secondsText(h.RetryDelay)), backoff: core.NewSignal(cx, h.RetryBackoff),
		keep: core.NewSignal(cx, ""), oldest: core.NewSignal(cx, h.DeleteOldest), prompts: core.NewSignal(cx, h.Guardrails.Prompts), answers: core.NewSignal(cx, h.Guardrails.Answers), saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	if h.LogLimit > 0 {
		s.keep.Set(strconv.Itoa(h.LogLimit))
	}
	cx.Cleanup(func() { s.gone = true })
	return s
}

func secondsText(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }

// delayOf reads the field of the wait between retries.
func delayOf(text string) (time.Duration, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(input.Narrow(text)), 64)
	d := time.Duration(n*1000+.5) * time.Millisecond
	return d, err == nil && n >= 0 && n <= MaxRetryDelay.Seconds()
}

// keepOf reads the field of how many logs to keep: 0 for an empty one.
func keepOf(text string) (int, bool) {
	n, ok := limitOf(text)
	return n, ok && (n == 0 || n >= MinLogLimit && n <= MaxLogLimit)
}

func (s *settingsPage) badDelay() bool {
	_, ok := delayOf(s.delay.Get())
	return s.attempts.Get() > 0 && !ok
}

func (s *settingsPage) badKeep() bool {
	n, ok := keepOf(s.keep.Get())
	// One the gateway has already stays.
	return !ok && (n == 0 || n != s.old.LogLimit)
}

// next is the gateway the fields describe.
func (s *settingsPage) next() Gateway {
	g := s.old
	g.Settings = s.settings()
	if n := s.attempts.Get(); n > 0 {
		g.RetryAttempts, g.RetryBackoff = n, s.backoff.Get()
		g.RetryDelay, _ = delayOf(s.delay.Get())
	} else {
		g.RetryAttempts = 0
	}
	g.LogLimit, _ = keepOf(s.keep.Get())
	g.DeleteOldest, g.Guardrails = s.oldest.Get(), Guardrails{s.prompts.Get(), s.answers.Get()}
	return g
}

func (s *settingsPage) changed() bool {
	next := s.next()
	return next.Settings.known() != s.old.Settings.known() || next.Handling.known() != s.old.Handling.known() || s.badKeep() || s.badDelay() || !s.basics.valid()
}

func (s *settingsPage) valid() bool {
	return s.basics.valid() && !s.badDelay() && !s.badKeep() && s.changed()
}

// known is s without what no limit makes meaningless.
func (s Settings) known() Settings {
	if s.RateLimit <= 0 || s.RateInterval <= 0 {
		s.RateLimit, s.RateInterval, s.RateSliding = 0, 0, false
	}
	return s
}

// known is h without what no retries make meaningless.
func (h Handling) known() Handling {
	r := h.retries()
	h.RetryAttempts, h.RetryDelay, h.RetryBackoff = r.RetryAttempts, r.RetryDelay, r.RetryBackoff
	return h
}

// merge puts into now what the page changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Gateway, old, next Gateway) bool {
	limit := func(g *Gateway) Settings {
		s := g.Settings.known()
		return Settings{RateLimit: s.RateLimit, RateInterval: s.RateInterval, RateSliding: s.RateSliding}
	}
	nowLimit, nowRetries := limit(now), now.retries()
	ok := put(&now.CacheTTL, old.CacheTTL, next.CacheTTL) && put(&now.CollectLogs, old.CollectLogs, next.CollectLogs) && put(&now.Authentication, old.Authentication, next.Authentication) && put(&nowLimit, limit(&old), limit(&next)) &&
		put(&nowRetries, old.retries(), next.retries()) && put(&now.LogLimit, old.LogLimit, next.LogLimit) && put(&now.DeleteOldest, old.DeleteOldest, next.DeleteOldest)
	for i := range hazards {
		ok = ok && put(&now.Guardrails.Prompts[i], old.Guardrails.Prompts[i], next.Guardrails.Prompts[i]) && put(&now.Guardrails.Answers[i], old.Guardrails.Answers[i], next.Guardrails.Answers[i])
	}
	now.RateLimit, now.RateInterval, now.RateSliding = nowLimit.RateLimit, nowLimit.RateInterval, nowLimit.RateSliding
	now.RetryAttempts, now.RetryDelay, now.RetryBackoff = nowRetries.RetryAttempts, nowRetries.RetryDelay, nowRetries.RetryBackoff
	return ok
}

func put[T comparable](now *T, old, next T) bool {
	switch {
	case next == old || next == *now:
		return true
	case *now != old:
		return false
	}
	*now = next
	return true
}

func (s *settingsPage) save() {
	if !core.Untracked(s.cx, s.valid) {
		return
	}
	next, clash := core.Untracked(s.cx, s.next), locales.ChangedElsewhere(s.cx)
	var saved Gateway
	s.saving.RunQuiet(func(ctx context.Context) (err error) {
		saved, err = s.client.change(ctx, s.old.ID, func(now *Gateway) error {
			if !merge(now, s.old, next) {
				return errors.New(clash)
			}
			return nil
		})
		return err
	}, func() {
		kit.Notify(s.overview.cx, locales.Saved(s.overview.cx))
		s.show(saved)
		s.nav.Remove(func(r route) bool { return r.settings })
	})
}

// show puts g in the place of what the list has of it.
func (o *overview) show(g Gateway) {
	list := core.Untracked(o.cx, func() []Gateway { l, _ := o.gateways.Get(); return slices.Clone(l) })
	i := slices.IndexFunc(list, func(now Gateway) bool { return now.ID == g.ID })
	if i < 0 {
		o.gateways.Refetch()
		return
	}
	list[i] = g
	kit.Settle(o.cx, o.gateways, list)
}

func (s *settingsPage) leave() {
	if !core.Untracked(s.cx, s.changed) {
		s.nav.Pop(1)
		return
	}
	s.confirm.Ask(locales.DiscardTitle(s.cx), "", locales.Discard(s.cx), func(context.Context) error { return nil }, func() {
		// A save that was under way may have closed the page while the question stood.
		if s.gone {
			return
		}
		unsure := s.saving.Unsure()
		s.nav.Pop(1)
		if unsure {
			s.gateways.Refetch()
		}
	})
}

func (s *settingsPage) page(cx *core.Scope) base.NavPage {
	group := func(title string, fields ...core.Node) core.Node {
		return core.VStack(core.Style{Gap: 14}, append([]core.Node{core.Text{Content: title, Style: ui.TypeTitle, Role: core.RoleHeader}}, fields...)...)
	}
	requests := []core.Node{s.cacheField(cx), s.rateField(cx)}
	// Cloudflare turns it on for every new gateway and never off, so only an old gateway without it has the choice.
	if !s.old.Authentication {
		requests = append(requests, toggle(locales.RequireToken(cx), "gateway-auth", s.auth))
	}
	logs := []core.Node{toggle(locales.CollectLogs(cx), "gateway-logs", s.collect)}
	if !s.elsewhere {
		logs = append(logs,
			kit.Field{Label: locales.LogLimit(cx), Invalid: s.badKeep, Rule: locales.LogLimitRule(cx, MinLogLimit, MaxLogLimit), Control: ui.Input{Label: locales.LogLimit(cx), Placeholder: locales.PlanLimit(cx), Value: s.keep.Get, OnChange: s.keep.Set, KeyboardType: core.KeyboardNumber, Invalid: s.badKeep, TestID: "log-limit"}},
			kit.Field{Label: locales.WhenFull(cx), Control: ui.Select[bool]{Label: locales.WhenFull(cx), Value: s.oldest.Get, OnChange: s.oldest.Set, Style: full, TestID: "when-full",
				Options: []ui.Option[bool]{{Label: locales.StopKeeping(cx)}, {Value: true, Label: locales.DeleteOldest(cx)}}}})
	}
	return kit.Page{Title: locales.Settings(cx), Back: s.leave, Unsaved: s.changed, TestID: "settings-page",
		Actions: []core.Node{ui.Button{Text: kit.SaveLabel(cx), Busy: s.saving.Busy, Disabled: func() bool { return !s.valid() }, OnPress: s.save, TestID: "settings-save"}},
		Body: core.Group{core.VStack(ui.FillRest,
			// Not among the fields, which are too many for the page: it stands under the button that failed.
			core.Show{When: func() bool { return s.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return kit.Explain(cx, s.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger, FlexShrink: core.NoShrink, Padding: core.Symmetric(8, kit.Gutter)}), TestID: "settings-error"}
			}},
			kit.Scroll(
				group(locales.Requests(cx), requests...),
				group(locales.Retries(cx), s.retryFields(cx)...),
				group(locales.Logs(cx), logs...),
				s.guardrails(cx), s.fixed(cx),
			)), s.confirm},
	}.Screen(cx)
}

func (s *settingsPage) retryFields(cx *core.Scope) []core.Node {
	attempts := []ui.Option[int]{{Label: locales.Off(cx)}}
	for n := 1; n <= max(MaxRetries, s.old.RetryAttempts); n++ {
		attempts = append(attempts, ui.Option[int]{Value: n, Label: kit.Count(cx, float64(n))})
	}
	backoffs := []ui.Option[Backoff]{{Value: Constant, Label: locales.BackoffConstant(cx)}, {Value: Linear, Label: locales.BackoffLinear(cx)}, {Value: Exponential, Label: locales.BackoffExponential(cx)}}
	if b := s.backoff.GetUntracked(); !slices.ContainsFunc(backoffs, func(o ui.Option[Backoff]) bool { return o.Value == b }) {
		backoffs = append(backoffs, ui.Option[Backoff]{Value: b, Label: cmp.Or(string(b), "—")})
	}
	return []core.Node{
		kit.Field{Label: locales.Attempts(cx), Control: ui.Select[int]{Label: locales.Attempts(cx), Value: s.attempts.Get, OnChange: s.attempts.Set, Options: attempts, Style: full, TestID: "retry-attempts"}},
		core.Show{When: func() bool { return s.attempts.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
				core.VStack(half, kit.Field{Label: locales.Delay(cx), Invalid: s.badDelay, Rule: locales.DelayRule(cx, int(MaxRetryDelay.Seconds())), Control: ui.Input{Label: locales.Delay(cx), Value: s.delay.Get, OnChange: s.delay.Set, KeyboardType: core.KeyboardDecimal, Invalid: s.badDelay, TestID: "retry-delay"}}),
				core.VStack(half, kit.Field{Label: locales.Backoff(cx), Control: ui.Select[Backoff]{Label: locales.Backoff(cx), Value: s.backoff.Get, OnChange: s.backoff.Set, Options: backoffs, Style: full, TestID: "retry-backoff"}}))
		}},
	}
}

// guardWidth is that of the two columns of choices, which fit beside a hazard's name on a phone.
const guardWidth core.Points = 100

// mixed stands for actions that are not all the same.
const mixed Action = "mixed"

// guardrails has a row for each hazard, with what to do about it in prompts and in answers, under one that sets them all.
func (s *settingsPage) guardrails(cx *core.Scope) core.Node {
	choice := func(label, id string, value func() Action, set func(Action)) core.Node {
		return ui.Select[Action]{Label: label, Value: value, OnChange: set, TestID: id, Style: core.Style{Width: core.Pt(guardWidth), FlexShrink: core.NoShrink}, OptionsFunc: func() []ui.Option[Action] {
			options := []ui.Option[Action]{{Label: locales.Ignore(cx)}, {Value: Flag, Label: locales.Flag(cx)}, {Value: Block, Label: locales.Block(cx)}}
			switch now := value(); now {
			case Ignore, Flag, Block:
			case mixed:
				options = append(options, ui.Option[Action]{Value: mixed, Label: locales.Mixed(cx), Disabled: func() bool { return true }})
			default:
				options = append(options, ui.Option[Action]{Value: now, Label: string(now)})
			}
			return options
		}}
	}
	column := func(text string) core.Node {
		return core.Text{Content: text, Style: ui.TypeCaption.Merge(core.Style{Width: core.Pt(guardWidth), FlexShrink: core.NoShrink, Color: core.ColorTextMuted, FontWeight: ui.Medium})}
	}
	pair := core.Style{Gap: 6}
	sides := []struct {
		name, id string
		guards   *core.Signal[Guards]
	}{{locales.Prompts(cx), "prompts", s.prompts}, {locales.Answers(cx), "answers", s.answers}}
	var all, heads []core.Node
	for _, side := range sides {
		heads = append(heads, column(side.name))
		all = append(all, choice(locales.InWhat(cx, locales.AllHazards(cx), side.name), "guard-all-"+side.id, func() Action {
			g := side.guards.Get()
			for _, a := range g[ViolentCrimes:] {
				if a != g[ViolentCrimes] {
					return mixed
				}
			}
			return g[ViolentCrimes]
		}, func(a Action) {
			side.guards.Update(func(g Guards) Guards {
				for i := ViolentCrimes; i < hazards; i++ {
					g[i] = a
				}
				return g
			})
		}))
	}
	rows := []core.Node{ui.FormRow{Title: locales.AllHazards(cx), Control: core.HStack(pair, all...)}}
	for i := range hazards {
		name := hazardText(cx, i)
		var cells []core.Node
		for _, side := range sides {
			// Nothing looks for it in an answer, whatever the API takes.
			if i == PromptInjection && side.guards == s.answers && s.old.Guardrails.Answers[i] == Ignore {
				cells = append(cells, core.View{Style: core.Style{Width: core.Pt(guardWidth)}})
				continue
			}
			cells = append(cells, choice(locales.InWhat(cx, name, side.name), "guard-"+i.Code()+"-"+side.id, func() Action { return side.guards.Get()[i] }, func(a Action) {
				side.guards.Update(func(g Guards) Guards { g[i] = a; return g })
			}))
		}
		rows = append(rows, ui.FormRow{Title: name, Control: core.HStack(pair, cells...)})
	}
	return core.VStack(core.Style{Gap: 6},
		core.HStack(core.Style{Gap: 6, Padding: core.Edges{Right: kit.Gutter}}, core.Text{Content: locales.Guardrails(cx), Style: ui.TypeTitle, Role: core.RoleHeader}, core.Spacer(), core.HStack(pair, heads...)),
		ui.FormSection{Footer: locales.GuardrailsCost(cx), Children: rows, TestID: "guardrails"})
}

func hazardText(cx *core.Scope, h Hazard) string {
	switch h {
	case PromptInjection:
		return locales.HazardInjection(cx)
	case ViolentCrimes:
		return locales.HazardViolent(cx)
	case NonViolentCrimes:
		return locales.HazardNonviolent(cx)
	case SexCrimes:
		return locales.HazardSexCrimes(cx)
	case ChildExploitation:
		return locales.HazardChild(cx)
	case Defamation:
		return locales.HazardDefamation(cx)
	case SpecializedAdvice:
		return locales.HazardAdvice(cx)
	case Privacy:
		return locales.HazardPrivacy(cx)
	case IntellectualProperty:
		return locales.HazardProperty(cx)
	case IndiscriminateWeapons:
		return locales.HazardWeapons(cx)
	case Hate:
		return locales.HazardHate(cx)
	case SelfHarm:
		return locales.HazardSelfharm(cx)
	case SexualContent:
		return locales.HazardSexual(cx)
	case Elections:
		return locales.HazardElections(cx)
	case CodeInterpreterAbuse:
		return locales.HazardCode(cx)
	}
	return h.Code()
}

// fixed are the settings that only the dashboard changes.
func (s *settingsPage) fixed(cx *core.Scope) core.Node {
	var rows []core.Node
	row := func(title, detail, value string) {
		rows = append(rows, ui.FormRow{Title: title, Detail: detail, Control: kit.Aside(func() string { return value })})
	}
	few := func(parts ...string) string {
		return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
	}
	for _, p := range s.old.DLP {
		var where []string
		if p.Prompts {
			where = append(where, locales.Prompts(cx))
		}
		if p.Answers {
			where = append(where, locales.Answers(cx))
		}
		does := locales.Off(cx)
		if p.Enabled {
			does = actionText(cx, p.Action)
		}
		row(locales.Dlp(cx), few(p.ID, strings.Join(where, ", "), locales.Profiles(cx, len(p.Profiles))), does)
	}
	if len(s.old.DLP) == 0 {
		row(locales.Dlp(cx), "", locales.Off(cx))
	}
	for _, l := range s.old.SpendLimits {
		row(locales.SpendLimit(cx), few(locales.Spend(cx, dollars(l.Limit), intervalText(cx, int(l.Window.Seconds()))), strings.Join(l.For, ", ")), onOff(cx, l.Enabled))
	}
	if len(s.old.SpendLimits) == 0 {
		row(locales.SpendLimit(cx), "", locales.Off(cx))
	}
	for _, e := range s.old.Exports {
		format := "JSON"
		if e.Protobuf {
			format = "Protobuf"
		}
		row("OpenTelemetry", e.Address, format)
	}
	if len(s.old.Exports) == 0 {
		row("OpenTelemetry", "", locales.Off(cx))
	}
	return core.VStack(core.Style{Gap: 6}, core.Text{Content: locales.InDashboard(cx), Style: ui.TypeTitle, Role: core.RoleHeader}, ui.FormSection{Children: rows, TestID: "fixed"})
}

func actionText(cx *core.Scope, a Action) string {
	switch a {
	case Flag:
		return locales.Flag(cx)
	case Block:
		return locales.Block(cx)
	case Ignore:
		return locales.Ignore(cx)
	}
	return string(a)
}
