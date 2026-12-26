package aigateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	editorbase "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	uieditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// flowReference lists the elements of a flow.
const flowReference = "https://developers.cloudflare.com/ai-gateway/features/routing/dynamic-routing/json-configuration/"

// draftOf is what the page that writes a flow was opened for: a new route of gateway, or another version of the one with id, called name, of which the version live was live and which begins as from.
type draftOf struct {
	gateway, id, name, live string
	from                    json.RawMessage
}

// link is a model of the chain as its fields have it. Its key stays with it as it moves.
type link struct {
	key                               int
	provider, model, timeout, retries string
}

// flowForm is the page that writes a flow, as a chain of models or as JSON.
type flowForm struct {
	*overview
	cx    *core.Scope
	draft *draftOf
	name  *core.Signal[string]
	// chained says that links have the flow, and text otherwise.
	chained *core.Signal[bool]
	links   *core.Signal[[]link]
	last    int
	text    *core.Signal[string]
	flaw    func() flaw
	// deploy makes the version live once it is made.
	deploy *core.Signal[bool]
	saving *kit.Task
	// made is the version a save made before it failed to make it live, so that the next one goes on instead of making another.
	made    *core.Signal[RouteVersion]
	discard *kit.Confirm
}

// flaw is why a text is no flow; at is where its JSON breaks off, when it does.
type flaw struct {
	text   string
	at     editorbase.Position
	syntax bool
}

func newFlowForm(cx *core.Scope, o *overview, d *draftOf) *flowForm {
	f := &flowForm{overview: o, cx: cx, draft: d, name: core.NewSignal(cx, ""), chained: core.NewSignal(cx, true), links: core.NewSignalFunc[[]link](cx, nil, nil), text: core.NewSignal(cx, ""), deploy: core.NewSignal(cx, true),
		saving: kit.NewTask(cx), made: core.NewSignalFunc(cx, RouteVersion{}, nil), discard: kit.NewConfirm(cx)}
	models, chain := ChainOf(d.from)
	if d.id == "" {
		models, chain = []ChainModel{fresh}, true
	}
	if f.show(models); chain && d.id != "" {
		// The fields refuse some of what a chain can have, such as no timeout, and could not save it even unchanged.
		chain = core.Untracked(cx, func() bool { _, ok := f.models(); return ok })
	}
	if !chain {
		f.chained.Set(false)
		f.text.Set(pretty(d.from))
	}
	f.flaw = core.NewMemo(cx, func() flaw {
		text := f.text.Get()
		var elements []map[string]json.RawMessage
		err := json.Unmarshal([]byte(text), &elements)
		if e, ok := errors.AsType[*json.SyntaxError](err); ok {
			before := text[:min(max(int(e.Offset)-1, 0), len(text))]
			line := strings.Count(before, "\n")
			return flaw{locales.BadJson(cx, line+1, e.Error()), editorbase.Position{Line: line, Column: utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:])}, true}
		}
		if err != nil || len(elements) == 0 {
			return flaw{text: locales.NotFlow(cx)}
		}
		return flaw{}
	}).Get
	return f
}

// fresh is what another model begins with.
var fresh = ChainModel{Timeout: time.Minute, Retries: 1}

// show puts models into the fields.
func (f *flowForm) show(models []ChainModel) {
	links := make([]link, len(models))
	for i, m := range models {
		links[i] = f.link(m)
	}
	f.links.Set(links)
}

func (f *flowForm) link(m ChainModel) link {
	f.last++
	return link{f.last, m.Provider, m.Model, secondsText(m.Timeout), strconv.Itoa(m.Retries)}
}

// secondsOf reads a number of seconds above 0.
func secondsOf(text string) (time.Duration, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(input.Narrow(text)), 64)
	return time.Duration(n*1000+.5) * time.Millisecond, err == nil && n >= .001 && n <= 86400
}

// read is what l describes, unless a field is missing or wrong.
func (l link) read() (ChainModel, bool) {
	timeout, timed := secondsOf(l.timeout)
	retries, counted := input.Number(l.retries)
	m := ChainModel{l.provider, strings.TrimSpace(l.model), timeout, retries}
	return m, timed && counted && retries >= 0 && m.Provider != "" && m.Model != ""
}

// models are the chain, unless one of its fields is missing or wrong.
func (f *flowForm) models() ([]ChainModel, bool) {
	var models []ChainModel
	whole := true
	for _, l := range f.links.Get() {
		m, ok := l.read()
		models, whole = append(models, m), whole && ok
	}
	return models, whole && len(models) > 0
}

// flow is what the page describes, unless something is missing or wrong. A chain nobody changed stays as Cloudflare had it.
func (f *flowForm) flow() (json.RawMessage, bool) {
	if !f.chained.Get() {
		return json.RawMessage(f.text.Get()), f.flaw().text == ""
	}
	models, ok := f.models()
	if was, chain := ChainOf(f.draft.from); ok && chain && slices.Equal(models, was) {
		return f.draft.from, true
	}
	return Chain(models), ok
}

// changed reports whether leaving loses something.
func (f *flowForm) changed() bool {
	flow, ok := f.flow()
	if f.draft.id == "" {
		return f.name.Get() != "" || !SameFlow(flow, Chain([]ChainModel{fresh}))
	}
	return !ok || !SameFlow(flow, f.draft.from)
}

func (f *flowForm) valid() bool {
	_, ok := f.flow()
	return ok && f.changed() && (f.draft.id != "" || strings.TrimSpace(f.name.Get()) != "")
}

func (f *flowForm) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	flow := core.Untracked(f.cx, func() json.RawMessage { flow, _ := f.flow(); return flow })
	d, name, live, made := f.draft, strings.TrimSpace(f.name.GetUntracked()), f.deploy.GetUntracked(), f.made.GetUntracked()
	if d.id == "" {
		var added DynamicRoute
		f.saving.RunQuiet(func(ctx context.Context) (err error) {
			added, err = f.client.CreateRoute(ctx, d.gateway, name, flow)
			return err
		}, func() {
			kit.Notify(f.overview.cx, locales.RouteAdded(f.overview.cx))
			f.overview.changed()
			f.close()
			f.nav.Push(route{gateway: Gateway{ID: d.gateway}, dynamic: &added})
		})
		return
	}
	clash, unknown := errors.New(locales.LiveElsewhere(f.cx)), errors.New(locales.VersionUnknown(f.cx))
	f.saving.RunQuiet(func(ctx context.Context) error {
		if live {
			now, err := f.client.Route(ctx, d.gateway, d.id)
			if err != nil {
				return err
			}
			if now.Live != d.live && now.Live != made.ID {
				return clash
			}
		}
		if made.ID == "" || !SameFlow(made.Flow, flow) {
			var err error
			made, err = f.client.AddRouteVersion(ctx, d.gateway, d.id, flow)
			if errors.Is(err, ErrVersionUnknown) {
				return unknown
			}
			if err != nil {
				return err
			}
			f.cx.Post(func() { f.made.Set(made) })
		}
		if !live {
			return nil
		}
		return f.client.Deploy(ctx, d.gateway, d.id, made.ID)
	}, func() {
		done := locales.VersionSaved(f.overview.cx)
		if live {
			done = locales.VersionLive(f.overview.cx)
		}
		kit.Notify(f.overview.cx, done)
		f.overview.changed()
		f.close()
		f.nav.Remove(func(r route) bool { return r.version != nil && r.version.route.ID == d.id })
	})
}

// close takes this page off the stack, wherever it stands in it by then.
func (f *flowForm) close() { f.nav.Remove(func(r route) bool { return r.writing == f.draft }) }

// leave goes back, and asks first when that loses what was typed.
func (f *flowForm) leave() {
	out := func() {
		if f.saving.Unsure() || f.made.GetUntracked().ID != "" {
			f.overview.changed()
		}
		f.close()
	}
	if !core.Untracked(f.cx, f.changed) {
		out()
		return
	}
	f.discard.Ask(locales.DiscardTitle(f.cx), "", locales.Discard(f.cx), func(context.Context) error { return nil }, out)
}

// write turns to the chain or to the JSON, with the flow as the other has it.
func (f *flowForm) write(chained bool) {
	if chained {
		if models, ok := ChainOf(json.RawMessage(f.text.GetUntracked())); ok {
			f.show(models)
			f.chained.Set(true)
		}
		return
	}
	flow := core.Untracked(f.cx, func() json.RawMessage { flow, _ := f.flow(); return flow })
	f.text.Set(pretty(flow))
	f.chained.Set(false)
}

func (f *flowForm) page(cx *core.Scope) base.NavPage {
	title := locales.AddRoute(cx)
	var head []core.Node
	if f.draft.id == "" {
		head = append(head, kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, TestID: "route-name", Placeholder: "support"}))
	} else {
		title = f.draft.name
	}
	bar := []core.Node{ui.Tabs[bool]{Label: locales.Flow(cx), Value: f.chained.Get, OnChange: f.write, TestID: "written-as", OptionsFunc: func() []ui.Option[bool] {
		return []ui.Option[bool]{
			{Value: true, Label: locales.FallbackChain(cx), TestID: "as-chain", Disabled: func() bool {
				if f.chained.Get() {
					return false
				}
				_, ok := ChainOf(json.RawMessage(f.text.Get()))
				return !ok
			}},
			{Value: false, Label: "JSON", TestID: "as-json"},
		}
	}}}
	if f.draft.id != "" {
		bar = append(bar, core.Spacer(), toggle(locales.MakeLive(cx), "deploy", f.deploy))
	}
	head = append(head, core.HStack(core.Style{Gap: 12, Wrap: core.Wrap}, bar...),
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "route-error"}
		}})
	return kit.Page{Title: title, Back: f.leave, Unsaved: f.changed, TestID: "route-form",
		Actions: []core.Node{ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "route-save"}},
		Body: core.Group{core.VStack(ui.FillRest,
			core.VStack(core.Style{Gap: 14, FlexShrink: core.NoShrink, Padding: core.All(kit.Gutter), MaxWidth: core.Pt(880), Width: core.Pct(100)}, head...),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if f.chained.Get() {
					return f.chain(cx)
				}
				return f.json(cx)
			})), f.discard},
	}.Screen(cx)
}

func (f *flowForm) json(cx *core.Scope) core.Node {
	return core.VStack(ui.FillRest,
		uieditor.Editor{Value: f.text.Get, OnChange: f.text.Set, Language: "json", Label: "JSON", SoftWrap: true, TestID: "route-json", Style: ui.FillRest, Diagnostics: func() []editorbase.Diagnostic {
			p := f.flaw()
			if !p.syntax {
				return nil
			}
			end := p.at
			end.Column++
			return []editorbase.Diagnostic{{Range: editorbase.Range{Start: p.at, End: end}, Severity: editorbase.SeverityError, Message: p.text}}
		}},
		core.View{Style: core.Style{Padding: core.Symmetric(8, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink}, Children: []core.Node{
			core.Show{When: func() bool { return f.flaw().text != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return f.flaw().text }, Role: core.RoleAlert, TestID: "flow-error", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
			}, Else: func(cx *core.Scope) core.Node { return ui.Link{Text: locales.FlowReference(cx), Href: flowReference} }}}})
}

// chain has the fields of each model, in the order they are asked.
func (f *flowForm) chain(cx *core.Scope) core.Node {
	return kit.Scroll(
		core.VStack(core.Style{Gap: 12}, core.Each(f.links.Get, func(l link) int { return l.key }, f.model)),
		ui.Button{Text: locales.AddFallback(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Style: core.Style{AlignSelf: core.AlignStart}, TestID: "add-model", OnPress: func() {
			f.links.Set(append(slices.Clone(f.links.GetUntracked()), f.link(fresh)))
		}})
}

func (f *flowForm) model(cx *core.Scope, item func() link, index func() int) core.Node {
	key := core.Untracked(cx, item).key
	set := func(change func(l *link)) {
		links := slices.Clone(f.links.GetUntracked())
		if i := slices.IndexFunc(links, func(l link) bool { return l.key == key }); i >= 0 {
			change(&links[i])
			f.links.Set(links)
		}
	}
	move := func(by int) func() {
		return func() {
			links := slices.Clone(f.links.GetUntracked())
			i := slices.IndexFunc(links, func(l link) bool { return l.key == key })
			if j := i + by; i >= 0 && j >= 0 && j < len(links) {
				links[i], links[j] = links[j], links[i]
				f.links.Set(links)
			}
		}
	}
	name := func() string { return locales.ModelN(cx, index()+1) }
	of := func(what string) func() string { return func() string { return locales.PartOf(cx, what, index()+1) } }
	entry := func(label, id string, value func(link) string, put func(*link, string), bad func(link) bool, rule string, in ui.Input) core.Node {
		in.LabelFunc, in.TestID, in.Value = of(label), id+"-"+strconv.Itoa(key), func() string { return value(item()) }
		in.OnChange = func(s string) { set(func(l *link) { put(l, s) }) }
		in.NoAutoCorrect, in.AutoCapitalize = true, core.AutoCapitalizeNone
		in.Invalid = func() bool { return bad(item()) }
		return kit.Field{Label: label, Control: in, Invalid: in.Invalid, Rule: rule}
	}
	providers := func() []ui.Option[string] {
		var options []ui.Option[string]
		for _, p := range f.providers(nil) {
			options = append(options, ui.Option[string]{Value: p.Slug, Label: p.Name})
		}
		if now := item().provider; now != "" && !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == now }) {
			options = append(options, ui.Option[string]{Value: now, Label: now})
		}
		return options
	}
	// Two beside each other, one under the other on a phone.
	pair := func(least core.Points, a, b core.Node) core.Node {
		share := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(least), MinWidth: core.Pt(0)}
		return core.HStack(core.Style{Gap: 12, Wrap: core.Wrap, AlignItems: core.AlignStart}, core.VStack(share, a), core.VStack(share, b))
	}
	never := func(link) bool { return false }
	button := func(icon func() *core.SVG, label func(cx *core.Scope, name string) string, id string, disabled func() bool, press func()) core.Node {
		return ui.IconButton{Icon: icon, LabelFunc: func() string { return label(cx, name()) }, Size: 28, Disabled: disabled, OnPress: press, TestID: id + "-" + strconv.Itoa(key)}
	}
	return core.View{Role: core.RoleGroup, LabelFunc: name, TestID: "model-" + strconv.Itoa(key), Style: core.Style{Gap: 12, Padding: core.All(12), BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusCard}, Children: []core.Node{
		core.HStack(core.Style{Gap: 4}, core.Text{ContentFunc: name, Style: ui.TypeTitle}, core.Spacer(),
			button(lucide.ArrowUp, locales.MoveUp, "up", func() bool { return index() == 0 }, move(-1)),
			button(lucide.ArrowDown, locales.MoveDown, "down", func() bool { return index() == len(f.links.Get())-1 }, move(1)),
			button(lucide.X, locales.RemoveModel, "remove", func() bool { return len(f.links.Get()) == 1 }, func() {
				f.links.Set(slices.DeleteFunc(slices.Clone(f.links.GetUntracked()), func(l link) bool { return l.key == key }))
			})),
		pair(230,
			kit.Field{Label: locales.Provider(cx), Control: ui.Select[string]{LabelFunc: of(locales.Provider(cx)), Placeholder: locales.ChooseProvider(cx), Value: func() string { return item().provider }, OnChange: func(s string) { set(func(l *link) { l.provider = s }) }, OptionsFunc: providers, Searchable: true, SearchPlaceholder: locales.Provider(cx), Style: full, TestID: "provider-" + strconv.Itoa(key)}},
			entry(locales.Model(cx), "name", func(l link) string { return l.model }, func(l *link, s string) { l.model = s }, never, "", ui.Input{Placeholder: "gpt-5-mini"})),
		pair(120,
			entry(locales.Timeout(cx), "timeout", func(l link) string { return l.timeout }, func(l *link, s string) { l.timeout = s }, func(l link) bool { _, ok := secondsOf(l.timeout); return !ok }, locales.TimeoutRule(cx), ui.Input{KeyboardType: core.KeyboardDecimal}),
			entry(locales.Retries(cx), "retries", func(l link) string { return l.retries }, func(l *link, s string) { l.retries = s }, func(l link) bool { n, ok := input.Number(l.retries); return !ok || n < 0 }, locales.RetriesRule(cx), ui.Input{KeyboardType: core.KeyboardNumber})),
	}}
}
