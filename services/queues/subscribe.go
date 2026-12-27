package queues

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// sources are what the form offers, in the order of their titles.
var sources = []string{SourceArtifacts, SourceRepository, SourceBrowserRun, SourceEmail, SourceR2, SourceSlurper, SourceVectorize, SourceModel, SourceBuilds, SourceKV, SourceWorkflow}

// sourceTitle is the product whose events they are, or the type of a newer one.
func sourceTitle(cx *core.Scope, source string) string {
	switch source {
	case SourceArtifacts:
		return "Artifacts"
	case SourceRepository:
		return locales.ArtifactsRepository(cx)
	case SourceEmail:
		return locales.EmailSending(cx)
	case SourceBrowserRun:
		return "Browser Run"
	case SourceBuilds:
		return "Workers Builds"
	case SourceKV:
		return "Workers KV"
	case SourceModel:
		return "Workers AI"
	case SourceR2:
		return "R2"
	case SourceSlurper:
		return "Super Slurper"
	case SourceVectorize:
		return "Vectorize"
	case SourceWorkflow:
		return "Workflows"
	// The form offers neither, whose events Cloudflare does not list.
	case "images":
		return "Images"
	case "stream":
		return "Stream"
	}
	return source
}

// from is where a subscription's events come from: "R2", or "Workflows · order-fulfilment".
func (s EventSource) from(cx *core.Scope) string {
	if s.Name == "" {
		return sourceTitle(cx, s.Type)
	}
	return sourceTitle(cx, s.Type) + " · " + s.Name
}

func (q *queuePage) subscriptionsSection(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Subscriptions(cx), TestID: "subscriptions", Children: []core.Node{
		core.Show{When: func() bool { return q.subscriptions.Err() != nil },
			Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Events(cx), DetailFunc: func() string { return session.Message(q.subscriptions.Err()) }, TestID: "subscriptions-failure",
					Control: ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, Busy: q.subscriptions.Loading, OnPress: q.subscriptions.Refetch, TestID: "subscriptions-retry"}}
			},
			Else: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					list, _ := q.subscriptions.Get()
					var rows core.Group
					for _, s := range list {
						row := ui.FormRow{Title: s.Name, Detail: s.Source.from(cx) + " · " + strings.Join(s.Events, ", "), TestID: "subscription", OnPress: func() { q.subscribe.edit(q, s) }}
						if !s.Enabled {
							row.Value = func() string { return locales.Off(cx) }
						}
						rows = append(rows, kit.Row(row))
					}
					return rows
				})
			}},
		ui.FormRow{Title: locales.Subscribe(cx), Variant: ui.FormRowAccent, TestID: "subscribe", OnPress: func() { q.subscribe.edit(q, Subscription{Enabled: true}) }},
	}}
}

// subscribeForm is the dialog that subscribes in's queue to events, or edits old when it has an ID.
type subscribeForm struct {
	open *core.Signal[bool]
	old  *core.Signal[Subscription]
	// was is what the fields changed from: old, or what somebody else made of it once the user was told.
	was                *core.Signal[Subscription]
	in                 *core.Signal[*queuePage]
	name, source, what *core.Signal[string]
	events             *core.Signal[[]string]
	enabled            *core.Signal[bool]
}

func newSubscribeForm(cx *core.Scope) subscribeForm {
	return subscribeForm{open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Subscription{}, nil), was: core.NewSignalFunc(cx, Subscription{}, nil), in: core.NewSignal[*queuePage](cx, nil), name: core.NewSignal(cx, ""), source: core.NewSignal(cx, ""), what: core.NewSignal(cx, ""),
		events: core.NewSignalFunc[[]string](cx, nil, nil), enabled: core.NewSignal(cx, true)}
}

func (f *subscribeForm) edit(q *queuePage, s Subscription) {
	f.in.Set(q)
	f.old.Set(s)
	f.was.Set(s)
	f.name.Set(s.Name)
	f.source.Set(s.Source.Type)
	if s.ID == "" {
		f.source.Set(SourceR2)
	}
	f.what.Set(s.Source.Name)
	f.events.Set(s.Events)
	f.enabled.Set(s.Enabled)
	f.open.Set(true)
}

// moved has the form change now, which somebody else made of its subscription. The fields the user left alone follow it.
func (f *subscribeForm) moved(now Subscription) {
	was := f.was.GetUntracked()
	if was.ID != now.ID {
		return
	}
	if strings.TrimSpace(f.name.GetUntracked()) == was.Name {
		f.name.Set(now.Name)
	}
	if f.enabled.GetUntracked() == was.Enabled {
		f.enabled.Set(now.Enabled)
	}
	if sameEvents(f.events.GetUntracked(), was.Events) {
		f.events.Set(now.Events)
	}
	f.was.Set(now)
}

// usual is what a subscription is called that the user gives no name, as Wrangler calls it.
func (f *subscribeForm) usual() string { return f.in.Get().name.Get() + " " + f.source.Get() }

// filled is the subscription the fields say.
func (f *subscribeForm) filled() Subscription {
	s := f.old.Get()
	s.Name, s.Events, s.Enabled = strings.TrimSpace(f.name.Get()), f.events.Get(), f.enabled.Get()
	if s.ID != "" {
		return s
	}
	s.Source = EventSource{Type: f.source.Get()}
	if s.Source.Named() {
		s.Source.Name = strings.TrimSpace(f.what.Get())
	}
	if s.Name == "" {
		s.Name = f.usual()
	}
	return s
}

func (p *page) subscribeDialog(cx *core.Scope) core.Node {
	f := &p.subscribe
	old, q := f.old.Get(), f.in.Get()
	if q == nil {
		return nil
	}
	events := kit.Field{Label: locales.Events(cx), Control: core.Dynamic(func(cx *core.Scope) core.Node {
		offered := EventsOf(f.source.Get())
		for _, e := range append(slices.Clone(old.Events), f.was.Get().Events...) {
			if !slices.Contains(offered, e) {
				offered = append(offered, e)
			}
		}
		boxes := make([]core.Node, len(offered))
		for i, e := range offered {
			boxes[i] = ui.Checkbox{Text: e, Checked: func() bool { return slices.Contains(f.events.Get(), e) }, TestID: "event-" + e, OnChange: func(on bool) {
				// In the order they are offered, whichever was pressed first.
				chosen := f.events.GetUntracked()
				f.events.Set(slices.DeleteFunc(slices.Clone(offered), func(one string) bool {
					if one == e {
						return !on
					}
					return !slices.Contains(chosen, one)
				}))
			}}
		}
		return core.Scroll{Style: core.Style{MaxHeight: core.Pt(240)}, Children: []core.Node{core.VStack(core.Style{Gap: 8}, boxes...)}}
	})}
	name := core.Dynamic(func(cx *core.Scope) core.Node {
		in := ui.Input{TestID: "subscription-name"}
		if old.ID == "" {
			in.Placeholder = f.usual()
		}
		return kit.TextField(locales.Name(cx), f.name, in)
	})
	changed, noWebsite := errors.New(locales.ChangedElsewhere(cx)), errors.New(locales.NoWebsite(cx))
	var saved Subscription
	form := kit.Form{Open: f.open, Title: locales.Subscribe(cx), Action: locales.SubscribeAction(cx), TestID: "subscription-form",
		Reload: q.subscriptions.Refetch,
		Valid: func() bool {
			now := f.filled()
			if now.Name == "" || len(now.Events) == 0 || now.ID == "" && !now.Source.Valid() {
				return false
			}
			was := f.was.Get()
			return now.ID == "" || (now.Name != was.Name || now.Enabled != was.Enabled || !sameEvents(now.Events, was.Events))
		},
		Submit: func() func(ctx context.Context) error {
			was, now := f.was.GetUntracked(), core.Untracked(cx, f.filled)
			return func(ctx context.Context) error {
				if now.ID == "" {
					_, err := p.client.Subscribe(ctx, p.AccountID, q.id, now)
					if errors.Is(err, ErrNoWebsite) {
						return noWebsite
					}
					return err
				}
				found, err := p.client.ChangeSubscription(ctx, p.AccountID, was, now)
				if errors.Is(err, ErrChanged) {
					p.cx.Post(func() {
						f.moved(found)
						q.subscriptions.Refetch()
					})
					return changed
				}
				saved = found
				return err
			}
		},
		Done: func() {
			said := locales.Subscribed(p.cx)
			if old.ID != "" {
				said = locales.SubscriptionSaved(p.cx)
			}
			kit.Notify(p.cx, said)
			kit.Put(p.cx, q.subscriptions, saved, func(s Subscription) string { return s.ID })
			q.subscriptions.Refetch()
		}}
	if old.ID == "" {
		form.Fields = []core.Node{
			kit.Field{Label: locales.EventSource(cx), Control: ui.Select[string]{Label: locales.EventSource(cx), Value: f.source.Get, Style: core.Style{Width: core.Pct(100)}, TestID: "subscription-source",
				OnChange: func(to string) {
					if to != f.source.GetUntracked() {
						f.source.Set(to)
						f.what.Set("")
						f.events.Set(nil)
					}
				},
				OptionsFunc: func() []ui.Option[string] {
					options := make([]ui.Option[string], len(sources))
					for i, s := range sources {
						options[i] = ui.Option[string]{Value: s, Label: sourceTitle(cx, s), TestID: "source-" + s}
					}
					return options
				}}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				label, example := "", ""
				switch f.source.Get() {
				case SourceRepository:
					label, example = locales.Repository(cx), "namespace/repository"
				case SourceEmail:
					label, example = locales.SendingDomain(cx), "example.com"
				case SourceModel:
					label = locales.Model(cx)
				case SourceBuilds:
					label = locales.Script(cx)
				case SourceWorkflow:
					label = locales.Workflow(cx)
				default:
					return nil
				}
				return kit.TextField(label, f.what, ui.Input{Placeholder: example, TestID: "subscription-of"})
			}),
			events, name}
		return form
	}
	form.Title, form.Action = old.Name, ""
	form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "subscription-delete", OnPress: func() {
		f.open.Set(false)
		p.confirm.Ask(locales.DeleteSubscriptionTitle(p.cx), locales.DeleteSubscriptionText(p.cx, q.name.GetUntracked(), old.Name), kit.DeleteLabel(p.cx),
			func(ctx context.Context) error { return p.client.Unsubscribe(ctx, p.AccountID, old.ID) },
			func() {
				kit.Notify(p.cx, locales.SubscriptionDeleted(p.cx))
				q.subscriptions.Refetch()
			})
	}}
	form.Fields = []core.Node{
		kit.Field{Label: locales.EventSource(cx), Control: core.Text{Content: old.Source.from(cx), Style: ui.TypeBody, TestID: "subscription-from"}},
		events, name,
		core.HStack(core.Style{Gap: 12}, ui.Switch{Label: locales.Enabled(cx), Checked: f.enabled.Get, OnChange: f.enabled.Set, TestID: "subscription-enabled"}, core.Text{Content: locales.Enabled(cx), Style: ui.TypeBody}),
	}
	return form
}
