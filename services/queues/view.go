package queues

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's queues, with each one's settings, consumers, event subscriptions and messages, which it changes, sends and pulls. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the queue with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the queues, the one with this ID when it is set, and its messages when in is.
type route struct {
	id, name string
	in       *queuePage
}

// page is the view's state, which its pages share. The dialogs are here, over whichever page asked.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	queues  *core.Resource[[]Queue]
	query   *core.Signal[string]
	confirm *kit.Confirm

	settings  settingsForm
	consumer  consumerForm
	subscribe subscribeForm
	send      sendForm
	shown     shownMessage
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx),
		settings: newSettingsForm(cx), consumer: newConsumerForm(cx), subscribe: newSubscribeForm(cx), send: newSendForm(cx), shown: newShownMessage(cx)}
	p.queues = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Queue, error) {
		return client.List(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.queues, func(q Queue) route { return route{id: q.ID, name: q.Name} }), func(r route) kit.Item { return kit.Item{ID: r.id, Name: r.name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.in != nil:
			return r.in.messagesPage(cx)
		case r.id != "":
			return p.queue(cx, r.id, r.name)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, core.Dynamic(p.settingsDialog), core.Dynamic(p.consumerDialog), core.Dynamic(p.subscribeDialog), core.Dynamic(p.sendDialog), core.Dynamic(p.messageDialog), p.confirm}}
}

func (p *page) back() { p.nav.Pop(1) }

// list is the first page, of the account's queues.
func (p *page) list(cx *core.Scope) base.NavPage {
	body := kit.Async[[]Queue]{Resource: p.queues, IsEmpty: func(l []Queue) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ListOrdered, Title: locales.None(cx), TestID: "no-queues"},
		Then: func(cx *core.Scope, get func() []Queue) core.Node {
			shown := func() []Queue {
				return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, one Queue) bool {
					if m.Match(one.Name, one.ID) {
						return true
					}
					for _, c := range one.Consumers {
						if m.MatchOne(consumerName(cx, c)) {
							return true
						}
					}
					for _, pr := range one.Producers {
						if m.MatchOne(pr.Name) {
							return true
						}
					}
					return false
				})
			}
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				sized(cx, func(cx *core.Scope, narrow bool) core.Node { return p.table(cx, shown, narrow) }))
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "queues",
		Body: body,
		Actions: []core.Node{kit.Refresh(cx, p.queues.Loading, p.queues.Refetch), kit.DashboardMenu(cx, kit.DashQueues.In(p.AccountID)),
			kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, TestID: "create", OnPress: func() { p.settings.edit(Queue{}, nil) }})}}.Screen(cx)
}

// sized fills the rest of a page with what build makes for its width, again when it passes the one where a table's rows stack.
func sized(cx *core.Scope, build func(cx *core.Scope, narrow bool) core.Node) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node { return build(cx, narrow.Get()) }),
	}}
}

func producerNames(q Queue) []string {
	names := make([]string, len(q.Producers))
	for i, one := range q.Producers {
		names[i] = one.Name
	}
	return names
}

func consumerNames(cx *core.Scope, q Queue) []string {
	names := make([]string, len(q.Consumers))
	for i, one := range q.Consumers {
		names[i] = consumerName(cx, one)
	}
	return names
}

func consumerName(cx *core.Scope, c Consumer) string {
	if c.Type == TypePull {
		return locales.Pull(cx)
	}
	return c.Script
}

// few writes names on one line, and how many of total are not among them.
func few(cx *core.Scope, names []string, total int) string {
	text := i18n.FormatList(cx.Env().Language(), names, i18n.Conjunction, i18n.LongWidth)
	if more := total - len(names); more > 0 {
		return locales.Others(cx, strings.Join(names, ", "), kit.Count(cx, float64(more)))
	}
	return text
}

func (p *page) table(cx *core.Scope, rows func() []Queue, narrow bool) core.Node {
	state := func(q Queue) string {
		if q.Paused {
			return locales.Paused(cx)
		}
		return locales.Active(cx)
	}
	return kit.Table[Queue]{TestID: "queue", Label: locales.Title(cx), Rows: rows, Key: func(q Queue) string { return q.ID },
		OnOpen: func(q Queue) { p.nav.Push(route{id: q.ID, name: q.Name}) },
		Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
		Columns: []kit.Column[Queue]{
			{Title: locales.Name(cx), Compare: kit.ByText(func(q Queue) string { return q.Name }), Text: func(q Queue) string { return q.Name }},
			{Title: locales.Producers(cx), Text: func(q Queue) string {
				names := few(cx, producerNames(q), q.ProducerCount)
				switch {
				case names == "":
					return locales.NoProducers(cx)
				case narrow:
					return locales.From(cx, names)
				}
				return names
			}},
			{Title: locales.Consumer(cx), Text: func(q Queue) string {
				names := few(cx, consumerNames(cx, q), q.ConsumerCount)
				switch {
				case names == "":
					return locales.NoConsumer(cx)
				case narrow:
					return locales.To(cx, names)
				}
				return names
			}},
			{Title: locales.State(cx), Width: 90, Trailing: true, Text: state, Cell: func(cx *core.Scope, row func() Queue) core.Node {
				return ui.Badge{TextFunc: func() string { return state(row()) }, VariantFunc: func() ui.BadgeVariant {
					if row().Paused {
						return ui.BadgeWarn
					}
					return ui.BadgeNeutral
				}}
			}},
		}}
}

// orNone is d's length, or none for 0.
func orNone(cx *core.Scope, d time.Duration) string {
	if d == 0 {
		return locales.NoDelay(cx)
	}
	return kit.Length(cx, d)
}

// value is d as a Select's value.
func value(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }

// valued is the length a Select's value stands for.
func valued(s string) time.Duration {
	n, _ := strconv.ParseFloat(s, 64)
	return seconds(n)
}

// picker chooses one of the lengths, and of current when that is another. Its options have the TestID id, "-" and their seconds.
func picker(cx *core.Scope, id, label string, s *core.Signal[string], current time.Duration, write func(time.Duration) string, first []ui.Option[string], lengths ...time.Duration) core.Node {
	if !slices.Contains(lengths, current) {
		lengths = append(slices.Clone(lengths), current)
		slices.Sort(lengths)
	}
	options := first
	for _, d := range lengths {
		options = append(options, ui.Option[string]{Value: value(d), Label: write(d), TestID: id + "-" + value(d)})
	}
	return ui.Select[string]{Options: options, Value: s.Get, OnChange: s.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: id}
}

var delays = []time.Duration{0, 10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour, 12 * time.Hour, MaxDelay}

// pair puts two short fields side by side.
func pair(a, b core.Node) core.Node {
	half := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignEnd, Gap: 12}, Children: []core.Node{core.VStack(half, a), core.VStack(half, b)}}
}

// settingsForm is the dialog that creates a queue, or edits old when it has an ID.
type settingsForm struct {
	open                   *core.Signal[bool]
	old                    *core.Signal[Queue]
	name, delay, retention *core.Signal[string]
	changed                func(Queue)
}

func newSettingsForm(cx *core.Scope) settingsForm {
	return settingsForm{open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Queue{}, nil), name: core.NewSignal(cx, ""), delay: core.NewSignal(cx, ""), retention: core.NewSignal(cx, "")}
}

// edit opens the dialog for q, a new queue without an ID, and tells changed what an old one became.
func (f *settingsForm) edit(q Queue, changed func(Queue)) {
	f.old.Set(q)
	f.changed = changed
	f.name.Set(q.Name)
	f.delay.Set(value(q.DeliveryDelay))
	// How long a new queue may keep messages depends on the account's plan, so it starts at Cloudflare's own choice.
	f.retention.Set("")
	if q.ID != "" {
		f.retention.Set(value(q.Retention))
	}
	f.open.Set(true)
}

func (p *page) settingsDialog(cx *core.Scope) core.Node {
	f, old := &p.settings, p.settings.old.Get()
	title, done, first, current := locales.Create(cx), locales.Created(cx), []ui.Option[string]{{Label: locales.ByDefault(cx)}}, 4*24*time.Hour
	if old.ID != "" {
		title, done, first, current = locales.Edit(cx), locales.Saved(cx), nil, old.Retention
	}
	// changes is what differs from old.
	changes := func() (s Settings, some bool) {
		if name := strings.TrimSpace(f.name.Get()); name != old.Name {
			s.Name = &name
		}
		if d := valued(f.delay.Get()); d != old.DeliveryDelay {
			s.DeliveryDelay = &d
		}
		if d := valued(f.retention.Get()); f.retention.Get() != "" && d != old.Retention {
			s.Retention = &d
		}
		return s, s != Settings{}
	}
	var saved Queue
	return kit.Form{Open: f.open, Title: title, TestID: "queue-form",
		Reload: p.queues.Refetch,
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), f.name, ui.Input{MaxLength: 63, AutoFocus: old.ID == "", TestID: "queue-name"}),
			pair(kit.Field{Label: locales.Delay(cx), Control: picker(cx, "queue-delay", locales.Delay(cx), f.delay, old.DeliveryDelay, func(d time.Duration) string { return orNone(cx, d) }, nil, delays...)},
				kit.Field{Label: locales.Retention(cx), Control: picker(cx, "queue-retention", locales.Retention(cx), f.retention, current, func(d time.Duration) string { return kit.Length(cx, d) }, first,
					time.Hour, 6*time.Hour, 24*time.Hour, 4*24*time.Hour, 7*24*time.Hour, MaxRetention)}),
		},
		Valid: func() bool {
			_, some := changes()
			return some && strings.TrimSpace(f.name.Get()) != ""
		},
		Submit: func() func(ctx context.Context) error {
			s, _ := changes()
			return func(ctx context.Context) (err error) {
				if old.ID == "" {
					saved, err = p.client.Create(ctx, p.AccountID, *s.Name, s)
				} else {
					saved, err = p.client.Update(ctx, p.AccountID, old.ID, s)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, done)
			p.queues.Refetch()
			if f.changed != nil {
				f.changed(saved)
			}
		}}
}
