package workers

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// The choices of a placement: where the visitor is, where Cloudflare finds best, and near a place that is named.
const (
	placedDefault = ""
	placedSmart   = "smart"
	placedNear    = "near"
)

// runtimeForm is the dialog that changes what the script runs with.
type runtimeForm struct {
	*scriptPage
	open *core.Signal[bool]
	// was is what it opened with. What still equals it is not sent, so that what the fields cannot say in full, such as several places, stays.
	was                                 *core.Signal[Settings]
	date, flags, placement, near, limit *core.Signal[string]
}

func newRuntimeForm(s *scriptPage, cx *core.Scope) *runtimeForm {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	return &runtimeForm{scriptPage: s, open: core.NewSignal(cx, false), was: core.NewSignalFunc(cx, Settings{}, nil), date: text(), flags: text(), placement: text(), near: text(), limit: text()}
}

// section is what the script runs with, over a row that changes it.
func (f *runtimeForm) section(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Runtime(cx), TestID: "runtime", Children: []core.Node{
		kit.Async[Settings]{Resource: f.settings, Then: f.scriptPage.runtime, Style: core.Style{MinHeight: core.Pt(80)}}.Render(cx),
		core.Show{When: func() bool { _, ok := f.settings.Get(); return ok && f.settings.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.EditRuntime(cx), Variant: ui.FormRowAccent, OnPress: f.edit, TestID: "edit-runtime"}
		}},
	}}
}

func (f *runtimeForm) edit() {
	was := core.Untracked(f.cx, func() Settings { v, _ := f.settings.Get(); return v })
	f.was.Set(was)
	f.date.Set(was.CompatibilityDate)
	f.flags.Set(strings.Join(was.CompatibilityFlags, "\n"))
	f.near.Set("")
	switch was.Placement {
	case placedDefault, placedSmart:
		f.placement.Set(was.Placement)
	default:
		f.placement.Set(placedNear)
		f.near.Set(was.Placement)
	}
	f.limit.Set("")
	if was.CPULimit > 0 {
		f.limit.Set(strconv.FormatInt(was.CPULimit.Milliseconds(), 10))
	}
	f.open.Set(true)
}

// change is what the fields say other than was, and whether each says something that can be.
func (f *runtimeForm) change() (to RuntimeChange, date, near, limit bool) {
	was := f.was.Get()
	date, near, limit = true, true, true
	if d := strings.TrimSpace(f.date.Get()); d != was.CompatibilityDate {
		to.CompatibilityDate = &d
		at, err := time.Parse(time.DateOnly, d)
		date = err == nil && !at.After(time.Now().UTC())
	}
	if flags := strings.FieldsFunc(f.flags.Get(), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }); !slices.Equal(flags, was.CompatibilityFlags) {
		to.CompatibilityFlags = &flags
	}
	place := f.placement.Get()
	if place == placedNear {
		place = strings.TrimSpace(f.near.Get())
	}
	if place != was.Placement {
		to.Placement = &place
		near = f.placement.Get() != placedNear || place != "" && !strings.ContainsAny(place, " ,/")
	}
	ms := 0
	if text := strings.TrimSpace(f.limit.Get()); text != "" {
		n, err := strconv.Atoi(text)
		ms, limit = n, err == nil && n > 0 && n <= int(MaxCPULimit.Milliseconds())
	}
	if cpu := time.Duration(ms) * time.Millisecond; cpu != was.CPULimit {
		to.CPULimit = &cpu
	}
	return to, date, near, limit
}

func (f *runtimeForm) dialog(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	date := kit.TextField(locales.CompatibilityDate(cx), f.date, ui.Input{Placeholder: "2026-01-31", AutoFocus: true, TestID: "runtime-date", Style: mono, Invalid: func() bool { _, ok, _, _ := f.change(); return !ok }})
	date.Rule = locales.DateRule(cx)
	near := kit.TextField(locales.Near(cx), f.near, ui.Input{Placeholder: "aws:us-east-1", TestID: "runtime-near", Style: mono, Invalid: func() bool {
		_, _, ok, _ := f.change()
		return !ok && strings.TrimSpace(f.near.Get()) != ""
	}})
	near.Rule = locales.NearRule(cx)
	limit := kit.TextField(locales.CpuLimitMs(cx), f.limit, ui.Input{Placeholder: "30000", KeyboardType: core.KeyboardNumber, TestID: "runtime-limit", Style: mono, Invalid: func() bool { _, _, _, ok := f.change(); return !ok }})
	limit.Rule = locales.LimitRule(cx, kit.Count(cx, float64(MaxCPULimit.Milliseconds())))
	return kit.Form{Open: f.open, Title: locales.EditRuntime(cx), Action: locales.SaveAndDeploy(cx), TestID: "runtime-form", Reload: f.changed,
		Fields: []core.Node{
			date,
			kit.TextField(locales.CompatibilityFlags(cx), f.flags, ui.Input{Multiline: true, Placeholder: "nodejs_compat", TestID: "runtime-flags", Style: mono.Merge(core.Style{MinHeight: core.Pt(64)})}),
			kit.Field{Label: locales.Placement(cx), Control: ui.Select[string]{Label: locales.Placement(cx), Value: f.placement.Get, OnChange: f.placement.Set, TestID: "runtime-placement", Style: core.Style{Width: core.Pct(100)}, Options: []ui.Option[string]{
				{Value: placedDefault, Label: locales.PlacedDefault(cx), TestID: "placed-default"}, {Value: placedSmart, Label: locales.Smart(cx), TestID: "placed-smart"}, {Value: placedNear, Label: locales.PlacedNear(cx), TestID: "placed-near"}}}},
			core.Show{When: func() bool { return f.placement.Get() == placedNear }, Then: func(*core.Scope) core.Node { return near }},
			limit,
			f.caution(cx, func() bool { return true }),
		},
		Valid: func() bool {
			to, date, near, limit := f.change()
			return date && near && limit && to != RuntimeChange{}
		},
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(cx, func() RuntimeChange { to, _, _, _ := f.change(); return to })
			explain, kept := f.explainer(), errors.New(locales.SettingKept(f.cx))
			return func(ctx context.Context) error {
				err := f.client.SetRuntime(ctx, f.AccountID, f.name, to)
				if errors.Is(err, ErrSettingKept) {
					return kept
				}
				return explain(err)
			}
		},
		Done: func() {
			kit.Notify(f.page.cx, locales.RuntimeSaved(f.cx))
			f.changed()
		}}
}
