package rules

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// newRule is what the form of a new rule starts with.
func newRule(phase Phase) Rule {
	r := Rule{Action: phase.Action(), Enabled: true}
	switch phase {
	case Redirects:
		r.Redirect = Redirect{Status: 301}
	case Rewrites:
		r.Path = &Value{}
	case CacheRules:
		r.Cache.Eligibility = Eligible
	case Compression:
		r.Compression = []string{"zstd", "brotli", "gzip"}
	case CustomErrors:
		r.Answer.ContentType = "text/html"
	}
	return r
}

// part is the fields of one kind of rule: how they look, what they put into a rule, and whether they can be sent.
type part struct {
	view  func(cx *core.Scope) core.Node
	apply func(r *Rule)
	valid func() bool
	// drops says that saving loses the settings the form does not show. A nil one never does.
	drops func() bool
}

// rulePage is the form of a rule.
type rulePage struct {
	*phaseTab
	cx               *core.Scope
	old              Rule
	name, expression *core.Signal[string]
	enabled          *core.Signal[bool]
	part             part
	saving           *kit.Task
	// discard asks before what was typed is lost. It belongs to the form, unlike the page's confirm, and so goes with it when a save ends while it asks.
	discard *kit.Confirm
}

func newRulePage(t *phaseTab, cx *core.Scope, r Rule) *rulePage {
	f := &rulePage{phaseTab: t, cx: cx, old: r, name: core.NewSignal(cx, r.Description), expression: core.NewSignal(cx, r.Expression), enabled: core.NewSignal(cx, r.Enabled), saving: kit.NewTask(cx), discard: kit.NewConfirm(cx)}
	f.part = f.newPart()
	return f
}

// newPart is the fields of what the rule does. A rule that does something else than its phase's rules has none, and keeps it.
func (f *rulePage) newPart() part {
	none := part{view: func(*core.Scope) core.Node { return core.Group{} }, apply: func(*Rule) {}, valid: func() bool { return true }}
	if f.old.Action != f.phase.Action() || f.old.ID != "" && (f.phase == Redirects && f.old.Redirect.Target == (Value{}) || f.phase == CustomErrors && f.old.Answer.Content == "" && f.old.Answer.Asset == "") {
		return none
	}
	switch f.phase {
	case Redirects:
		return f.redirectPart()
	case Rewrites:
		return f.rewritePart()
	case RequestHeaders, ResponseHeaders:
		return f.headersPart()
	case CacheRules:
		return f.cachePart()
	case Origins:
		return f.originPart()
	case Configuration:
		return f.configPart()
	case Compression:
		return f.compressionPart()
	case CustomErrors:
		return f.answerPart()
	}
	return none
}

// typed is text without the spaces around it, or was when nobody touched it: another tool's line break at its end is no change.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// next is the rule as the form has it now.
func (f *rulePage) next() Rule {
	r := f.old
	r.Description, r.Expression, r.Enabled = typed(f.name.Get(), f.old.Description), typed(f.expression.Get(), f.old.Expression), f.enabled.Get()
	f.part.apply(&r)
	return r
}

func (f *rulePage) changed() bool { return !f.next().Same(f.old) }

func (f *rulePage) valid() bool {
	return strings.TrimSpace(f.expression.Get()) != "" && f.part.valid()
}

// merge puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Rule, old, next Rule) bool {
	if now.Action != old.Action {
		return false
	}
	return set(&now.Description, old.Description, next.Description) && set(&now.Expression, old.Expression, next.Expression) && set(&now.Enabled, old.Enabled, next.Enabled) &&
		set(&now.Redirect.Target, old.Redirect.Target, next.Redirect.Target) && set(&now.Redirect.Status, old.Redirect.Status, next.Redirect.Status) && set(&now.Redirect.KeepQuery, old.Redirect.KeepQuery, next.Redirect.KeepQuery) &&
		setBy(&now.Path, old.Path, next.Path, sameValue) && setBy(&now.Query, old.Query, next.Query, sameValue) && setBy(&now.Headers, old.Headers, next.Headers, slices.Equal[[]Header]) &&
		set(&now.Cache.Eligibility, old.Cache.Eligibility, next.Cache.Eligibility) && set(&now.Cache.Edge, old.Cache.Edge, next.Cache.Edge) && set(&now.Cache.Browser, old.Cache.Browser, next.Cache.Browser) &&
		setBy(&now.Cache.Codes, old.Cache.Codes, next.Cache.Codes, slices.Equal[[]CodeTTL]) && mergeKey(&now.Cache.Key, old.Cache.Key, next.Cache.Key) && mergeValues(now.Cache.Options, old.Cache.Options, next.Cache.Options, CacheOptions) &&
		set(&now.Origin.HostHeader, old.Origin.HostHeader, next.Origin.HostHeader) && set(&now.Origin.SNI, old.Origin.SNI, next.Origin.SNI) && set(&now.Origin.Host, old.Origin.Host, next.Origin.Host) && set(&now.Origin.Port, old.Origin.Port, next.Origin.Port) &&
		setBy(&now.Compression, old.Compression, next.Compression, slices.Equal[[]string]) && mergeAnswer(&now.Answer, old.Answer, next.Answer) && mergeValues(now.Config, old.Config, next.Config, Configurables)
}

// mergeAnswer is merge for an answer, whose body and type go together.
func mergeAnswer(now *Answer, old, next Answer) bool {
	if !set(&now.Status, old.Status, next.Status) {
		return false
	}
	old.Status, next.Status = now.Status, now.Status
	return set(now, old, next)
}

// mergeKey is merge for a cache key. Which query parameters count is one choice with the names it takes.
func mergeKey(now *CacheKey, old, next CacheKey) bool {
	query := CacheKey{Query: now.Query, Params: now.Params}
	if !setBy(&query, CacheKey{Query: old.Query, Params: old.Params}, CacheKey{Query: next.Query, Params: next.Params}, CacheKey.same) {
		return false
	}
	now.Query, now.Params = query.Query, query.Params
	was, will := old.lists(), next.lists()
	for i, l := range now.lists() {
		if !setBy(l.names, *was[i].names, *will[i].names, sameSet) {
			return false
		}
	}
	return true
}

// mergeValues is merge for the settings of list.
func mergeValues(now, old, next map[string]string, list []Configurable) bool {
	for _, c := range list {
		value := now[c.Name]
		if !set(&value, old[c.Name], next[c.Name]) {
			return false
		}
		if value == "" {
			delete(now, c.Name)
		} else {
			now[c.Name] = value
		}
	}
	return true
}

func set[T comparable](now *T, old, next T) bool {
	return setBy(now, old, next, func(a, b T) bool { return a == b })
}

func setBy[T any](now *T, old, next T, same func(a, b T) bool) bool {
	if same(next, old) || same(next, *now) {
		return true
	}
	if !same(*now, old) {
		return false
	}
	*now = next
	return true
}

// explained is err, in the words of gone when it says that the rule is.
func explained(err error, gone string) error {
	if errors.Is(err, ErrGone) {
		return errors.New(gone)
	}
	return err
}

func (f *rulePage) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	next := core.Untracked(f.cx, f.next)
	gone, changed := locales.Gone(f.cx), locales.Changed(f.cx)
	var rules Ruleset
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			rules, err = f.client.AddRule(ctx, f.ZoneID, f.phase, next)
			return err
		}
		rules, err = f.client.EditRule(ctx, f.ZoneID, f.phase, f.old.ID, func(now *Rule) error {
			if !merge(now, f.old, next) {
				return errors.New(changed)
			}
			return nil
		})
		return explained(err, gone)
	}, func() {
		kit.Settle(f.page.cx, f.rules, rules)
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.nav.Pop(1)
	})
}

// leave goes back, and asks first when that loses what was typed. A save given up that way may have been carried out, so the rules load again.
func (f *rulePage) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.nav.Pop(1)
		return
	}
	f.discard.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, func() {
		unsure := f.saving.Unsure()
		f.nav.Pop(1)
		if unsure {
			f.rules.Refetch()
		}
	})
}

func (f *rulePage) example() string {
	switch f.phase {
	case CacheRules:
		return `starts_with(http.request.uri.path, "/assets/")`
	case Compression:
		return `http.response.content_type.media_type eq "text/html"`
	case CustomErrors:
		return "http.response.code in {500 502 503 504}"
	}
	return `http.host eq "` + f.zone() + `" and starts_with(http.request.uri.path, "/old/")`
}

func (f *rulePage) screen(cx *core.Scope) base.NavPage {
	title := locales.AddRule(cx)
	var actions []core.Node
	if f.old.ID != "" {
		title = locales.EditRule(cx)
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: func() {
			f.remove(f.old, func() { f.nav.Remove(func(r route) bool { return r.phase == f.phase && r.rule.ID == f.old.ID }) })
		}, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"})
	fields := []core.Node{
		core.Show{When: func() bool { return f.old.ID == "" }, Then: f.templates},
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "form-name"}),
		kit.Field{Label: locales.Expression(cx), Control: expressionEditor(cx, f.phase, f.expression, locales.Expression(cx), f.example(), 3, "expression")},
		f.part.view(cx),
	}
	if kept := f.old.Settings(); len(kept) > 0 {
		lines := make([]string, len(kept))
		for i, s := range kept {
			lines[i] = s.Name + ": " + s.Value
		}
		fields = append(fields, core.Show{When: func() bool { return f.part.drops == nil || !f.part.drops() }, Then: func(cx *core.Scope) core.Node {
			return kit.Field{Label: locales.Kept(cx), Control: code(strings.Join(lines, "\n"), "form-kept")}
		}})
	}
	fields = append(fields, toggle(locales.Enabled(cx), f.enabled, "form-enabled"))
	// What went wrong stands over the fields rather than among them, where a long form would have scrolled it away.
	body := core.VStack(ui.FillRest,
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.View{Role: core.RoleAlert, Style: core.Style{Padding: core.Symmetric(8, kit.Gutter), Background: core.ColorDanger.Faded(0.08), FlexShrink: core.NoShrink}, Children: []core.Node{
				core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}}}
		}},
		kit.Scroll(fields...))
	return kit.Page{Title: title, Body: core.Group{body, f.discard}, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: "rule-page"}.Screen(cx)
}

// toggle is a switch before its name.
func toggle(label string, on *core.Signal[bool], testID string) core.Node {
	return core.HStack(core.Style{Gap: 12}, ui.Switch{Label: label, Checked: on.Get, OnChange: on.Set, TestID: testID}, core.Text{Content: label, Style: ui.TypeBody})
}
