package r2

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// notices is the part of a bucket's settings with the queues it sends messages to.
type notices struct {
	*settings
	list   *core.Resource[[]Notification]
	adding *core.Signal[bool]
}

func (p *settings) newNotices(cx *core.Scope) *notices {
	return &notices{settings: p, adding: core.NewSignal(cx, false), list: resource(cx, func(ctx context.Context) ([]Notification, error) {
		return p.client.Notifications(ctx, p.AccountID, p.bucket.Ref)
	})}
}

func (n *notices) section(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Notifications(cx), TestID: "notifications", Children: []core.Node{
		rows(cx, n.list, func(cx *core.Scope, get func() []Notification) core.Node {
			return ruleRows(cx, locales.NoNotifications(cx), get, func(one Notification) core.Node { return n.row(cx, one) })
		}),
		ui.FormRow{Title: locales.AddNotification(cx), Variant: ui.FormRowAccent, OnPress: func() { n.adding.Set(true) }, TestID: "add-notification"},
	}}
}

func (n *notices) row(cx *core.Scope, one Notification) core.Node {
	row := ui.FormRow{Title: one.QueueName, Detail: noticeText(cx, one), TestID: "notification-" + one.QueueName}
	// An older answer of Cloudflare's has none, and without it only all of the queue's could go.
	if one.ID != "" {
		row.Control = ui.IconButton{Icon: lucide.Trash, Label: locales.RemoveNotification(cx, one.QueueName, keysText(cx, one.Prefix, one.Suffix)), TestID: "notification-remove", OnPress: func() {
			n.confirm.Ask(locales.RemoveNotificationTitle(n.cx, one.QueueName), noticeText(n.cx, one), locales.Remove(n.cx),
				func(ctx context.Context) error {
					return n.client.RemoveNotification(ctx, n.AccountID, n.bucket.Ref, one)
				}, n.list.Refetch)
		}}
	}
	return row
}

// noticeText says when a message is sent, and what the notification is called.
func noticeText(cx *core.Scope, n Notification) string {
	var parts []string
	for _, kind := range []struct {
		actions []string
		name    string
	}{{CreateActions, locales.ObjectStored(cx)}, {DeleteActions, locales.ObjectDeleted(cx)}} {
		some := slices.DeleteFunc(slices.Clone(kind.actions), func(a string) bool { return !slices.Contains(n.Actions, a) })
		if len(some) == len(kind.actions) {
			some = []string{kind.name}
		}
		parts = append(parts, some...)
	}
	for _, a := range n.Actions {
		if !slices.Contains(CreateActions, a) && !slices.Contains(DeleteActions, a) {
			parts = append(parts, a)
		}
	}
	parts = append(parts, keysText(cx, n.Prefix, n.Suffix))
	if n.Description != "" {
		parts = append(parts, n.Description)
	}
	return strings.Join(parts, " · ")
}

// keysText says which keys start with prefix and end with suffix.
func keysText(cx *core.Scope, prefix, suffix string) string {
	if prefix == "" && suffix == "" {
		return locales.EveryObject(cx)
	}
	return prefix + "…" + suffix
}

// form asks for the queue, what to tell it and of which objects.
func (n *notices) form(cx *core.Scope) core.Node {
	queue, prefix, suffix := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	stored, deleted := core.NewSignal(cx, true), core.NewSignal(cx, false)
	core.Watch(cx, n.adding.Get, func(open bool) {
		if open {
			for _, text := range []*core.Signal[string]{queue, prefix, suffix} {
				text.Set("")
			}
			stored.Set(true)
			deleted.Set(false)
		}
	})
	choices := core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, n.adding.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]queues.Queue, error) {
		return queues.NewClient(n.Session).List(ctx, n.AccountID)
	})
	return kit.Form{Open: n.adding, Title: locales.AddNotification(cx), Action: locales.Add(cx), TestID: "notification-form", Reload: n.list.Refetch, Done: n.list.Refetch,
		Valid: func() bool { return strings.TrimSpace(queue.Get()) != "" && (stored.Get() || deleted.Get()) },
		Submit: func() func(ctx context.Context) error {
			one := Notification{QueueID: strings.TrimSpace(queue.GetUntracked()), Prefix: prefix.GetUntracked(), Suffix: suffix.GetUntracked()}
			if stored.GetUntracked() {
				one.Actions = append(one.Actions, CreateActions...)
			}
			if deleted.GetUntracked() {
				one.Actions = append(one.Actions, DeleteActions...)
			}
			return func(ctx context.Context) error { return n.client.AddNotification(ctx, n.AccountID, n.bucket.Ref, one) }
		},
		Fields: []core.Node{
			queueField(cx, queue, choices),
			kit.Field{Label: locales.Events(cx), Control: core.VStack(core.Style{Gap: 8},
				ui.Checkbox{Text: locales.ObjectStored(cx), Checked: stored.Get, OnChange: stored.Set, TestID: "notify-stored"},
				ui.Checkbox{Text: locales.ObjectDeleted(cx), Checked: deleted.Get, OnChange: deleted.Set, TestID: "notify-deleted"})},
			kit.TextField(locales.KeyStarts(cx), prefix, ui.Input{Placeholder: "images/", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "notify-prefix"}),
			kit.TextField(locales.KeyEnds(cx), suffix, ui.Input{Placeholder: ".jpg", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "notify-suffix"}),
		}}
}

// queueField picks one of the account's queues, or takes the ID of one where the list does not come, as for a token that may not read it.
func queueField(cx *core.Scope, id *core.Signal[string], choices *core.Resource[[]queues.Queue]) core.Node {
	return core.Show{When: func() bool { return choices.Err() != nil && !choices.Loading() },
		Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 6}, kit.TextField(locales.QueueID(cx), id, ui.Input{NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "notify-queue"}),
				core.Text{TestID: "no-queues", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
					if err := choices.Err(); err != nil {
						return kit.Explain(cx, err)
					}
					return ""
				}})
		},
		Else: func(cx *core.Scope) core.Node {
			options := func() []ui.Option[string] {
				var list []ui.Option[string]
				all, _ := choices.Get()
				for _, q := range all {
					list = append(list, ui.Option[string]{Value: q.ID, Label: q.Name})
				}
				return list
			}
			return kit.Field{Label: locales.Queue(cx), Control: ui.Select[string]{Label: locales.Queue(cx), OptionsFunc: options, Value: id.Get, OnChange: id.Set, Searchable: true, Disabled: func() bool { return len(options()) == 0 },
				Style: core.Style{Width: core.Pct(100)}, TestID: "notify-queue", PlaceholderFunc: func() string {
					if _, ok := choices.Get(); ok && len(options()) == 0 {
						return locales.NoQueues(cx)
					}
					return locales.ChooseQueue(cx)
				}}}
		}}
}
