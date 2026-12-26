package pages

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

// offered is a kind of binding the form makes. list returns what the account has of it, for a kind that leads to something there.
type offered struct {
	kind    BindingKind
	example string
	list    func(ctx context.Context, s *service) ([]choice, error)
}

// choice is something to bind to.
type choice struct {
	label string
	to    place
}

// place is the part of a Binding that a choice decides.
type place struct{ target, jurisdiction string }

// choices are what the account has of kind.
type choices struct {
	kind BindingKind
	all  []choice
}

var offers = []offered{
	{KVNamespace, "CACHE", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(kv.NewClient(s.Session).Namespaces(ctx, s.AccountID))(func(n kv.Namespace) choice { return choice{n.Title, place{target: n.ID}} })
	}},
	{D1Database, "DB", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(d1.NewClient(s.Session).List(ctx, s.AccountID))(func(d d1.Database) choice { return choice{d.Name, place{target: d.ID}} })
	}},
	{R2Bucket, "BUCKET", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(r2.NewClient(s.Session).Buckets(ctx, s.AccountID))(func(b r2.Bucket) choice {
			label := b.Name
			if b.Jurisdiction != "" {
				label += " (" + b.Jurisdiction + ")"
			}
			return choice{label, place{b.Name, b.Jurisdiction}}
		})
	}},
	{Queue, "QUEUE", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(queues.NewClient(s.Session).List(ctx, s.AccountID))(func(q queues.Queue) choice { return choice{q.Name, place{target: q.Name}} })
	}},
	{Service, "AUTH", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(workers.NewClient(s.Session).List(ctx, s.AccountID))(func(w workers.Script) choice { return choice{w.Name, place{target: w.Name}} })
	}},
	{DurableObject, "ROOMS", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(durableobjects.NewClient(s.Session).Namespaces(ctx, s.AccountID))(func(n durableobjects.Namespace) choice {
			if n.Script == "" || n.Class == "" {
				// Its Worker is gone, and nothing answers there.
				return choice{}
			}
			return choice{n.Class + " · " + n.Script, place{target: n.ID}}
		})
	}},
	{VectorizeIndex, "INDEX", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(vectorize.NewClient(s.Session).Indexes(ctx, s.AccountID))(func(i vectorize.Index) choice { return choice{i.Name, place{target: i.Name}} })
	}},
	{Hyperdrive, "HYPERDRIVE", func(ctx context.Context, s *service) ([]choice, error) {
		return choose(hyperdrive.NewClient(s.Session).List(ctx, s.AccountID))(func(c hyperdrive.Config) choice { return choice{c.Name, place{target: c.ID}} })
	}},
	{kind: AnalyticsEngine, example: "EVENTS"},
	{kind: AI, example: "AI"},
}

// choose makes choices of a list and its error. What of returns without a label is not one.
func choose[T any](all []T, err error) func(of func(T) choice) ([]choice, error) {
	return func(of func(T) choice) ([]choice, error) {
		list := []choice{}
		for _, one := range all {
			if c := of(one); c.label != "" {
				list = append(list, c)
			}
		}
		return list, err
	}
}

func offerOf(kind BindingKind) offered {
	if i := slices.IndexFunc(offers, func(o offered) bool { return o.kind == kind }); i >= 0 {
		return offers[i]
	}
	return offered{kind: kind}
}

func kindText(cx *core.Scope, kind BindingKind) string {
	switch kind {
	case KVNamespace:
		return locales.TypeKv(cx)
	case D1Database:
		return locales.TypeD1(cx)
	case R2Bucket:
		return locales.TypeR2(cx)
	case Queue:
		return locales.TypeQueue(cx)
	case Service:
		return locales.TypeService(cx)
	case DurableObject:
		return locales.TypeDurableObject(cx)
	case VectorizeIndex:
		return locales.TypeVectorize(cx)
	case Hyperdrive:
		return locales.TypeHyperdrive(cx)
	case AnalyticsEngine:
		return locales.TypeAnalytics(cx)
	case AI:
		return locales.TypeAi(cx)
	case Browser:
		return locales.TypeBrowser(cx)
	case Certificate:
		return locales.TypeCertificate(cx)
	}
	return string(kind)
}

// byID reports whether a Binding of kind has an ID for its Target rather than a name.
func byID(kind BindingKind) bool {
	switch kind {
	case KVNamespace, D1Database, DurableObject, Hyperdrive, Certificate:
		return true
	}
	return false
}

// functionsForm is the dialogs of an environment's bindings and of how its Functions run.
type functionsForm struct {
	*projectPage
	cx     *core.Scope
	config func() Config

	// One dialog shows binding.
	showing *core.Signal[bool]
	binding *core.Signal[Binding]

	// Another makes one, or changes old when that has a name.
	editing          *core.Signal[bool]
	old              *core.Signal[Binding]
	kind             *core.Signal[BindingKind]
	name, entrypoint *core.Signal[string]
	to               *core.Signal[place]
	choices          *core.Resource[choices]
	// opening counts the times the form opened, each of which lists what the account has anew.
	opening *core.Signal[int]

	running *core.Signal[bool]
	// was is what the runtime's dialog opened with. What still equals it is not sent.
	was                     *core.Signal[Runtime]
	latest, smart, failOpen *core.Signal[bool]
	date, flags, limit      *core.Signal[string]
}

func newFunctionsForm(p *projectPage, cx *core.Scope, config func() Config) *functionsForm {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	flag := func() *core.Signal[bool] { return core.NewSignal(cx, false) }
	f := &functionsForm{projectPage: p, cx: cx, config: config, showing: flag(), binding: core.NewSignal(cx, Binding{}), editing: flag(), old: core.NewSignal(cx, Binding{}), kind: core.NewSignal(cx, offers[0].kind), name: text(), entrypoint: text(),
		to: core.NewSignal(cx, place{}), opening: core.NewSignal(cx, 0), running: flag(), was: core.NewSignalFunc(cx, Runtime{}, nil), latest: flag(), smart: flag(), failOpen: flag(), date: text(), flags: text(), limit: text()}
	type wanted struct {
		kind    BindingKind
		opening int
	}
	f.choices = core.NewResource(cx, func() (wanted, bool) {
		w := wanted{f.kind.Get(), f.opening.Get()}
		return w, f.editing.Get() && offerOf(w.kind).list != nil
	}, func(ctx context.Context, w wanted, _ core.ResourceInfo) (choices, error) {
		all, err := offerOf(w.kind).list(ctx, p.service)
		return choices{w.kind, all}, err
	})
	return f
}

// environments picks the environment that the variables' and the Functions' tabs show.
func (p *projectPage) environments(cx *core.Scope, id string) core.Node {
	return ui.Tabs[Environment]{Label: locales.Environment(cx), Value: p.variable.env.Get, OnChange: p.variable.env.Set, TestID: id,
		Options: []ui.Option[Environment]{{Value: Production, Label: locales.Production(cx)}, {Value: Preview, Label: locales.Preview(cx)}}}
}

func (p *projectPage) functionsTab(cx *core.Scope, get func() Project) core.Node {
	config := func() Config { return get().Configs[p.variable.env.Get()] }
	f := newFunctionsForm(p, cx, config)
	file := core.NewMemo(cx, func() bool { return config().FromFile })
	return core.VStack(ui.FillRest, kit.Bar(p.environments(cx, "functions-environment")),
		kit.Scroll(
			core.Show{When: file.Get, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.FromFile(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "from-file"}
			}},
			ui.FormSection{Title: locales.Bindings(cx), TestID: "bindings", Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node { return f.rows(cx, config().Bindings) }),
				core.Show{When: func() bool { return !file.Get() }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.AddBinding(cx), Variant: ui.FormRowAccent, OnPress: func() { f.edit(Binding{Kind: offers[0].kind}) }, TestID: "add-binding"}
				}},
			}},
			ui.FormSection{Title: locales.Runtime(cx), TestID: "runtime", Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node { return f.runtime(cx, file.Get()) }),
			}},
		),
		core.Dynamic(func(cx *core.Scope) core.Node { return f.info(cx, f.binding.Get(), file.Get()) }), f.form(cx), f.runtimeDialog(cx))
}

// rows are the bindings, each of which opens its dialog.
func (f *functionsForm) rows(cx *core.Scope, all []Binding) core.Node {
	if len(all) == 0 && f.config().FromFile {
		return ui.FormRow{Title: locales.None(cx), TestID: "no-bindings"}
	}
	rows := make(core.Group, len(all))
	for i, b := range all {
		row := ui.FormRow{Title: b.Name, TitleMaxLines: 1, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Detail: kindText(cx, b.Kind), TestID: "binding-" + b.Name, OnPress: func() {
			f.binding.Set(b)
			f.showing.Set(true)
		}}
		if b.Target != "" {
			row.Value = func() string { return b.Target }
		}
		rows[i] = kit.Row(row)
	}
	return rows
}

// info shows b whole, with what can be done to it.
func (f *functionsForm) info(cx *core.Scope, b Binding, fromFile bool) core.Node {
	var rows []core.Node
	about := func(label, value string) {
		if value != "" {
			rows = append(rows, detail(label, detailCode(func() string { return value }), kit.CopyButton(cx, label, func() string { return value })))
		}
	}
	if byID(b.Kind) {
		about(locales.Id(cx), b.Target)
	} else {
		about(locales.Name(cx), b.Target)
	}
	about(locales.Jurisdiction(cx), b.Jurisdiction)
	about(locales.Entrypoint(cx), b.Entrypoint)
	info := kit.Info{Open: f.showing, Title: b.Name, Text: kindText(cx, b.Kind), TestID: "binding"}
	if len(rows) > 0 {
		info.Children = []core.Node{ui.FormSection{Children: rows}}
	}
	if fromFile {
		return info
	}
	actions := []core.Node{ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "binding-delete", OnPress: func() {
		f.showing.Set(false)
		f.delete(b)
	}}}
	if o := offerOf(b.Kind); o.list != nil || o.kind == AnalyticsEngine {
		actions = append(actions, ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "binding-edit", OnPress: func() {
			f.showing.Set(false)
			f.edit(b)
		}})
	}
	info.Danger = core.HStack(core.Style{Gap: 8}, actions...)
	return info
}

func (f *functionsForm) delete(b Binding) {
	env, explain := f.variable.env.GetUntracked(), f.explainer(b.Name)
	f.confirm.Ask(locales.DeleteVariableTitle(f.cx, b.Name), locales.DeleteVariableText(f.cx), kit.DeleteLabel(f.cx),
		func(ctx context.Context) error {
			return explain(f.client.DeleteBinding(ctx, f.AccountID, f.projectPage.name, env, b.Name))
		},
		func() {
			kit.Notify(f.projectPage.cx, locales.VariableDeleted(f.projectPage.cx))
			f.project.Refetch()
		})
}

// explainer returns what puts the package's own errors in the user's words, for a goroutine of its own. name is the binding's that changes.
func (f *functionsForm) explainer(name string) func(error) error {
	words := map[error]error{ErrFromFile: errors.New(locales.FromFile(f.cx)), ErrBindingExists: errors.New(locales.VariableExists(f.cx, name)), ErrLimitKept: errors.New(locales.LimitKept(f.cx))}
	return func(err error) error {
		for known, said := range words {
			if errors.Is(err, known) {
				return said
			}
		}
		return err
	}
}

// edit opens the form with b, a new one while it has no name.
func (f *functionsForm) edit(b Binding) {
	f.old.Set(b)
	f.kind.Set(b.Kind)
	f.name.Set(b.Name)
	f.entrypoint.Set(b.Entrypoint)
	f.to.Set(place{b.Target, b.Jurisdiction})
	f.opening.Update(func(n int) int { return n + 1 })
	f.editing.Set(true)
}

// filled is the binding the form says.
func (f *functionsForm) filled() Binding {
	to, old := f.to.Get(), f.old.Get()
	b := Binding{Name: strings.TrimSpace(f.name.Get()), Kind: f.kind.Get(), Target: strings.TrimSpace(to.target)}
	switch b.Kind {
	case R2Bucket:
		b.Jurisdiction = strings.TrimSpace(to.jurisdiction)
	case Service:
		b.Entrypoint = strings.TrimSpace(f.entrypoint.Get())
		if b.Target == old.Target {
			b.Environment = old.Environment
		}
	}
	return b
}

// form is the dialog that adds a binding or changes one. A binding keeps its name and its kind, as the code reads it by them.
func (f *functionsForm) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		fresh := old.Name == ""
		title, fields := old.Name, []core.Node{}
		if fresh {
			title = locales.AddBinding(cx)
			options := make([]ui.Option[BindingKind], len(offers))
			for i, o := range offers {
				options[i] = ui.Option[BindingKind]{Value: o.kind, Label: kindText(cx, o.kind), TestID: "kind-" + string(o.kind)}
			}
			fields = append(fields,
				kit.Field{Label: locales.Type(cx), Control: ui.Select[BindingKind]{Label: locales.Type(cx), Options: options, Value: f.kind.Get, TestID: "binding-kind", Style: core.Style{Width: core.Pct(100)}, OnChange: func(kind BindingKind) {
					f.kind.Set(kind)
					f.to.Set(place{})
				}}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					return kit.TextField(locales.Name(cx), f.name, ui.Input{Placeholder: offerOf(f.kind.Get()).example, TestID: "binding-name", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}})
				}))
		}
		fields = append(fields, core.Dynamic(func(cx *core.Scope) core.Node { return f.content(cx, offerOf(f.kind.Get())) }))
		return kit.Form{Open: f.editing, Title: title, TestID: "binding-form", Fields: fields, Reload: f.project.Refetch,
			Valid: func() bool {
				b := f.filled()
				return b.Name != "" && b != old && (b.Target != "" || b.Kind == AI)
			},
			Submit: func() func(ctx context.Context) error {
				b, env := core.Untracked(cx, f.filled), f.variable.env.GetUntracked()
				explain := f.explainer(b.Name)
				return func(ctx context.Context) error {
					if fresh {
						return explain(f.client.AddBinding(ctx, f.AccountID, f.projectPage.name, env, b))
					}
					return explain(f.client.SetBinding(ctx, f.AccountID, f.projectPage.name, env, b))
				}
			},
			Done: f.saved}
	})
}

func (f *functionsForm) saved() {
	kit.Notify(f.projectPage.cx, locales.VariableSaved(f.projectPage.cx))
	f.project.Refetch()
}

// content is the fields of what a binding leads to.
func (f *functionsForm) content(cx *core.Scope, o offered) core.Node {
	switch {
	case o.kind == Service:
		return core.VStack(core.Style{Gap: 14}, f.chooser(cx, o),
			kit.TextField(locales.Entrypoint(cx), f.entrypoint, ui.Input{Placeholder: "default", TestID: "binding-entrypoint", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}))
	case o.list != nil:
		return f.chooser(cx, o)
	case o.kind == AnalyticsEngine:
		return f.typed(locales.Dataset(cx), "api_events", "binding-target", func(p *place) *string { return &p.target })
	}
	return nil
}

// typed is a field for a part of what the binding leads to.
func (f *functionsForm) typed(label, placeholder, id string, part func(*place) *string) core.Node {
	return kit.Field{Label: label, Control: ui.Input{Label: label, Placeholder: placeholder, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id, Style: core.Style{FontFamily: ui.Mono, FontSize: 12},
		Value: func() string { to := f.to.Get(); return *part(&to) },
		OnChange: func(text string) {
			to := f.to.GetUntracked()
			*part(&to) = text
			f.to.Set(to)
		}}}
}

// chooser picks what the account has of a kind, or takes it typed where the list does not come, as for a token that may not read it.
func (f *functionsForm) chooser(cx *core.Scope, o offered) core.Node {
	label := kindText(cx, o.kind)
	return core.Show{When: func() bool { return f.choices.Err() != nil && !f.choices.Loading() },
		Then: func(cx *core.Scope) core.Node {
			name := label
			if byID(o.kind) {
				name += " " + locales.Id(cx)
			}
			fields := []core.Node{f.typed(name, "", "binding-target", func(p *place) *string { return &p.target })}
			if o.kind == R2Bucket {
				fields = append(fields, f.typed(locales.Jurisdiction(cx), "eu", "binding-jurisdiction", func(p *place) *string { return &p.jurisdiction }))
			}
			fields = append(fields, core.Text{TestID: "no-list", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
				if err := f.choices.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}})
			return core.VStack(core.Style{Gap: 14}, fields...)
		},
		Else: func(cx *core.Scope) core.Node {
			loaded := func() bool { c, ok := f.choices.Get(); return ok && c.kind == o.kind && !f.choices.Loading() }
			options := func() []ui.Option[place] {
				var list []ui.Option[place]
				if c, ok := f.choices.Get(); ok && c.kind == o.kind {
					for _, one := range c.all {
						list = append(list, ui.Option[place]{Value: one.to, Label: one.label})
					}
				}
				// What it leads to now stays one of them, though the list lacks it.
				if now := f.to.Get(); now.target != "" && !slices.ContainsFunc(list, func(o ui.Option[place]) bool { return o.Value == now }) {
					list = append(list, ui.Option[place]{Value: now, Label: now.target})
				}
				return list
			}
			return kit.Field{Label: label, Control: ui.Select[place]{Label: label, OptionsFunc: options, Value: f.to.Get, OnChange: f.to.Set, Style: core.Style{Width: core.Pct(100)}, TestID: "binding-target",
				Searchable: true, SearchPlaceholder: locales.Find(cx), Empty: locales.NoMatch(cx), Disabled: func() bool { return len(options()) == 0 },
				PlaceholderFunc: func() string {
					switch {
					case !loaded():
						return locales.Loading(cx)
					case len(options()) == 0:
						return locales.NoneHere(cx)
					}
					return locales.Choose(cx)
				}}}
		}}
}

func failText(cx *core.Scope, open bool) string {
	if open {
		return locales.FailOpen(cx)
	}
	return locales.FailClosed(cx)
}

// runtime is how the Functions run, in rows that open the dialog unless a file sets them.
func (f *functionsForm) runtime(cx *core.Scope, fromFile bool) core.Node {
	row := func(title, id string, value func(Runtime) string) core.Node {
		r := ui.FormRow{Title: title, TestID: id, Value: func() string {
			if v := value(f.config().Runtime); v != "" {
				return v
			}
			return locales.None(cx)
		}}
		if !fromFile {
			r.OnPress = f.run
			r = kit.Row(r)
		}
		return r
	}
	return core.Group{
		row(locales.CompatibilityDate(cx), "compatibility-date", func(r Runtime) string {
			if r.LatestDate {
				return locales.LatestDate(cx)
			}
			return r.CompatibilityDate
		}),
		row(locales.CompatibilityFlags(cx), "compatibility-flags", func(r Runtime) string { return strings.Join(r.CompatibilityFlags, ", ") }),
		row(locales.SmartPlacement(cx), "placement", func(r Runtime) string {
			if r.Placement != "" && r.Placement != smartPlacement {
				return r.Placement
			}
			return onOff(cx, r.Placement != "")
		}),
		row(locales.CpuLimit(cx), "cpu-limit", func(r Runtime) string {
			if r.CPULimit == 0 {
				return locales.PlanLimit(cx)
			}
			return kit.Count(cx, float64(r.CPULimit.Milliseconds())) + " ms"
		}),
		row(locales.DailyLimit(cx), "daily-limit", func(r Runtime) string { return failText(cx, r.FailOpen) }),
	}
}

// run opens the runtime's dialog.
func (f *functionsForm) run() {
	was := core.Untracked(f.cx, f.config).Runtime
	f.was.Set(was)
	f.latest.Set(was.LatestDate)
	f.date.Set(was.CompatibilityDate)
	f.flags.Set(strings.Join(was.CompatibilityFlags, "\n"))
	f.smart.Set(was.Placement == smartPlacement)
	f.failOpen.Set(was.FailOpen)
	f.limit.Set("")
	if was.CPULimit > 0 {
		f.limit.Set(strconv.FormatInt(was.CPULimit.Milliseconds(), 10))
	}
	f.running.Set(true)
}

// change is what the fields say other than was, and whether the date and the limit can be.
func (f *functionsForm) change() (to RuntimeChange, date, limit bool) {
	was := f.was.Get()
	date, limit = true, true
	latest := f.latest.Get()
	if latest != was.LatestDate {
		to.LatestDate = &latest
	}
	if d := strings.TrimSpace(f.date.Get()); !latest && (d != was.CompatibilityDate || latest != was.LatestDate) {
		at, err := time.Parse(time.DateOnly, d)
		date = err == nil && !at.After(time.Now().UTC())
		to.CompatibilityDate = &d
	}
	if flags := strings.FieldsFunc(f.flags.Get(), func(r rune) bool { return strings.ContainsRune(", \t\r\n", r) }); !slices.Equal(flags, was.CompatibilityFlags) {
		to.CompatibilityFlags = &flags
	}
	if smart := f.smart.Get(); smart != (was.Placement == smartPlacement) {
		to.SmartPlacement = &smart
	}
	if open := f.failOpen.Get(); open != was.FailOpen {
		to.FailOpen = &open
	}
	ms := 0
	if text := strings.TrimSpace(f.limit.Get()); text != "" {
		n, err := strconv.Atoi(text)
		ms, limit = n, err == nil && n > 0 && n <= int(MaxCPULimit.Milliseconds())
	}
	if cpu := time.Duration(ms) * time.Millisecond; cpu != was.CPULimit {
		to.CPULimit = &cpu
	}
	return to, date, limit
}

func (f *functionsForm) runtimeDialog(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	limit := kit.TextField(locales.CpuLimitMs(cx), f.limit, ui.Input{Placeholder: "30000", KeyboardType: core.KeyboardNumber, TestID: "runtime-limit", Style: mono, Invalid: func() bool { _, _, ok := f.change(); return !ok }})
	limit.Rule = locales.LimitRule(cx, kit.Count(cx, float64(MaxCPULimit.Milliseconds())))
	fails := []ui.Option[bool]{{Value: true, Label: failText(cx, true), TestID: "fail-open"}, {Value: false, Label: failText(cx, false), TestID: "fail-closed"}}
	return kit.Form{Open: f.running, Title: locales.Runtime(cx), TestID: "runtime-form", Reload: f.project.Refetch,
		Fields: []core.Node{scrolled(cx,
			// The dashboard has the newest date for previews alone.
			core.Show{When: func() bool { return f.variable.env.Get() == Preview || f.was.Get().LatestDate }, Then: func(cx *core.Scope) core.Node {
				return switched(locales.LatestDate(cx), f.latest, "runtime-latest")
			}},
			core.Show{When: func() bool { return !f.latest.Get() }, Then: func(cx *core.Scope) core.Node {
				date := kit.TextField(locales.CompatibilityDate(cx), f.date, ui.Input{Placeholder: "2026-01-31", TestID: "runtime-date", Style: mono, Invalid: func() bool { _, ok, _ := f.change(); return !ok }})
				date.Rule = locales.DateRule(cx)
				return date
			}},
			kit.TextField(locales.CompatibilityFlags(cx), f.flags, ui.Input{Multiline: true, Placeholder: "nodejs_compat", TestID: "runtime-flags", Style: mono.Merge(core.Style{MinHeight: core.Pt(64), MaxHeight: core.Pt(140)})}),
			switched(locales.SmartPlacement(cx), f.smart, "runtime-smart"),
			limit,
			kit.Field{Label: locales.DailyLimit(cx), Control: ui.Select[bool]{Label: locales.DailyLimit(cx), Options: fails, Value: f.failOpen.Get, OnChange: f.failOpen.Set, TestID: "runtime-fail", Style: core.Style{Width: core.Pct(100)}}},
		)},
		Unsaved: func() bool { to, _, _ := f.change(); return to != RuntimeChange{} },
		Valid: func() bool {
			to, date, limit := f.change()
			return date && limit && to != RuntimeChange{}
		},
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(cx, func() RuntimeChange { to, _, _ := f.change(); return to })
			env, explain := f.variable.env.GetUntracked(), f.explainer("")
			return func(ctx context.Context) error {
				return explain(f.client.SetRuntime(ctx, f.AccountID, f.projectPage.name, env, to))
			}
		},
		Done: f.saved}
}
