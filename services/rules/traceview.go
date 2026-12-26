package rules

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// tracePage tries a request on the zone, and shows the rules it meets.
type tracePage struct {
	*page
	cx                       *core.Scope
	address, method, country *core.Signal[string]
	// all shows also the steps that had no effect.
	all    *core.Signal[bool]
	result *core.Signal[*traced]
	asking *kit.Task
}

// traced is a result as the page shows it: a group for each step of the first level that has rules, and one for those by themselves.
type traced struct {
	status int
	groups []tracedGroup
}

type tracedGroup struct {
	key  int
	name string
	rows []tracedRow
}

type tracedRow struct {
	key int
	TraceStep
	// at is where the rule is in this view, without a phase when it is elsewhere.
	at place
}

func newTracePage(p *page, cx *core.Scope) *tracePage {
	return &tracePage{page: p, cx: cx, address: core.NewSignal(cx, "https://"+p.zone()+"/"), method: core.NewSignal(cx, http.MethodGet), country: core.NewSignal(cx, ""), all: core.NewSignal(cx, false),
		result: core.NewSignal[*traced](cx, nil), asking: kit.NewTask(cx)}
}

// countryCode reports whether text may be a country's code, or nothing.
func countryCode(text string) bool {
	return text == "" || len(text) == 2 && !strings.ContainsFunc(text, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
}

func (t *tracePage) valid() bool {
	_, ok := TraceURL(t.address.Get())
	return ok && countryCode(strings.TrimSpace(t.country.Get()))
}

func (t *tracePage) run() {
	if !core.Untracked(t.cx, t.valid) || core.Untracked(t.cx, t.asking.Busy) {
		return
	}
	ask := Trace{URL: t.address.GetUntracked(), Method: t.method.GetUntracked(), Country: strings.TrimSpace(t.country.GetUntracked())}
	other := locales.TraceOther(t.cx)
	names := map[string]string{}
	for _, phase := range Phases {
		names[string(phase)] = phaseName(t.cx, phase)
	}
	names["http_request_firewall_custom"], names["http_request_firewall_managed"], names["http_ratelimit"] = locales.PhaseFirewall(t.cx), locales.PhaseManaged(t.cx), locales.PhaseLimits(t.cx)
	var now *traced
	t.asking.RunQuiet(func(ctx context.Context) error {
		got, err := t.client.Trace(ctx, t.AccountID, ask)
		if err != nil {
			return err
		}
		now = groupsOf(got, names, other)
		var rules []TraceStep
		for _, g := range now.groups {
			for _, row := range g.rows {
				rules = append(rules, row.TraceStep)
			}
		}
		found := t.client.find(ctx, t.ZoneID, rules)
		for _, g := range now.groups {
			for i := range g.rows {
				g.rows[i].at = found[g.rows[i].ID]
			}
		}
		return nil
	}, func() { t.result.Set(now) })
}

// groupsOf puts the rules under each of the first steps together, whatever stands between. names are what the phases are called.
func groupsOf(r TraceResult, names map[string]string, other string) *traced {
	t := &traced{status: r.Status}
	key := 0
	row := func(s TraceStep) tracedRow {
		key++
		return tracedRow{key: key, TraceStep: s}
	}
	var leaves func(s TraceStep) []tracedRow
	leaves = func(s TraceStep) (rows []tracedRow) {
		for _, under := range s.Steps {
			// A rule that runs another ruleset has steps too, and is a rule all the same.
			if len(under.Steps) == 0 || under.Action != "" {
				rows = append(rows, row(under))
			}
			rows = append(rows, leaves(under)...)
		}
		return rows
	}
	var single []tracedRow
	for _, s := range r.Steps {
		if len(s.Steps) == 0 {
			single = append(single, row(s))
			continue
		}
		name := names[s.ID]
		if name == "" {
			name = names[s.Name]
		}
		t.groups = append(t.groups, tracedGroup{key: len(t.groups) + 1, name: cmp.Or(name, s.Description, s.Name, s.ID), rows: leaves(s)})
	}
	if len(single) > 0 {
		t.groups = append(t.groups, tracedGroup{name: other, rows: single})
	}
	return t
}

// shown are the groups with the rows that show, without those that have none.
func (t *tracePage) shown() []tracedGroup {
	now := t.result.Get()
	if now == nil {
		return nil
	}
	var groups []tracedGroup
	for _, g := range now.groups {
		if !t.all.Get() {
			g.rows = slices.DeleteFunc(slices.Clone(g.rows), func(r tracedRow) bool { return !r.Matched })
		}
		if len(g.rows) > 0 {
			groups = append(groups, g)
		}
	}
	return groups
}

func (t *tracePage) screen(cx *core.Scope) base.NavPage {
	full := core.Style{Width: core.Pct(100)}
	methods := make([]ui.Option[string], 0, 7)
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		methods = append(methods, ui.Option[string]{Value: m, Label: m})
	}
	part := func(basis core.Points, n core.Node) core.Node {
		return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(basis), MinWidth: core.Pt(0)}, Children: []core.Node{n}}
	}
	fields := core.VStack(core.Style{Gap: 16},
		kit.TextField(locales.UrlPattern(cx), t.address, ui.Input{Placeholder: "https://" + t.zone() + "/", KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, OnSubmit: func(string) { t.run() }, TestID: "trace-url",
			Invalid: func() bool { _, ok := TraceURL(t.address.Get()); return !ok }}),
		core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart},
			part(140, kit.Field{Label: locales.TraceMethod(cx), Control: ui.Select[string]{Options: methods, Value: t.method.Get, OnChange: t.method.Set, Label: locales.TraceMethod(cx), Style: full, TestID: "trace-method"}}),
			part(140, kit.TextField(locales.TraceCountry(cx), t.country, ui.Input{Placeholder: "JP", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeCharacters, OnSubmit: func(string) { t.run() }, TestID: "trace-country",
				Invalid: func() bool { return !countryCode(strings.TrimSpace(t.country.Get())) }}))),
		core.HStack(core.Style{Gap: 12, AlignItems: core.AlignCenter},
			ui.Button{Text: locales.TraceRun(cx), Busy: t.asking.Busy, Disabled: func() bool { return !t.valid() }, OnPress: t.run, TestID: "trace-run"},
			core.Show{When: func() bool { return t.asking.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.View{Role: core.RoleAlert, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{ContentFunc: func() string { return kit.Explain(cx, t.asking.Err()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "trace-error"}}}
			}}))
	// The steps of another trace have the same keys, so each result is built anew.
	results := core.Dynamic(func(cx *core.Scope) core.Node {
		now := t.result.Get()
		if now == nil {
			return nil
		}
		var status core.Node
		if now.status > 0 {
			status = ui.FormRow{Title: locales.StatusCode(cx), Value: func() string { return strconv.Itoa(now.status) }, TestID: "trace-status"}
		}
		return core.VStack(core.Style{Gap: 20},
			ui.FormSection{Children: []core.Node{
				status,
				ui.FormRow{Title: locales.TraceAll(cx), Control: ui.Switch{Label: locales.TraceAll(cx), Checked: t.all.Get, OnChange: t.all.Set, TestID: "trace-all"}}}},
			core.Show{When: func() bool { return len(t.shown()) == 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.TraceNone(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "trace-none"}
			}},
			core.Each(t.shown, func(g tracedGroup) int { return g.key }, func(cx *core.Scope, group func() tracedGroup, _ func() int) core.Node {
				return ui.FormSection{Title: core.Untracked(cx, group).name, TestID: "trace-group", Children: []core.Node{
					core.Each(func() []tracedRow { return group().rows }, func(r tracedRow) int { return r.key }, t.row)}}
			}))
	})
	return kit.Page{Title: locales.TraceTitle(cx), TestID: "trace", Body: kit.Scroll(fields, results), Back: func() { t.nav.Pop(1) }}.Screen(cx)
}

// row is a step, which leads to its rule where this view has it.
func (t *tracePage) row(cx *core.Scope, item func() tracedRow, _ func() int) core.Node {
	r := core.Untracked(cx, item)
	row := ui.FormRow{Title: cmp.Or(r.Description, r.Name, r.ID, r.Type), Detail: oneLine(r.Expression), TestID: "trace-step"}
	action := strings.ReplaceAll(r.Action, "_", " ")
	if t.all.GetUntracked() && !r.Matched {
		row.TitleStyle = core.Style{Color: core.ColorTextMuted}
	}
	row.Value = func() string {
		if item().Matched || !t.all.Get() {
			return action
		}
		return locales.TraceMissed(cx)
	}
	if r.at.phase == "" {
		return row
	}
	row.OnPress = func() { t.nav.Push(route{phase: r.at.phase, rule: r.at.rule}) }
	return kit.Row(row)
}
