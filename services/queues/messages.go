package queues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues/locales"
)

// heldMessage is a pulled message, the queue's page's own until its lease ends.
type heldMessage struct {
	Message
	pull  int
	until time.Time
	// returned says the lease ended, so the message is back in the queue or, when it was spent, gone from it.
	returned bool
}

// arrival hands what a pull got to the page, or tells the pull that the page is gone. Cloudflare hides the messages from everybody whether or not the answer finds anybody, and only their leases bring them back early.
type arrival struct {
	mu     sync.Mutex
	got    []Message
	closed bool
}

// put leaves messages for take, unless nobody comes for them any more.
func (a *arrival) put(messages []Message) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.got = messages
	}
	return !a.closed
}

func (a *arrival) take() []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	got := a.got
	a.got = nil
	return got
}

// close is the last take.
func (a *arrival) close() []Message {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	return a.take()
}

// hidings are the lengths offered for keeping a pulled message from others.
var hidings = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, MaxVisibility}

// messagesPage shows what waits in the queue, which changes nothing, and for a queue pulled over HTTP what was pulled from it.
func (q *queuePage) messagesPage(cx *core.Scope) base.NavPage {
	q.peeked = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Message, error) {
		return q.client.Peek(ctx, q.AccountID, q.id, MaxBatch)
	})
	cx.Cleanup(func() { q.peeked = nil })
	peeked := q.peeked
	now := func() Queue { v, _ := q.queue.Get(); return v }
	pull := core.NewMemo(cx, func() bool {
		return slices.ContainsFunc(now().Consumers, func(c Consumer) bool { return c.Type == TypePull })
	})
	tab := core.NewSignal(cx, "waiting")
	pulled := func() bool { return pull.Get() && tab.Get() == "pulled" }
	return kit.Page{Title: locales.MessagesTitle(cx), Back: q.back, TestID: "messages",
		Body: core.VStack(ui.FillRest,
			core.Show{When: pull.Get, Then: func(cx *core.Scope) core.Node {
				return kit.Bar(ui.Tabs[string]{Label: locales.MessagesTitle(cx), Variant: ui.TabsSegmented, Value: tab.Get, OnChange: tab.Set, TestID: "tabs",
					Options: []ui.Option[string]{{Value: "waiting", Label: locales.InQueue(cx), TestID: "tab-waiting"}, {Value: "pulled", Label: locales.Pulled(cx), TestID: "tab-pulled"}}})
			}},
			core.Show{When: pulled, Then: q.pulledList, Else: func(cx *core.Scope) core.Node { return q.waitingList(cx, peeked) }}),
		Actions: []core.Node{
			core.Show{When: func() bool { return !pulled() }, Then: func(cx *core.Scope) core.Node {
				return kit.Refresh(cx, peeked.Loading, func() { peeked.Refetch(); q.metrics.Refetch() })
			}},
			ui.Button{Text: locales.SendAction(cx), Icon: lucide.Send, Variant: ui.ButtonSecondary, TestID: "send", OnPress: func() { q.send.to(q) }},
		}}.Screen(cx)
}

// preview is a message on one line.
func preview(cx *core.Scope, m Message) string {
	text, ok := m.Text()
	if !ok {
		return locales.Binary(cx, kit.Bytes(cx, float64(len(m.Body))))
	}
	// A row shows no more than this, however long the message.
	const most = 400
	if len(text) > most {
		text = strings.ToValidUTF8(text[:most], "") + "…"
	}
	return strings.Join(strings.Fields(text), " ")
}

func kindName(cx *core.Scope, m Message) string {
	switch m.ContentType {
	case ContentJSON:
		return locales.Json(cx)
	case ContentText:
		return locales.Text(cx)
	case ContentBytes:
		return locales.Bytes(cx)
	case ContentV8:
		return "V8"
	}
	return m.ContentType
}

func foot(children ...core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}, children...)
}

func footText(text func() string) core.Node {
	return core.Text{TestID: "count", ContentFunc: text, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}
}

func (q *queuePage) waitingList(_ *core.Scope, peeked *core.Resource[[]Message]) core.Node {
	return kit.Async[[]Message]{Resource: peeked, IsEmpty: func(l []Message) bool { return len(l) == 0 },
		Empty: core.Dynamic(func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.Inbox, Title: locales.NoMessages(cx), TestID: "no-messages"}
		}),
		Then: func(cx *core.Scope, get func() []Message) core.Node {
			return core.VStack(ui.FillRest,
				kit.Table[Message]{TestID: "message", Label: locales.MessagesTitle(cx), Rows: get, Key: func(m Message) string { return m.ID }, Name: func(m Message) string { return preview(cx, m) },
					OnOpen: func(m Message) { q.shown.show(q, heldMessage{Message: m}, false) },
					Columns: []kit.Column[Message]{
						{Title: locales.Message(cx), Text: func(m Message) string { return preview(cx, m) }},
						{Title: locales.Type(cx), Width: 56, Text: func(m Message) string { return kindName(cx, m) }},
						{Title: locales.Attempts(cx), Width: 64, End: true, Wide: true, Text: func(m Message) string { return kit.Count(cx, float64(m.Attempts)) }},
						{Title: locales.SentAt(cx), Width: 96, Text: func(m Message) string { return kit.Ago(cx, m.Sent) }},
					}},
				foot(footText(func() string {
					n := len(get())
					if m, _ := q.metrics.Get(); m.Messages > n {
						return locales.ShownOf(cx, kit.Count(cx, float64(n)), kit.Count(cx, float64(m.Messages)))
					}
					return locales.Shown(cx, n)
				})))
		}}
}

// puller is the queue's consumer that lets it be pulled.
func (q *queuePage) puller() Consumer {
	now, _ := q.queue.Get()
	for _, c := range now.Consumers {
		if c.Type == TypePull {
			return c
		}
	}
	return NewPull()
}

// pulledList takes messages from the queue, each hidden from everybody else for the time beside the button, and settles them.
func (q *queuePage) pulledList(cx *core.Scope) core.Node {
	c := core.Untracked(cx, q.puller)
	hide, batch := core.NewSignal(cx, value(c.Visibility)), core.NewSignal(cx, c.BatchSize)
	batches := []int{1, 5, 10, 25, 50, MaxBatch}
	if !slices.Contains(batches, c.BatchSize) {
		batches = append(batches, c.BatchSize)
		slices.Sort(batches)
	}
	options := make([]ui.Option[int], len(batches))
	for i, n := range batches {
		options[i] = ui.Option[int]{Value: n, Label: locales.UpTo(cx, n)}
	}
	leased := func() []heldMessage {
		return slices.DeleteFunc(slices.Clone(q.held.Get()), func(m heldMessage) bool { return m.returned })
	}
	return sized(cx, func(cx *core.Scope, narrow bool) core.Node {
		var wide core.Style
		if narrow {
			wide.FlexGrow = 1
		}
		return core.VStack(ui.FillRest,
			core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}}, Children: []core.Node{
				ui.Select[int]{Options: options, Value: batch.Get, OnChange: batch.Set, Label: locales.Batch(cx), Style: core.Style{Width: core.Pt(170)}, TestID: "pull-batch"},
				core.VStack(core.Style{Width: core.Pt(188)}, picker(cx, "pull-hide", locales.Visibility(cx), hide, c.Visibility, func(d time.Duration) string { return locales.HideFor(cx, kit.Length(cx, d)) }, nil, hidings...)),
				ui.Button{Text: locales.PullAction(cx), Icon: lucide.Download, Busy: q.pulling.Busy, Style: wide, TestID: "pull", OnPress: func() { q.pull(batch.GetUntracked(), valued(hide.GetUntracked())) }},
			}},
			core.Text{TestID: "pull-note", ContentFunc: func() string {
				c := q.puller()
				if c.DeadLetterQueue != "" {
					return locales.PullMoves(cx, max(c.MaxRetries, 1), c.DeadLetterQueue)
				}
				return locales.PullDeletes(cx, max(c.MaxRetries, 1))
			}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}})},
			core.Show{When: func() bool { return len(q.held.Get()) > 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.VStack(ui.FillRest, q.heldTable(cx, narrow),
						foot(footText(func() string { return locales.Shown(cx, len(q.held.Get())) }),
							ui.Button{Text: locales.ReleaseAll(cx), Variant: ui.ButtonSecondary, Busy: q.settling.Busy, Disabled: func() bool { return len(leased()) == 0 }, TestID: "release-all", OnPress: func() { q.release(core.Untracked(cx, leased)...) }},
							ui.Button{Text: locales.AcknowledgeAll(cx), Variant: ui.ButtonDanger, Disabled: func() bool { return len(leased()) == 0 }, TestID: "acknowledge-all", OnPress: func() { q.acknowledge(core.Untracked(cx, leased)...) }}))
				},
				Else: func(cx *core.Scope) core.Node {
					return kit.Blank{Icon: lucide.PackageOpen, Title: locales.NonePulled(cx), TestID: "none-pulled"}
				}})
	})
}

func (q *queuePage) heldTable(cx *core.Scope, narrow bool) core.Node {
	return kit.Table[heldMessage]{TestID: "held", Label: locales.Pulled(cx), Rows: q.held.Get, Key: func(m heldMessage) string { return m.Lease }, Name: func(m heldMessage) string { return preview(cx, m.Message) },
		OnOpen: func(m heldMessage) { q.shown.show(q, m, true) },
		Acts: func(m heldMessage) []kit.Act {
			if m.returned || q.settling.Busy() {
				return nil
			}
			return []kit.Act{{Label: locales.Release(cx), Do: func() { q.release(m) }}, {Label: locales.Acknowledge(cx), Do: func() { q.acknowledge(m) }}}
		},
		Columns: []kit.Column[heldMessage]{
			{Title: locales.Message(cx), Text: func(m heldMessage) string { return preview(cx, m.Message) }},
			{Title: locales.Attempts(cx), Width: 64, End: true, Wide: true, Text: func(m heldMessage) string { return kit.Count(cx, float64(m.Attempts)) }},
			{Title: locales.HiddenUntil(cx), Width: 110, Text: func(m heldMessage) string {
				if m.returned && q.puller().Spent(m.Message) {
					return locales.Spent(cx)
				}
				if m.returned {
					return locales.Returned(cx)
				}
				until := kit.Date(cx, m.until, "jms")
				if narrow {
					return locales.HiddenUntilTime(cx, until)
				}
				return until
			}},
			{Width: 64, Trailing: true, Cell: func(cx *core.Scope, row func() heldMessage) core.Node {
				off := func() bool { return row().returned || q.settling.Busy() }
				one := func(do func(...heldMessage)) func() { return func() { do(core.Untracked(cx, row)) } }
				return core.HStack(core.Style{Gap: 4},
					ui.IconButton{Icon: lucide.Undo2, LabelFunc: func() string { return locales.ReleaseNamed(cx, preview(cx, row().Message)) }, Disabled: off, OnPress: one(q.release), TestID: "release"},
					ui.IconButton{Icon: lucide.Check, LabelFunc: func() string { return locales.AcknowledgeNamed(cx, preview(cx, row().Message)) }, Disabled: off, OnPress: one(q.acknowledge), TestID: "acknowledge"})
			}},
		}}
}

// pull adds up to n messages to the held ones, whose place the returned ones leave.
func (q *queuePage) pull(n int, visibility time.Duration) {
	asked, c := time.Now(), core.Untracked(q.cx, q.puller)
	q.pulling.Run(func(ctx context.Context) error {
		// Giving up the request would not give up its leases.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		got, err := q.client.Pull(ctx, q.AccountID, q.id, n, visibility)
		if err == nil && !q.arrival.put(got) {
			q.unlease(ctx, c, got)
		}
		return err
	}, func() {
		got := q.arrival.take()
		if len(got) == 0 {
			kit.Notify(q.page.cx, locales.NothingToPull(q.page.cx))
			return
		}
		q.pulls++
		pull := q.pulls
		held := slices.DeleteFunc(slices.Clone(q.held.GetUntracked()), func(m heldMessage) bool { return m.returned })
		for _, m := range got {
			held = append(held, heldMessage{Message: m, pull: pull, until: asked.Add(visibility)})
		}
		q.held.Set(held)
		q.cx.AfterFunc(visibility, func() { q.lapse(func(m heldMessage) bool { return m.pull == pull }) })
	})
}

// giveBack returns what the page holds as it closes, since the leases go with it and the messages could stay hidden for hours.
func (q *queuePage) giveBack() {
	rest := q.arrival.close()
	for _, m := range q.held.GetUntracked() {
		if !m.returned {
			rest = append(rest, m.Message)
		}
	}
	if len(rest) == 0 {
		return
	}
	c := core.Untracked(q.cx, q.puller)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		q.unlease(ctx, c, rest)
	}()
}

// unlease returns messages to the queue with nobody left to hear of a failure, after which they come back when their leases end. The spent ones keep theirs: returning them would delete them at once, unasked, while more retries set in the meantime still save them.
func (q *queuePage) unlease(ctx context.Context, c Consumer, messages []Message) {
	var ids []string
	for _, m := range messages {
		if !c.Spent(m) {
			ids = append(ids, m.Lease)
		}
	}
	if len(ids) > 0 {
		_, _ = q.client.Retry(ctx, q.AccountID, q.id, 0, ids...)
	}
}

// lapse marks the held messages whose lease ended.
func (q *queuePage) lapse(which func(heldMessage) bool) {
	held := slices.Clone(q.held.GetUntracked())
	for i := range held {
		held[i].returned = held[i].returned || which(held[i])
	}
	q.held.Set(held)
}

func leases(messages []heldMessage) []string {
	list := make([]string, len(messages))
	for i, m := range messages {
		list[i] = m.Lease
	}
	return list
}

// acknowledge asks, then deletes messages from the queue.
func (q *queuePage) acknowledge(messages ...heldMessage) {
	var refused map[string]string
	n := len(messages)
	q.confirm.Ask(locales.AcknowledgeTitle(q.page.cx, n), locales.AcknowledgeText(q.page.cx), locales.Acknowledge(q.page.cx),
		func(ctx context.Context) (err error) {
			refused, err = q.client.Ack(ctx, q.AccountID, q.id, leases(messages)...)
			return err
		},
		func() { q.settled(messages, refused, locales.Acknowledged(q.page.cx, n-len(refused))) })
}

// release gives messages back to the queue at once, and asks first when some are spent, which the queue does not take back.
func (q *queuePage) release(messages ...heldMessage) {
	c := core.Untracked(q.cx, q.puller)
	var refused map[string]string
	work := func(ctx context.Context) (err error) {
		refused, err = q.client.Retry(ctx, q.AccountID, q.id, 0, leases(messages)...)
		return err
	}
	done := func() {
		back, spent := 0, 0
		for _, m := range messages {
			if _, no := refused[m.Lease]; no {
				continue
			}
			if c.Spent(m.Message) {
				spent++
			} else {
				back++
			}
		}
		text := locales.Released(q.page.cx, back)
		switch {
		case back > 0:
		case c.DeadLetterQueue != "":
			text = locales.SpentMoved(q.page.cx, spent, c.DeadLetterQueue)
		default:
			text = locales.SpentDeleted(q.page.cx, spent)
		}
		q.settled(messages, refused, text)
	}
	spent := 0
	for _, m := range messages {
		if c.Spent(m.Message) {
			spent++
		}
	}
	if spent == 0 {
		q.settling.Run(work, done)
		return
	}
	ask, text := q.confirm.Ask, locales.ReleaseDeletes(q.page.cx, spent)
	if c.DeadLetterQueue != "" {
		ask, text = q.confirm.AskPlain, locales.ReleaseMoves(q.page.cx, spent, c.DeadLetterQueue)
	}
	ask(locales.ReleaseTitle(q.page.cx, len(messages)), text, locales.ReleaseAnyway(q.page.cx), work, done)
}

// settled takes messages off the held ones but for those Cloudflare refused, whose lease had ended.
func (q *queuePage) settled(messages []heldMessage, refused map[string]string, done string) {
	gone := map[string]bool{}
	for _, m := range messages {
		if _, no := refused[m.Lease]; !no {
			gone[m.Lease] = true
		}
	}
	q.held.Set(slices.DeleteFunc(slices.Clone(q.held.GetUntracked()), func(m heldMessage) bool { return gone[m.Lease] }))
	q.lapse(func(m heldMessage) bool { _, no := refused[m.Lease]; return no })
	if len(gone) > 0 {
		kit.Notify(q.page.cx, done)
	}
	for _, why := range refused {
		kit.Fail(q.page.cx, errors.New(why))
		break
	}
	q.metrics.Refetch()
	if q.peeked != nil {
		q.peeked.Refetch()
	}
}

// shownMessage is the dialog of a whole message.
type shownMessage struct {
	open *core.Signal[bool]
	in   *core.Signal[*queuePage]
	m    *core.Signal[heldMessage]
	held bool
}

func newShownMessage(cx *core.Scope) shownMessage {
	return shownMessage{open: core.NewSignal(cx, false), in: core.NewSignal[*queuePage](cx, nil), m: core.NewSignalFunc(cx, heldMessage{}, nil)}
}

func (s *shownMessage) show(q *queuePage, m heldMessage, held bool) {
	s.held = held
	s.in.Set(q)
	s.m.Set(m)
	s.open.Set(true)
}

func (p *page) messageDialog(cx *core.Scope) core.Node {
	s, q, m := &p.shown, p.shown.in.Get(), p.shown.m.Get()
	if q == nil {
		return nil
	}
	text, ok := m.Text()
	var body core.Node = core.Text{Content: preview(cx, m.Message), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "message-binary"}
	if ok {
		language := ""
		var wide bytes.Buffer
		if m.ContentType == ContentJSON && json.Indent(&wide, m.Body, "", "  ") == nil {
			language, text = "json", wide.String()
		}
		body = core.VStack(core.Style{Gap: 4},
			core.HStack(core.Style{}, core.Text{Content: locales.Body(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1})}, kit.CopyButton(cx, locales.Body(cx), func() string { return string(m.Body) })),
			core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: 8, Overflow: core.Hidden}, Children: []core.Node{
				editor.Editor{Label: locales.Body(cx), DefaultValue: text, Language: language, ReadOnly: true, NoLineNumbers: true, SoftWrap: true, ScrollBeyondLastLine: -1, MinRows: 3, MaxRows: 14, TestID: "message-body"}}})
	}
	then := func(do func()) func() {
		return func() {
			s.open.Set(false)
			do()
		}
	}
	var danger core.Node
	switch {
	case !s.held:
		danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "message-delete", OnPress: then(func() { q.deleteMessage(m.Message) })}
	case !m.returned:
		danger = core.HStack(core.Style{Gap: 8},
			ui.Button{Text: locales.Acknowledge(cx), Variant: ui.ButtonDanger, TestID: "message-acknowledge", OnPress: then(func() { q.acknowledge(m) })},
			ui.Button{Text: locales.Release(cx), Variant: ui.ButtonSecondary, TestID: "message-release", OnPress: then(func() { q.release(m) })})
	}
	return kit.Info{Open: s.open, Title: locales.Message(cx), TestID: "message-info", Danger: danger, Children: []core.Node{
		body,
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Type(cx), Value: func() string { return kindName(cx, m.Message) }},
			ui.FormRow{Title: locales.Attempts(cx), Value: func() string { return kit.Count(cx, float64(m.Attempts)) }},
			ui.FormRow{Title: locales.SentAt(cx), Value: func() string { return kit.Time(cx, m.Sent) }},
			kit.Value(cx, locales.Id(cx), func() string { return m.ID }),
		}}}}
}

func (q *queuePage) deleteMessage(m Message) {
	q.confirm.Ask(locales.DeleteMessageTitle(q.page.cx), locales.DeleteMessageText(q.page.cx), kit.DeleteLabel(q.page.cx),
		func(ctx context.Context) error { return q.client.DeleteMessages(ctx, q.AccountID, q.id, m.Ref) },
		func() {
			kit.Notify(q.page.cx, locales.MessageDeleted(q.page.cx))
			q.metrics.Refetch()
			if q.peeked != nil {
				q.peeked.Refetch()
			}
		})
}
