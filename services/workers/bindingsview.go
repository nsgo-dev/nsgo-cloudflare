package workers

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
)

// bindingPart is the script's bindings, and the dialogs that show, add, change and delete one.
type bindingPart struct {
	*scriptPage
	env *envForm
	// One dialog shows binding.
	showing *core.Signal[bool]
	binding *core.Signal[Binding]

	// The other makes one, or changes old when that has a name.
	editing *core.Signal[bool]
	old     *core.Signal[Binding]
	typ     *core.Signal[string]
	name    *core.Signal[string]
	// text is a variable's or a dataset's name, value a secret's. to is what the others lead to, in the fields of a Binding that say it.
	text, value, entrypoint *core.Signal[string]
	lines                   *core.Signal[bool]
	to                      *core.Signal[Binding]
	choices                 *core.Resource[choices]
	// opening counts the times the form opened, each of which lists the account's resources anew.
	opening *core.Signal[int]
}

// bindingKind is a type of binding the form makes. list, when set, returns what the account has of it.
type bindingKind struct {
	typ, example string
	list         func(ctx context.Context, p *page) ([]choice, error)
}

// choice is something to bind to.
type choice struct {
	label string
	to    Binding
}

type choices struct {
	typ string
	all []choice
}

var bindingKinds = []bindingKind{
	{typ: "plain_text", example: "API_HOST"},
	{typ: "json", example: "LIMITS"},
	{typ: "secret_text", example: "API_TOKEN"},
	{"kv_namespace", "CACHE", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(kv.NewClient(p.Session).Namespaces(ctx, p.AccountID))(func(n kv.Namespace) choice { return choice{n.Title, Binding{Target: n.ID}} })
	}},
	{"d1", "DB", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(d1.NewClient(p.Session).List(ctx, p.AccountID))(func(d d1.Database) choice { return choice{d.Name, Binding{Target: d.ID}} })
	}},
	{"r2_bucket", "BUCKET", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(r2.NewClient(p.Session).Buckets(ctx, p.AccountID))(func(b r2.Bucket) choice {
			label := b.Name
			if b.Jurisdiction != "" {
				label += " (" + b.Jurisdiction + ")"
			}
			return choice{label, Binding{Target: b.Name, Jurisdiction: b.Jurisdiction}}
		})
	}},
	{"queue", "QUEUE", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(queues.NewClient(p.Session).List(ctx, p.AccountID))(func(q queues.Queue) choice { return choice{q.Name, Binding{Target: q.Name}} })
	}},
	{"service", "AUTH", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(p.client.List(ctx, p.AccountID))(func(s Script) choice { return choice{s.Name, Binding{Target: s.Name}} })
	}},
	{"durable_object_namespace", "ROOMS", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(durableobjects.NewClient(p.Session).Namespaces(ctx, p.AccountID))(func(n durableobjects.Namespace) choice {
			if n.Script == "" || n.Class == "" {
				// Its Worker is gone, and nothing can bind to it.
				return choice{}
			}
			return choice{n.Class + " · " + n.Script, Binding{Target: n.ID, Class: n.Class, Script: n.Script}}
		})
	}},
	{"workflow", "WORKFLOW", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(workflows.NewClient(p.Session).List(ctx, p.AccountID))(func(w workflows.Workflow) choice {
			if w.ScriptDeleted {
				return choice{}
			}
			return choice{w.Name, Binding{Target: w.Name, Class: w.Class, Script: w.Script}}
		})
	}},
	{"vectorize", "INDEX", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(vectorize.NewClient(p.Session).Indexes(ctx, p.AccountID))(func(i vectorize.Index) choice { return choice{i.Name, Binding{Target: i.Name}} })
	}},
	{"hyperdrive", "HYPERDRIVE", func(ctx context.Context, p *page) ([]choice, error) {
		return choose(hyperdrive.NewClient(p.Session).List(ctx, p.AccountID))(func(c hyperdrive.Config) choice { return choice{c.Name, Binding{Target: c.ID}} })
	}},
	{typ: "analytics_engine", example: "EVENTS"},
	{typ: "ai", example: "AI"},
	{typ: "browser", example: "BROWSER"},
	{typ: "images", example: "IMAGES"},
	{typ: "version_metadata", example: "CF_VERSION_METADATA"},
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

func kindOf(typ string) bindingKind {
	if i := slices.IndexFunc(bindingKinds, func(k bindingKind) bool { return k.typ == typ }); i >= 0 {
		return bindingKinds[i]
	}
	return bindingKind{typ: typ}
}

func newBindingPart(s *scriptPage, cx *core.Scope) *bindingPart {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	p := &bindingPart{scriptPage: s, env: newEnvForm(s, cx), showing: core.NewSignal(cx, false), binding: core.NewSignal(cx, Binding{}), editing: core.NewSignal(cx, false), old: core.NewSignal(cx, Binding{}), typ: core.NewSignal(cx, bindingKinds[0].typ),
		name: text(), text: text(), value: text(), entrypoint: text(), lines: core.NewSignal(cx, false), to: core.NewSignal(cx, Binding{}), opening: core.NewSignal(cx, 0)}
	type wanted struct {
		typ     string
		opening int
	}
	p.choices = core.NewResource(cx, func() (wanted, bool) {
		w := wanted{p.typ.Get(), p.opening.Get()}
		return w, p.editing.Get() && kindOf(w.typ).list != nil
	}, func(ctx context.Context, w wanted, _ core.ResourceInfo) (choices, error) {
		all, err := kindOf(w.typ).list(ctx, s.page)
		return choices{w.typ, all}, err
	})
	// The value goes with the dialog.
	cx.Effect(func() {
		if !p.editing.Get() {
			p.value.Set("")
		}
	})
	return p
}

// section lists the bindings, over a row that adds one.
func (p *bindingPart) section(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Bindings(cx), TestID: "bindings", Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			v, _ := p.settings.Get()
			return bindingRows(cx, v.Bindings, func(b Binding) {
				p.binding.Set(b)
				p.showing.Set(true)
			})
		}),
		ui.FormRow{Title: locales.AddBinding(cx), Variant: ui.FormRowAccent, OnPress: func() { p.edit(Binding{Type: bindingKinds[0].typ}) }, TestID: "add-binding"},
		ui.FormRow{Title: locales.ImportEnv(cx), Variant: ui.FormRowAccent, OnPress: func() { p.env.open.Set(true) }, TestID: "import-env"},
	}}
}

// edit opens the form with b, a new one while it has no name.
func (p *bindingPart) edit(b Binding) {
	p.old.Set(b)
	p.typ.Set(b.Type)
	p.name.Set(b.Name)
	p.text.Set(b.Target)
	p.value.Set("")
	p.lines.Set(false)
	p.entrypoint.Set(b.Entrypoint)
	p.to.Set(p.place(b))
	p.opening.Update(func(n int) int { return n + 1 })
	p.editing.Set(true)
}

// place is what of b says where it leads, as a choice has it.
func (p *bindingPart) place(b Binding) Binding {
	to := Binding{Target: b.Target, Class: b.Class, Script: b.Script, Jurisdiction: b.Jurisdiction}
	if to.Class != "" && to.Script == "" {
		to.Script = p.scriptPage.name
	}
	return to
}

func (p *bindingPart) dialogs(cx *core.Scope) core.Node {
	return core.Group{core.Dynamic(func(cx *core.Scope) core.Node { return p.info(cx, p.binding.Get()) }), p.form(cx), p.env.dialog(cx)}
}

// info shows b whole, with what can be done to it.
func (p *bindingPart) info(cx *core.Scope, b Binding) core.Node {
	var children []core.Node
	if b.Target != "" {
		children = append(children, core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
			core.Text{Content: b.Target, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			kit.CopyButton(cx, b.Name, func() string { return b.Target })))
	}
	class := b.Class
	if class == b.Target {
		class = ""
	}
	if rows := about([2]string{locales.Class(cx), class}, [2]string{locales.Worker(cx), b.Script}, [2]string{locales.Entrypoint(cx), b.Entrypoint}, [2]string{locales.Jurisdiction(cx), b.Jurisdiction}); len(rows) > 0 {
		children = append(children, ui.FormSection{Children: rows})
	}
	var actions []core.Node
	if b.Type != "assets" {
		// The files' binding comes and goes with them.
		actions = append(actions, ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "binding-delete", OnPress: func() {
			p.showing.Set(false)
			p.delete(b)
		}})
	}
	if b.Type == "secret_text" || b.Settable() && len(bindingFields[b.Type]) > 0 {
		actions = append(actions, ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "binding-edit", OnPress: func() {
			p.showing.Set(false)
			p.edit(b)
		}})
	}
	info := kit.Info{Open: p.showing, Title: b.Name, Text: typeName(cx, b.Type), TestID: "binding", Children: []core.Node{scrolled(children...)}}
	if len(actions) > 0 {
		info.Danger = core.HStack(core.Style{Gap: 8}, actions...)
	}
	return info
}

func (p *bindingPart) delete(b Binding) {
	text := locales.DeleteBindingText(p.cx)
	if b.Secret() || b.Type == "plain_text" || b.Type == "json" {
		text = locales.DeleteSecretText(p.cx)
	}
	p.cx.Untrack(func() {
		if newest := p.newest(); newest.Percentage > 0 && newest.Percentage < 100 {
			text += "\n" + locales.NewestNote(p.cx, p.versionName(newest.VersionID))
		}
	})
	explain := p.explainer()
	p.confirm.Ask(locales.DeleteSecretTitle(p.cx, b.Name), text, kit.DeleteLabel(p.cx), func(ctx context.Context) error {
		if b.Secret() {
			return explain(p.client.DeleteSecret(ctx, p.AccountID, p.scriptPage.name, b.Name))
		}
		return explain(p.client.DeleteBinding(ctx, p.AccountID, p.scriptPage.name, b.Name))
	}, func() {
		kit.Notify(p.page.cx, locales.BindingDeleted(p.cx))
		p.changed()
	})
}

// explainer returns what puts a failed change of the script's settings in the user's words, for a goroutine of its own.
func (s *scriptPage) explainer() func(error) error {
	stale, dropped := errors.New(locales.NewestFirst(s.cx)), locales.Dropped(s.cx)
	return func(err error) error {
		if d, ok := errors.AsType[*DroppedError](err); ok {
			// The change was made, and the page has to show what it left.
			s.cx.Post(s.changed)
			return errors.New(dropped + " " + strings.Join(d.Names, ", "))
		}
		if NotDeployed(err) {
			return stale
		}
		return err
	}
}

// newest is the newest version with its share of the traffic, all of it while the lists do not tell.
func (s *scriptPage) newest() Share {
	if all := s.versions.items(); len(all) > 0 && s.current().ID != "" {
		return Share{all[0].ID, s.share(all[0].ID)}
	}
	return Share{Percentage: 100}
}

// caution is what to know before the script's settings change: a change is made on the newest version, which may not be the one that serves, and Wrangler has settings of its own unless secret.
func (s *scriptPage) caution(cx *core.Scope, wrangler func() bool) core.Node {
	style := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	return core.Group{
		core.Show{When: func() bool { return s.newest().Percentage < 100 }, Then: func(cx *core.Scope) core.Node {
			return core.Text{Style: style, TestID: "newest-note", ContentFunc: func() string {
				newest := s.newest()
				if newest.Percentage == 0 {
					return locales.NewestFirst(cx)
				}
				return locales.NewestNote(cx, s.versionName(newest.VersionID))
			}}
		}},
		core.Show{When: wrangler, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.WranglerNote(cx), Style: style, TestID: "wrangler-note"}
		}},
	}
}

// filled is the binding the form says.
func (p *bindingPart) filled() Binding {
	b := Binding{Name: strings.TrimSpace(p.name.Get()), Type: p.typ.Get()}
	switch {
	case kindOf(b.Type).list != nil:
		to := p.to.Get()
		b.Target, b.Class, b.Script, b.Jurisdiction = strings.TrimSpace(to.Target), strings.TrimSpace(to.Class), strings.TrimSpace(to.Script), to.Jurisdiction
		if b.Type == "service" {
			b.Entrypoint = strings.TrimSpace(p.entrypoint.Get())
		}
		if old := p.old.Get(); b.Target == old.Target {
			b.Environment = old.Environment
		}
	case b.Type == "plain_text":
		b.Target = p.text.Get()
	default:
		b.Target = strings.TrimSpace(p.text.Get())
	}
	return b
}

func (p *bindingPart) valid() bool {
	b := p.filled()
	old := p.old.Get()
	old.Script = p.place(old).Script
	if b.Name == "" || b == old && b.Type != "secret_text" {
		return false
	}
	switch b.Type {
	case "secret_text":
		return p.value.Get() != ""
	case "json":
		return json.Valid([]byte(b.Target))
	case "durable_object_namespace":
		return b.Class != ""
	case "workflow":
		return b.Target != "" && b.Class != ""
	case "plain_text":
		return true
	}
	return b.Target != "" || len(bindingFields[b.Type]) == 0
}

// form is the dialog that adds a binding or changes one. A binding keeps its name and its type, as the code reads it by them.
func (p *bindingPart) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.old.Get()
		fresh := old.Name == ""
		title, fields := locales.EditNamed(cx, old.Name), []core.Node{}
		if fresh {
			title = locales.AddBinding(cx)
			options := make([]ui.Option[string], len(bindingKinds))
			for i, k := range bindingKinds {
				options[i] = ui.Option[string]{Value: k.typ, Label: typeName(cx, k.typ), TestID: "type-" + k.typ}
			}
			fields = append(fields,
				kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Label: locales.Type(cx), Options: options, Value: p.typ.Get, TestID: "binding-type", Style: core.Style{Width: core.Pct(100)}, OnChange: func(typ string) {
					p.typ.Set(typ)
					p.to.Set(Binding{})
				}}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					return kit.TextField(locales.Name(cx), p.name, ui.Input{Placeholder: kindOf(p.typ.Get()).example, TestID: "binding-name", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}})
				}))
		}
		fields = append(fields, core.Dynamic(func(cx *core.Scope) core.Node { return p.content(cx, p.typ.Get()) }),
			p.caution(cx, func() bool { return p.typ.Get() != "secret_text" }))
		return kit.Form{Open: p.editing, Title: title, Action: locales.SaveAndDeploy(cx), TestID: "binding-form", Fields: fields, Valid: p.valid, Reload: p.changed,
			Submit: func() func(ctx context.Context) error {
				b, value := core.Untracked(cx, p.filled), p.value.GetUntracked()
				exists, explain := errors.New(locales.SecretExists(p.cx, b.Name)), p.explainer()
				return func(ctx context.Context) error {
					err := p.save(ctx, b, value, fresh)
					if errors.Is(err, ErrBindingExists) || errors.Is(err, ErrSecretExists) {
						return exists
					}
					return explain(err)
				}
			},
			Done: func() {
				kit.Notify(p.page.cx, locales.BindingSaved(p.cx))
				p.changed()
			}}
	})
}

func (p *bindingPart) save(ctx context.Context, b Binding, secret string, fresh bool) error {
	switch script := p.scriptPage.name; {
	case b.Type == "secret_text" && fresh:
		return p.client.AddSecret(ctx, p.AccountID, script, b.Name, secret)
	case b.Type == "secret_text":
		return p.client.PutSecret(ctx, p.AccountID, script, b.Name, secret)
	case fresh:
		return p.client.AddBindings(ctx, p.AccountID, script, b)
	default:
		return p.client.SetBindings(ctx, p.AccountID, script, b)
	}
}

// content is the fields of what a binding of a type holds or leads to.
func (p *bindingPart) content(cx *core.Scope, typ string) core.Node {
	kind := kindOf(typ)
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	long := mono.Merge(core.Style{MinHeight: core.Pt(96)})
	switch {
	case kind.list != nil:
		fields := []core.Node{p.chooser(cx, kind)}
		if typ == "service" {
			fields = append(fields, kit.TextField(locales.Entrypoint(cx), p.entrypoint, ui.Input{Placeholder: "default", TestID: "binding-entrypoint", Style: mono}))
		}
		return core.VStack(core.Style{Gap: 14}, fields...)
	case typ == "secret_text":
		return core.VStack(core.Style{Gap: 14}, secretValue(cx, p.value, p.lines)...)
	case typ == "plain_text":
		return kit.TextField(locales.Value(cx), p.text, ui.Input{Multiline: true, TestID: "binding-text", Style: long})
	case typ == "json":
		field := kit.TextField("JSON", p.text, ui.Input{Multiline: true, Placeholder: `{"perMinute": 120}`, TestID: "binding-text", Style: long, Invalid: func() bool {
			text := strings.TrimSpace(p.text.Get())
			return text != "" && !json.Valid([]byte(text))
		}})
		field.Rule = locales.NotJson(cx)
		return field
	case typ == "analytics_engine":
		return kit.TextField(locales.Dataset(cx), p.text, ui.Input{Placeholder: "api_events", TestID: "binding-text", Style: mono})
	}
	return nil
}

// chooser picks what the account has of kind, or takes it typed where the list does not come, as for a token that may not read it.
func (p *bindingPart) chooser(cx *core.Scope, kind bindingKind) core.Node {
	label := typeName(cx, kind.typ)
	return core.Show{When: func() bool { return p.choices.Err() != nil && !p.choices.Loading() },
		Then: func(cx *core.Scope) core.Node {
			typed := func(label, id string, part func(*Binding) *string) core.Node {
				return kit.Field{Label: label, Control: ui.Input{Label: label, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id, Style: core.Style{FontFamily: ui.Mono, FontSize: 12},
					Value: func() string { b := p.to.Get(); return *part(&b) },
					OnChange: func(text string) {
						b := p.to.GetUntracked()
						*part(&b) = text
						p.to.Set(b)
					}}}
			}
			target := func(b *Binding) *string { return &b.Target }
			fields := []core.Node{}
			switch kind.typ {
			case "kv_namespace", "d1", "hyperdrive":
				fields = append(fields, typed(label+" "+locales.Id(cx), "binding-target", target))
			case "durable_object_namespace":
			default:
				fields = append(fields, typed(label, "binding-target", target))
			}
			if kind.typ == "durable_object_namespace" || kind.typ == "workflow" {
				fields = append(fields, typed(locales.Class(cx), "binding-class", func(b *Binding) *string { return &b.Class }), typed(locales.Worker(cx), "binding-script", func(b *Binding) *string { return &b.Script }))
			}
			fields = append(fields, core.Text{TestID: "no-list", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
				if err := p.choices.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}})
			return core.VStack(core.Style{Gap: 14}, fields...)
		},
		Else: func(cx *core.Scope) core.Node {
			loaded := func() bool { c, ok := p.choices.Get(); return ok && c.typ == kind.typ && !p.choices.Loading() }
			options := func() []ui.Option[Binding] {
				var list []ui.Option[Binding]
				if c, ok := p.choices.Get(); ok && c.typ == kind.typ {
					for _, one := range c.all {
						list = append(list, ui.Option[Binding]{Value: one.to, Label: one.label})
					}
				}
				// What it leads to now stays one of them, though the list lacks it.
				if now := p.to.Get(); now != (Binding{}) && !slices.ContainsFunc(list, func(o ui.Option[Binding]) bool { return o.Value == now }) {
					name := now.Target
					if now.Class != "" {
						name = now.Class + " · " + now.Script
					}
					list = append(list, ui.Option[Binding]{Value: now, Label: name})
				}
				return list
			}
			return kit.Field{Label: label, Control: ui.Select[Binding]{Label: label, OptionsFunc: options, Value: p.to.Get, OnChange: p.to.Set, Style: core.Style{Width: core.Pct(100)}, TestID: "binding-target",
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
