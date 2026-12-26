package aigateway

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// basics are the fields of a gateway's Settings, which the dialog for a new one and the page of an old one share.
type basics struct {
	was                    Settings
	limit                  *core.Signal[string]
	ttl, interval          *core.Signal[int]
	sliding, collect, auth *core.Signal[bool]
}

func newBasics(cx *core.Scope, s Settings) *basics {
	b := &basics{limit: core.NewSignal(cx, ""), ttl: core.NewSignal(cx, 0), interval: core.NewSignal(cx, 60), sliding: core.NewSignal(cx, false), collect: core.NewSignal(cx, true), auth: core.NewSignal(cx, false)}
	b.fill(s)
	return b
}

func (b *basics) fill(s Settings) {
	b.was = s
	b.ttl.Set(s.CacheTTL)
	b.limit.Set("")
	b.interval.Set(60)
	if s.RateLimit > 0 && s.RateInterval > 0 {
		b.limit.Set(strconv.Itoa(s.RateLimit))
		b.interval.Set(s.RateInterval)
	}
	b.sliding.Set(s.RateSliding)
	b.collect.Set(s.CollectLogs)
	b.auth.Set(s.Authentication)
}

// valid reports whether the fields hold Settings.
func (b *basics) valid() bool { _, ok := limitOf(b.limit.Get()); return ok }

func (b *basics) settings() Settings {
	s := Settings{CacheTTL: b.ttl.Get(), RateSliding: b.sliding.Get(), CollectLogs: b.collect.Get(), Authentication: b.auth.Get()}
	if n, _ := limitOf(b.limit.Get()); n > 0 {
		s.RateLimit, s.RateInterval = n, b.interval.Get()
	}
	return s
}

// limitOf reads the rate limit's field: 0 for an empty one, false for what is not a number of requests.
func limitOf(text string) (int, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, true
	}
	n, ok := input.Number(text)
	return n, ok && n > 0
}

// The times the fields offer, in seconds, beside the one a gateway already has.
var (
	cacheTimes = []int{0, 60, 5 * 60, 30 * 60, 60 * 60, 24 * 60 * 60, 7 * 24 * 60 * 60, MaxCacheTTL}
	intervals  = []int{60, 60 * 60, 24 * 60 * 60}
)

func timeOptions(times []int, has int, label func(int) string) []ui.Option[int] {
	if has > 0 && !slices.Contains(times, has) {
		times = append(slices.Clone(times), has)
		slices.Sort(times)
	}
	options := make([]ui.Option[int], len(times))
	for i, t := range times {
		options[i] = ui.Option[int]{Value: t, Label: label(t)}
	}
	return options
}

// full is a control as wide as what holds it, and half one of two beside each other.
var (
	full = core.Style{Width: core.Pct(100)}
	half = core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
)

func toggle(label, id string, value *core.Signal[bool]) core.Node {
	return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, ui.Switch{Label: label, Checked: value.Get, OnChange: value.Set, TestID: id})
}

func (b *basics) cacheField(cx *core.Scope) core.Node {
	return kit.Field{Label: locales.Cache(cx), Control: ui.Select[int]{Label: locales.Cache(cx), Value: b.ttl.Get, OnChange: b.ttl.Set, Style: full, TestID: "gateway-cache",
		Options: timeOptions(cacheTimes, b.was.CacheTTL, func(t int) string {
			if t == 0 {
				return locales.Off(cx)
			}
			return span(cx, t, i18n.LongWidth)
		})}}
}

func (b *basics) rateField(cx *core.Scope) core.Node {
	invalid := func() bool { return !b.valid() }
	return kit.Field{Label: locales.RateLimit(cx), Invalid: invalid, Rule: locales.LimitRule(cx), Control: core.VStack(core.Style{Gap: 8},
		core.HStack(core.Style{Gap: 8},
			core.VStack(half, kit.Entry{Input: ui.Input{Label: locales.Requests(cx), Placeholder: locales.NoLimit(cx), Value: b.limit.Get, OnChange: b.limit.Set, KeyboardType: core.KeyboardNumber,
				Invalid: invalid, TestID: "gateway-limit"}}),
			core.VStack(half, ui.Select[int]{Label: locales.RateLimit(cx), Value: b.interval.Get, OnChange: b.interval.Set, Style: full, TestID: "gateway-interval",
				Options: timeOptions(intervals, b.was.RateInterval, func(t int) string { return intervalText(cx, t) })})),
		core.Show{When: func() bool { n, ok := limitOf(b.limit.Get()); return ok && n > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[bool]{Label: locales.Window(cx), Value: b.sliding.Get, OnChange: b.sliding.Set, Style: full, TestID: "gateway-window",
				Options: []ui.Option[bool]{{Value: false, Label: locales.WindowFixed(cx)}, {Value: true, Label: locales.WindowSliding(cx)}}}
		}})}
}

// editor is the dialog that adds a gateway.
type editor struct {
	cx     *core.Scope
	client *Client
	done   func(Gateway)
	reload func()
	open   *core.Signal[bool]
	// saved is what Cloudflare made, which submit's request leaves for done.
	saved Gateway
	name  *core.Signal[string]
	*basics
}

// newEditor returns a closed dialog. done receives the gateway it made, and reload runs when it is not known whether one was.
func newEditor(cx *core.Scope, client *Client, done func(Gateway), reload func()) *editor {
	return &editor{cx: cx, client: client, done: done, reload: reload, open: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), basics: newBasics(cx, Settings{})}
}

func (e *editor) create() {
	e.name.Set("")
	e.fill(Settings{CollectLogs: true, Authentication: true})
	e.open.Set(true)
}

// Render implements core.Node.
func (e *editor) Render(cx *core.Scope) core.Node {
	invalid := func() bool { n := e.name.Get(); return n != "" && !ValidName(n) }
	return kit.Form{Open: e.open, Title: locales.Add(cx), TestID: "gateway-form", Submit: e.submit, Done: func() { e.done(e.saved) }, Reload: e.reload, Valid: func() bool { return e.valid() && ValidName(e.name.Get()) }, Fields: []core.Node{
		core.VStack(core.Style{Gap: 6}, kit.TextField(locales.Name(cx), e.name, ui.Input{AutoFocus: true, TestID: "gateway-name", Invalid: invalid}),
			core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.NameRule(cx, MaxName), Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "gateway-name-rule"}
			}}),
		e.cacheField(cx), e.rateField(cx), toggle(locales.CollectLogs(cx), "gateway-logs", e.collect),
	}}
}

func (e *editor) submit() func(ctx context.Context) error {
	id, s := e.name.GetUntracked(), core.Untracked(e.cx, e.settings)
	return func(ctx context.Context) (err error) {
		e.saved, err = e.client.Create(ctx, id, s)
		return err
	}
}
