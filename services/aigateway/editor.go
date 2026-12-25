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

// editor is the dialog of a gateway's settings.
type editor struct {
	client *Client
	done   func(Gateway)
	reload func()
	open   *core.Signal[bool]
	// editing is the gateway the dialog changes, without an ID for a new one, and saved what Cloudflare made of it, which submit's request leaves for done.
	editing                *core.Signal[Gateway]
	saved                  Gateway
	name, limit            *core.Signal[string]
	ttl, interval          *core.Signal[int]
	sliding, collect, auth *core.Signal[bool]
}

// newEditor returns a closed dialog. done receives each gateway it saved, and reload runs when it is not known whether one was.
func newEditor(cx *core.Scope, client *Client, done func(Gateway), reload func()) *editor {
	return &editor{client: client, done: done, reload: reload, open: core.NewSignal(cx, false), editing: core.NewSignal(cx, Gateway{}),
		name: core.NewSignal(cx, ""), limit: core.NewSignal(cx, ""), ttl: core.NewSignal(cx, 0), interval: core.NewSignal(cx, 60),
		sliding: core.NewSignal(cx, false), collect: core.NewSignal(cx, true), auth: core.NewSignal(cx, false)}
}

func (e *editor) create() {
	e.edit(Gateway{Settings: Settings{CollectLogs: true, Authentication: true}})
}

func (e *editor) edit(g Gateway) {
	e.editing.Set(g)
	e.name.Set(g.ID)
	e.ttl.Set(g.CacheTTL)
	e.limit.Set("")
	e.interval.Set(60)
	if g.RateLimit > 0 && g.RateInterval > 0 {
		e.limit.Set(strconv.Itoa(g.RateLimit))
		e.interval.Set(g.RateInterval)
	}
	e.sliding.Set(g.RateSliding)
	e.collect.Set(g.CollectLogs)
	e.auth.Set(g.Authentication)
	e.open.Set(true)
}

// limitOf reads the rate limit's field: 0 for an empty one, false for what is not a number of requests.
func limitOf(text string) (int, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, true
	}
	n, ok := input.Number(text)
	return n, ok && n > 0
}

// The times the dialog offers, in seconds, beside the one a gateway already has.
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

// Render implements core.Node.
func (e *editor) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		g := e.editing.Get()
		full := core.Style{Width: core.Pct(100)}
		half := core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
		toggle := func(label, id string, value *core.Signal[bool]) core.Node {
			return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, ui.Switch{Label: label, Checked: value.Get, OnChange: value.Set, TestID: id})
		}
		badLimit := func() bool { _, ok := limitOf(e.limit.Get()); return !ok }
		title := locales.Edit(cx)
		var fields []core.Node
		if g.ID == "" {
			title = locales.Add(cx)
			invalid := func() bool { n := e.name.Get(); return n != "" && !ValidName(n) }
			fields = append(fields, core.VStack(core.Style{Gap: 6}, kit.TextField(locales.Name(cx), e.name, ui.Input{AutoFocus: true, TestID: "gateway-name", Invalid: invalid}),
				core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.NameRule(cx, MaxName), Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "gateway-name-rule"}
				}}))
		}
		fields = append(fields,
			kit.Field{Label: locales.Cache(cx), Control: ui.Select[int]{Label: locales.Cache(cx), Value: e.ttl.Get, OnChange: e.ttl.Set, Style: full, TestID: "gateway-cache",
				Options: timeOptions(cacheTimes, g.CacheTTL, func(t int) string {
					if t == 0 {
						return locales.Off(cx)
					}
					return span(cx, t, i18n.LongWidth)
				})}},
			kit.Field{Label: locales.RateLimit(cx), Invalid: badLimit, Rule: locales.LimitRule(cx), Control: core.VStack(core.Style{Gap: 8},
				core.HStack(core.Style{Gap: 8},
					core.VStack(half, kit.Entry{Input: ui.Input{Label: locales.Requests(cx), Placeholder: locales.NoLimit(cx), Value: e.limit.Get, OnChange: e.limit.Set, KeyboardType: core.KeyboardNumber,
						Invalid: badLimit, TestID: "gateway-limit"}}),
					core.VStack(half, ui.Select[int]{Label: locales.RateLimit(cx), Value: e.interval.Get, OnChange: e.interval.Set, Style: full, TestID: "gateway-interval",
						Options: timeOptions(intervals, g.RateInterval, func(t int) string { return intervalText(cx, t) })})),
				core.Show{When: func() bool { n, ok := limitOf(e.limit.Get()); return ok && n > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.Select[bool]{Label: locales.Window(cx), Value: e.sliding.Get, OnChange: e.sliding.Set, Style: full, TestID: "gateway-window",
						Options: []ui.Option[bool]{{Value: false, Label: locales.WindowFixed(cx)}, {Value: true, Label: locales.WindowSliding(cx)}}}
				}})},
			toggle(locales.CollectLogs(cx), "gateway-logs", e.collect))
		// Cloudflare turns it on for every new gateway and never off, so only an old gateway without it has the choice.
		if !g.Authentication {
			fields = append(fields, toggle(locales.RequireToken(cx), "gateway-auth", e.auth))
		}
		return kit.Form{Open: e.open, Title: title, TestID: "gateway-form", Fields: fields, Submit: e.submit, Done: func() { e.done(e.saved) }, Reload: e.reload, Valid: func() bool {
			_, ok := limitOf(e.limit.Get())
			// Gateways older than the rule for names keep theirs.
			return ok && (g.ID != "" || ValidName(e.name.Get()))
		}}
	})
}

func (e *editor) submit() func(ctx context.Context) error {
	was := e.editing.GetUntracked()
	id := e.name.GetUntracked()
	s := Settings{CacheTTL: e.ttl.GetUntracked(), RateSliding: e.sliding.GetUntracked(), CollectLogs: e.collect.GetUntracked(), Authentication: e.auth.GetUntracked()}
	if n, _ := limitOf(e.limit.GetUntracked()); n > 0 {
		s.RateLimit, s.RateInterval = n, e.interval.GetUntracked()
	}
	return func(ctx context.Context) (err error) {
		if was.ID == "" {
			e.saved, err = e.client.Create(ctx, id, s)
		} else {
			e.saved, err = e.client.change(ctx, id, func(now Settings) Settings { return changed(was.Settings, s, now) })
		}
		return err
	}
}

// changed is now with what the user changed from was to s, so that a dialog opened on an old copy of a gateway puts nothing back that someone else set meanwhile.
func changed(was, s, now Settings) Settings {
	if s.CacheTTL != was.CacheTTL {
		now.CacheTTL = s.CacheTTL
	}
	if s.CollectLogs != was.CollectLogs {
		now.CollectLogs = s.CollectLogs
	}
	if s.Authentication != was.Authentication {
		now.Authentication = s.Authentication
	}
	// The three make one limit, and the interval and the window of no limit mean nothing.
	type rate struct {
		limit, interval int
		sliding         bool
	}
	rateOf := func(s Settings) rate {
		if s.RateLimit <= 0 || s.RateInterval <= 0 {
			return rate{}
		}
		return rate{s.RateLimit, s.RateInterval, s.RateSliding}
	}
	if rateOf(s) != rateOf(was) {
		now.RateLimit, now.RateInterval, now.RateSliding = s.RateLimit, s.RateInterval, s.RateSliding
	}
	return now
}
