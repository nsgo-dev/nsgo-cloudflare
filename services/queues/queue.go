package queues

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// queuePage is the state of the page of a queue, which the page of its messages shares.
type queuePage struct {
	*page
	cx            *core.Scope
	id            string
	name          *core.Signal[string]
	queue         *core.Resource[Queue]
	metrics       *core.Resource[Metrics]
	subscriptions *core.Resource[[]Subscription]
	history       *history
	pausing       *kit.Task

	// held are the messages pulled and not settled, kept while the queue's page is open.
	held     *core.Signal[[]heldMessage]
	pulls    int
	pulling  *kit.Task
	arrival  arrival
	settling *kit.Task
	peeked   *core.Resource[[]Message]
}

func (p *page) queue(cx *core.Scope, id, name string) base.NavPage {
	q := &queuePage{page: p, cx: cx, id: id, name: core.NewSignal(cx, name), pausing: kit.NewTask(cx), held: core.NewSignalFunc[[]heldMessage](cx, nil, nil), pulling: kit.NewTask(cx), settling: kit.NewTask(cx)}
	cx.Cleanup(q.giveBack)
	q.queue = kit.NewResource(cx, p.Session, p.AccountID+"/"+id, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Queue, error) {
		return p.client.Get(ctx, p.AccountID, id)
	})
	q.metrics = kit.NewResource(cx, p.Session, p.AccountID+"/"+id, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Metrics, error) {
		return p.client.Metrics(ctx, p.AccountID, id)
	})
	q.subscriptions = kit.NewResource(cx, p.Session, p.AccountID+"/"+id, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Subscription, error) {
		return p.client.Subscriptions(ctx, p.AccountID, id)
	})
	q.history = newHistory(cx, p, id)
	menu := core.NewSignal(cx, false)
	unknown := func() bool { _, ok := q.queue.Get(); return !ok }
	return kit.Page{TitleFunc: q.name.Get, Back: p.back, TestID: "queue-page",
		Body: kit.Async[Queue]{Resource: q.queue, Then: func(cx *core.Scope, get func() Queue) core.Node {
			return kit.Scroll(q.messagesSection(cx, get), q.history, core.Dynamic(func(cx *core.Scope) core.Node { return q.consumersSection(cx, get()) }),
				core.Dynamic(func(cx *core.Scope) core.Node { return q.producersSection(cx, get()) }), q.subscriptionsSection(cx), q.settingsSection(cx, get))
		}},
		Actions: []core.Node{
			kit.Refresh(cx, func() bool { return q.queue.Loading() || q.subscriptions.Loading() || q.history.loading() }, func() { q.queue.Refetch(); q.metrics.Refetch(); q.subscriptions.Refetch(); q.history.refetch() }),
			kit.More(menu, locales.More(cx),
				ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, TestID: "edit", Disabled: unknown, OnSelect: q.edit},
				kit.InDashboard(cx, kit.DashQueue.In(p.AccountID, id)),
				ui.MenuItem{Text: locales.Purge(cx), Icon: lucide.Eraser, Variant: ui.MenuItemDanger, TestID: "purge", OnSelect: q.purge},
				ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-queue", OnSelect: q.remove}),
			ui.Button{Text: locales.SendAction(cx), Icon: lucide.Send, Disabled: unknown, TestID: "send", OnPress: func() { p.send.to(q) }},
		}}.Screen(cx)
}

// changed shows what a request made of the queue.
func (q *queuePage) changed(now Queue) {
	q.name.Set(now.Name)
	kit.Settle(q.cx, q.queue, now)
	q.queues.Refetch()
}

func (q *queuePage) edit() {
	var now Queue
	q.cx.Untrack(func() { now, _ = q.queue.Get() })
	q.settings.edit(now, func(Queue) { q.name.Set(strings.TrimSpace(q.settings.name.GetUntracked())); q.queue.Refetch() })
}

func (q *queuePage) purge() {
	name := q.name.GetUntracked()
	q.confirm.AskTyped(name, locales.PurgeTitle(q.page.cx), locales.PurgeText(q.page.cx, name), locales.Purge(q.page.cx),
		func(ctx context.Context) error { return q.client.Purge(ctx, q.AccountID, q.id) },
		func() {
			kit.Notify(q.page.cx, locales.Purged(q.page.cx))
			q.held.Set(nil)
			q.metrics.Refetch()
		})
}

func (q *queuePage) remove() {
	name := q.name.GetUntracked()
	q.confirm.AskTyped(name, locales.DeleteTitle(q.page.cx), locales.DeleteText(q.page.cx, name), locales.Delete(q.page.cx),
		func(ctx context.Context) error { return q.client.Delete(ctx, q.AccountID, q.id) },
		func() {
			kit.Notify(q.page.cx, locales.Deleted(q.page.cx))
			q.held.Set(nil)
			q.nav.Remove(func(r route) bool { return r.id == q.id || r.in != nil && r.in.id == q.id })
			q.queues.Refetch()
		})
}

func (q *queuePage) messagesSection(cx *core.Scope, get func() Queue) core.Node {
	return ui.FormSection{Title: locales.MessagesTitle(cx), Children: []core.Node{
		core.Show{When: func() bool { return q.metrics.Err() != nil },
			Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Backlog(cx), DetailFunc: func() string { return session.Message(q.metrics.Err()) }, TestID: "backlog-failure",
					Control: ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, Busy: q.metrics.Loading, OnPress: q.metrics.Refetch, TestID: "backlog-retry"}}
			},
			Else: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Backlog(cx), TestID: "backlog", Value: func() string {
					m, ok := q.metrics.Get()
					if !ok {
						return "…"
					}
					if m.Messages == 0 {
						return locales.Shown(cx, 0)
					}
					return locales.BacklogOf(cx, m.Messages, kit.Bytes(cx, float64(m.Bytes)))
				}}
			}},
		ui.FormRow{Title: locales.Oldest(cx), TestID: "oldest", Value: func() string {
			if m, _ := q.metrics.Get(); !m.Oldest.IsZero() {
				return kit.Ago(cx, m.Oldest)
			}
			return "–"
		}},
		ui.FormRow{Title: locales.Deliver(cx), Control: ui.Switch{Label: locales.Deliver(cx), TestID: "deliver", Disabled: q.pausing.Busy, Checked: func() bool { return !get().Paused },
			OnChange: func(on bool) {
				paused := !on
				var now Queue
				q.pausing.Run(func(ctx context.Context) (err error) {
					now, err = q.client.Update(ctx, q.AccountID, q.id, Settings{Paused: &paused})
					return err
				}, func() { q.changed(now) })
			}}},
		ui.FormRow{Title: locales.Browse(cx), TestID: "browse", OnPress: func() { q.nav.Push(route{in: q}) }},
	}}
}

func (q *queuePage) consumersSection(cx *core.Scope, now Queue) core.Node {
	rows := make([]core.Node, 0, len(now.Consumers)+1)
	for _, c := range now.Consumers {
		row := ui.FormRow{Title: consumerName(cx, c), Detail: summary(cx, c), TestID: "consumer"}
		if c.Type != TypePull {
			row.Value = func() string { return locales.Worker(cx) }
		}
		// The dialog has no fields for a type newer than this package.
		if c.Type == TypeWorker || c.Type == TypePull {
			row.OnPress = func() { q.consumer.edit(q, c) }
			row = kit.Row(row)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = append(rows, ui.FormRow{Title: locales.AddConsumer(cx), Variant: ui.FormRowAccent, TestID: "add-consumer", OnPress: func() { q.consumer.edit(q, NewWorker("")) }})
	}
	return ui.FormSection{Title: locales.Consumer(cx), Children: rows}
}

// summary is what a consumer's settings come to: "Up to 25 messages or 10 seconds · 5 retries, then to orders-failed".
func summary(cx *core.Scope, c Consumer) string {
	batch := locales.WorkerSummary(cx, c.BatchSize, kit.Length(cx, c.MaxWait))
	if c.Type == TypePull {
		batch = locales.UpTo(cx, c.BatchSize) + " · " + locales.HiddenFor(cx, kit.Length(cx, c.Visibility))
	}
	then := locales.ThenDeleted(cx)
	if c.DeadLetterQueue != "" {
		then = locales.ThenTo(cx, c.DeadLetterQueue)
	}
	return batch + " · " + locales.RetriesThen(cx, locales.RetriesOf(cx, c.MaxRetries), then)
}

func (q *queuePage) producersSection(cx *core.Scope, now Queue) core.Node {
	var rows []core.Node
	for _, one := range now.Producers {
		kind := one.Type
		switch one.Type {
		case TypeWorker:
			kind = locales.Worker(cx)
		case TypeBucket:
			kind = locales.Bucket(cx)
		}
		rows = append(rows, ui.FormRow{Title: one.Name, Value: func() string { return kind }, TestID: "producer"})
	}
	muted := core.Style{Color: core.ColorTextMuted}
	if len(rows) == 0 {
		rows = append(rows, ui.FormRow{Title: locales.NoProducers(cx), TitleStyle: muted, TestID: "no-producers"})
	}
	if more := now.ProducerCount - len(now.Producers); more > 0 {
		rows = append(rows, ui.FormRow{Title: "+" + kit.Count(cx, float64(more)), TitleStyle: muted})
	}
	return ui.FormSection{Title: locales.Producers(cx), Children: rows}
}

func (q *queuePage) settingsSection(cx *core.Scope, get func() Queue) core.Node {
	return ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
		kit.Row(ui.FormRow{Title: locales.Delay(cx), Value: func() string { return orNone(cx, get().DeliveryDelay) }, OnPress: q.edit, TestID: "delay"}),
		kit.Row(ui.FormRow{Title: locales.Retention(cx), Value: func() string { return kit.Length(cx, get().Retention) }, OnPress: q.edit, TestID: "retention"}),
		kit.Value(cx, locales.Id(cx), func() string { return q.id }),
		ui.FormRow{Title: locales.CreatedOn(cx), Value: func() string { return kit.Time(cx, get().Created) }},
	}}
}

// consumerForm is the dialog that adds a consumer to in's queue, or edits old when it has an ID.
type consumerForm struct {
	open                                     *core.Signal[bool]
	old                                      *core.Signal[Consumer]
	in                                       *core.Signal[*queuePage]
	kind, script                             *core.Signal[string]
	batch, retries, concurrency              *core.Signal[float64]
	wait, retryDelay, visibility, deadLetter *core.Signal[string]
}

func newConsumerForm(cx *core.Scope) consumerForm {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	number := func() *core.Signal[float64] { return core.NewSignal(cx, 0.0) }
	return consumerForm{open: core.NewSignal(cx, false), old: core.NewSignal(cx, Consumer{}), in: core.NewSignal[*queuePage](cx, nil), kind: text(), script: text(),
		batch: number(), retries: number(), concurrency: number(), wait: text(), retryDelay: text(), visibility: text(), deadLetter: text()}
}

func (f *consumerForm) edit(q *queuePage, c Consumer) {
	f.in.Set(q)
	f.old.Set(c)
	f.kind.Set(c.Type)
	f.script.Set(c.Script)
	f.batch.Set(float64(c.BatchSize))
	f.retries.Set(float64(c.MaxRetries))
	f.concurrency.Set(float64(c.MaxConcurrency))
	f.wait.Set(value(c.MaxWait))
	f.retryDelay.Set(value(c.RetryDelay))
	f.visibility.Set(value(c.Visibility))
	if c.Type != TypePull {
		f.visibility.Set(value(NewPull().Visibility))
	}
	f.deadLetter.Set(c.DeadLetterQueue)
	f.open.Set(true)
}

// filled is the consumer the fields say.
func (f *consumerForm) filled() Consumer {
	c := Consumer{ID: f.old.Get().ID, Type: f.kind.Get(), DeadLetterQueue: f.deadLetter.Get(), BatchSize: int(f.batch.Get()), MaxRetries: int(f.retries.Get()), RetryDelay: valued(f.retryDelay.Get())}
	if c.Type == TypePull {
		c.Visibility = valued(f.visibility.Get())
		return c
	}
	c.Script, c.MaxWait, c.MaxConcurrency = strings.TrimSpace(f.script.Get()), valued(f.wait.Get()), int(f.concurrency.Get())
	return c
}

func (p *page) consumerDialog(cx *core.Scope) core.Node {
	f := &p.consumer
	old, q := f.old.Get(), f.in.Get()
	if q == nil {
		return nil
	}
	full := core.Style{Width: core.Pct(100)}
	number := func(id, label string, s *core.Signal[float64], low, high float64) core.Node {
		return kit.Field{Label: label, Control: ui.NumberInput{Label: label, Value: s.Get, OnChange: s.Set, Min: low, Max: high, Step: 1, Precision: 1, Style: full, TestID: id}}
	}
	plain, none := func(d time.Duration) string { return kit.Length(cx, d) }, func(d time.Duration) string { return orNone(cx, d) }
	pull := func() bool { return f.kind.Get() == TypePull }
	deadLetters := func() []ui.Option[string] {
		options := []ui.Option[string]{{Label: locales.NoDeadLetters(cx)}}
		all, _ := p.queues.Get()
		listed := false
		for _, one := range all {
			if one.ID != q.id {
				options = append(options, ui.Option[string]{Value: one.Name, Label: one.Name})
				listed = listed || one.Name == old.DeadLetterQueue
			}
		}
		if old.DeadLetterQueue != "" && !listed {
			options = append(options, ui.Option[string]{Value: old.DeadLetterQueue, Label: old.DeadLetterQueue})
		}
		return options
	}
	var fields []core.Node
	form := kit.Form{Open: f.open, Title: locales.AddConsumer(cx), TestID: "consumer-form",
		Reload: q.queue.Refetch,
		Valid: func() bool {
			c := f.filled()
			return c != old && (c.Type == TypePull || c.Script != "")
		},
		Submit: func() func(ctx context.Context) error {
			c := core.Untracked(cx, f.filled)
			return func(ctx context.Context) error {
				_, err := p.client.SaveConsumer(ctx, p.AccountID, q.id, c)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.ConsumerSaved(p.cx))
			q.queue.Refetch()
			p.queues.Refetch()
		}}
	if old.ID == "" {
		fields = append(fields,
			ui.Tabs[string]{Label: locales.Type(cx), Variant: ui.TabsSegmented, Equal: true, Value: f.kind.Get, OnChange: f.kind.Set, TestID: "consumer-type",
				Options: []ui.Option[string]{{Value: TypeWorker, Label: locales.Worker(cx), TestID: "consumer-worker"}, {Value: TypePull, Label: locales.Pull(cx), TestID: "consumer-pull"}}},
			core.Show{When: func() bool { return !pull() }, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.Script(cx), f.script, ui.Input{TestID: "consumer-script"})
			}})
	} else {
		form.Title = consumerName(cx, old)
		form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "consumer-delete", OnPress: func() {
			f.open.Set(false)
			p.confirm.Ask(locales.DeleteConsumerTitle(p.cx), locales.DeleteConsumerText(p.cx, consumerName(p.cx, old), q.name.GetUntracked()), kit.DeleteLabel(p.cx),
				func(ctx context.Context) error { return p.client.DeleteConsumer(ctx, p.AccountID, q.id, old.ID) },
				func() {
					kit.Notify(p.cx, locales.ConsumerDeleted(p.cx))
					q.queue.Refetch()
					p.queues.Refetch()
				})
		}}
	}
	batch := number("consumer-batch", locales.Batch(cx), f.batch, 1, MaxBatch)
	form.Fields = append(fields,
		core.Show{When: pull,
			Then: func(cx *core.Scope) core.Node {
				return pair(batch, kit.Field{Label: locales.Visibility(cx), Control: picker(cx, "consumer-visibility", locales.Visibility(cx), f.visibility, max(old.Visibility, 30*time.Second), plain, nil, hidings...)})
			},
			Else: func(cx *core.Scope) core.Node {
				return pair(batch, kit.Field{Label: locales.Wait(cx), Control: picker(cx, "consumer-wait", locales.Wait(cx), f.wait, old.MaxWait, none, nil,
					0, time.Second, 2*time.Second, 5*time.Second, 10*time.Second, 30*time.Second, MaxWait)})
			}},
		pair(number("consumer-retries", locales.Retries(cx), f.retries, 0, MaxRetries),
			kit.Field{Label: locales.RetryDelay(cx), Control: picker(cx, "consumer-retry-delay", locales.RetryDelay(cx), f.retryDelay, old.RetryDelay, none, nil, delays...)}),
		kit.Field{Label: locales.DeadLetters(cx), Control: ui.Select[string]{OptionsFunc: deadLetters, Value: f.deadLetter.Get, OnChange: f.deadLetter.Set, Label: locales.DeadLetters(cx), Style: full, TestID: "consumer-dead-letters"}},
		core.Show{When: func() bool { return !pull() }, Then: func(cx *core.Scope) core.Node {
			return kit.Field{Label: locales.Concurrency(cx), Control: ui.NumberInput{Label: locales.Concurrency(cx), Value: f.concurrency.Get, OnChange: f.concurrency.Set, Min: 0, Max: MaxConcurrency, Step: 1, Precision: 1, Style: full, TestID: "consumer-concurrency",
				Format: func(n float64) string {
					if n == 0 {
						return locales.Automatic(cx)
					}
					return strconv.Itoa(int(n))
				},
				Parse: func(text string) (float64, bool) {
					if text = strings.TrimSpace(text); text == "" || strings.EqualFold(text, locales.Automatic(cx)) {
						return 0, true
					}
					n, ok := input.Number(text)
					return float64(n), ok
				}}}
		}})
	return form
}

// sendForm is the dialog that puts a message in in's queue.
type sendForm struct {
	open              *core.Signal[bool]
	in                *core.Signal[*queuePage]
	text, kind, delay *core.Signal[string]
}

func newSendForm(cx *core.Scope) sendForm {
	return sendForm{open: core.NewSignal(cx, false), in: core.NewSignal[*queuePage](cx, nil), text: core.NewSignal(cx, ""), kind: core.NewSignal(cx, ContentJSON), delay: core.NewSignal(cx, "")}
}

// to opens the dialog with the last message still in it, for sending another like it.
func (f *sendForm) to(q *queuePage) {
	f.in.Set(q)
	f.delay.Set("")
	f.open.Set(true)
}

func (p *page) sendDialog(cx *core.Scope) core.Node {
	f, q := &p.send, p.send.in.Get()
	if q == nil {
		return nil
	}
	problem := func() string {
		switch text := f.text.Get(); {
		case len(text) > MaxMessage:
			return locales.TooLong(cx)
		case f.kind.Get() == ContentJSON && strings.TrimSpace(text) != "" && !json.Valid([]byte(text)):
			return locales.BadJson(cx)
		}
		return ""
	}
	// The queue's own delay may change while the form is there, open or not.
	byDefault := core.NewMemo(cx, func() time.Duration { v, _ := q.queue.Get(); return v.DeliveryDelay })
	delay := core.Dynamic(func(cx *core.Scope) core.Node {
		first := []ui.Option[string]{{Label: locales.NoDelay(cx)}}
		lengths := slices.Clone(delays)
		if d := byDefault.Get(); d > 0 {
			first[0].Label = locales.QueueDefault(cx, kit.Length(cx, d))
		} else {
			lengths = lengths[1:]
		}
		return picker(cx, "send-delay", locales.SendDelay(cx), f.delay, lengths[0], func(d time.Duration) string { return orNone(cx, d) }, first, lengths...)
	})
	return kit.Form{Open: f.open, Title: locales.Send(cx), Action: locales.SendAction(cx), TestID: "send-form",
		Fields: []core.Node{
			ui.Tabs[string]{Label: locales.Type(cx), Variant: ui.TabsSegmented, Equal: true, Value: f.kind.Get, OnChange: f.kind.Set, TestID: "send-type",
				Options: []ui.Option[string]{{Value: ContentJSON, Label: locales.Json(cx), TestID: "send-json"}, {Value: ContentText, Label: locales.Text(cx), TestID: "send-text"}}},
			core.VStack(core.Style{Gap: 4},
				ui.Input{Label: locales.Body(cx), Value: f.text.Get, OnChange: f.text.Set, Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Invalid: func() bool { return problem() != "" }, TestID: "send-body",
					Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(160), MaxHeight: core.Pt(280), Width: core.Pct(100)}},
				core.Show{When: func() bool { return problem() != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: problem, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "send-problem"}
				}}),
			kit.Field{Label: locales.SendDelay(cx), Control: delay},
		},
		Valid: func() bool { return strings.TrimSpace(f.text.Get()) != "" && problem() == "" },
		Submit: func() func(ctx context.Context) error {
			m := Message{Body: []byte(f.text.GetUntracked()), ContentType: f.kind.GetUntracked()}
			var delay *time.Duration
			if s := f.delay.GetUntracked(); s != "" {
				delay = new(valued(s))
			}
			return func(ctx context.Context) error { return p.client.Send(ctx, p.AccountID, q.id, m, delay) }
		},
		Done: func() {
			kit.Notify(p.cx, locales.Sent(p.cx))
			q.metrics.Refetch()
			if q.peeked != nil {
				q.peeked.Refetch()
			}
		}}
}
