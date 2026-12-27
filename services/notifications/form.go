package notifications

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications/locales"
)

// policyForm is the page that adds a notification, or edits old when it has an ID.
type policyForm struct {
	*page
	cx  *core.Scope
	old Policy

	name, description *core.Signal[string]
	filters           *core.Signal[map[string][]string]
	emails            *kit.Tags
	hooks, services   *core.Signal[[]string]
	saving, testing   *kit.Task
	// gone is set once the page is.
	gone bool
}

func newPolicyForm(p *page, cx *core.Scope, o Policy) *policyForm {
	p.want(tabWebhooks, tabPagerDuty)
	list := func(of []string) *core.Signal[[]string] { return core.NewSignalFunc(cx, of, slices.Equal[[]string]) }
	f := &policyForm{page: p, cx: cx, old: o, name: core.NewSignal(cx, o.Name), description: core.NewSignal(cx, o.Description), filters: core.NewSignalFunc(cx, o.Filters, nil),
		emails: kit.NewTags(cx, o.To.Emails, cleanEmails), hooks: list(o.To.Webhooks), services: list(o.To.PagerDuty), saving: kit.NewTask(cx), testing: kit.NewTask(cx)}
	cx.Cleanup(func() { f.gone = true })
	return f
}

// trimmed is text without the spaces around it, or was when nobody touched it.
func trimmed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// next is the notification the fields describe.
func (f *policyForm) next() Policy {
	o := f.old
	o.Name, o.Description = trimmed(f.name.Get(), o.Name), trimmed(f.description.Get(), o.Description)
	o.To = Recipients{Emails: f.emails.Get(), Webhooks: f.hooks.Get(), PagerDuty: f.services.Get()}
	o.Filters = map[string][]string{}
	for key, values := range f.filters.Get() {
		var clean []string
		for _, v := range values {
			// What is typed into a field of one value keeps its spaces until here.
			if v = strings.TrimSpace(v); v == "" {
				continue
			}
			// A Chinese or Japanese input method may write a number in its wide form.
			if n := input.Narrow(v); n != v {
				if _, err := strconv.ParseFloat(n, 64); err == nil {
					v = n
				}
			}
			clean = append(clean, v)
		}
		if len(clean) > 0 {
			o.Filters[key] = clean
		}
	}
	return o
}

// same reports whether a and b hold the same, in whatever order: neither recipients nor filters have one.
func same(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func sameFilters(a, b map[string][]string) bool { return maps.EqualFunc(a, b, same) }

func (f *policyForm) changed() bool {
	next := f.next()
	return next.Name != f.old.Name || next.Description != f.old.Description || !sameFilters(next.Filters, filled(f.old.Filters)) || !same(next.To.Emails, f.old.To.Emails) ||
		!same(next.To.Webhooks, f.old.To.Webhooks) || !same(next.To.PagerDuty, f.old.To.PagerDuty)
}

// badEmail is the first address of list that is none, but for those the notification already has.
func (f *policyForm) badEmail(list []string) string {
	if i := slices.IndexFunc(list, func(e string) bool { return !validEmail(e) && !slices.Contains(f.old.To.Emails, e) }); i >= 0 {
		return list[i]
	}
	return ""
}

// split takes apart what was typed or pasted as one tag though it has several: the field itself knows no comma but the ASCII one.
func split(tags []string, separators string) []string {
	var list []string
	for _, tag := range tags {
		for _, part := range strings.FieldsFunc(tag, func(r rune) bool { return strings.ContainsRune(separators, r) }) {
			if part = strings.TrimSpace(part); part != "" && !slices.Contains(list, part) {
				list = append(list, part)
			}
		}
	}
	return list
}

// cleanEmails are the addresses in what was typed or pasted, each once.
func cleanEmails(tags, _ []string) []string {
	var list []string
	for _, e := range split(tags, " \t\u3000,;，；、") {
		if e = input.Narrow(e); !slices.Contains(list, e) {
			list = append(list, e)
		}
	}
	return list
}

func validEmail(address string) bool {
	name, host, ok := strings.Cut(address, "@")
	return ok && name != "" && strings.Contains(strings.Trim(host, "."), ".") && !strings.ContainsAny(address, " \t") && !strings.Contains(host, "@")
}

// valid holds what Cloudflare would refuse, unless the notification was so before.
func (f *policyForm) valid() bool {
	next := f.next()
	t, _ := f.typeOf(f.old.Type)
	for _, o := range t.Filters {
		n := len(next.Filters[o.Key])
		if (n < o.Min || o.Max > 0 && n > o.Max) && (f.old.ID == "" || !same(next.Filters[o.Key], f.old.Filters[o.Key])) {
			return false
		}
	}
	return next.Name != "" && f.badEmail(next.To.Emails) == "" && (!next.To.None() || len(f.old.Others) > 0 || f.old.ID != "" && f.old.To.None()) && (f.old.ID == "" || f.changed())
}

// merge puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Policy, old, next Policy) bool {
	text := func(a, b string) bool { return a == b }
	return change(&now.Name, old.Name, next.Name, text) && change(&now.Description, old.Description, next.Description, text) && change(&now.Filters, filled(old.Filters), next.Filters, sameFilters) &&
		change(&now.To.Emails, old.To.Emails, next.To.Emails, same) && change(&now.To.Webhooks, old.To.Webhooks, next.To.Webhooks, same) && change(&now.To.PagerDuty, old.To.PagerDuty, next.To.PagerDuty, same)
}

func change[T any](now *T, old, next T, equal func(a, b T) bool) bool {
	if equal(next, old) || equal(next, *now) {
		return true
	}
	if !equal(*now, old) {
		return false
	}
	*now = next
	return true
}

func (f *policyForm) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	next, changed := core.Untracked(f.cx, f.next), locales.Changed(f.cx)
	var saved Policy
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			_, err = f.client.Create(ctx, f.AccountID, next)
			return err
		}
		saved, err = f.client.Update(ctx, f.AccountID, f.old.ID, func(now *Policy) error {
			if !merge(now, f.old, next) {
				return errors.New(changed)
			}
			return nil
		})
		return err
	}, func() {
		kit.Put(f.page.cx, f.policies, saved, func(p Policy) string { return p.ID })
		f.close(locales.Saved(f.page.cx))
	})
}

// close goes back to the list, which loads again, and says what was done.
func (f *policyForm) close(done string) {
	kit.Notify(f.page.cx, done)
	f.nav.Remove(func(r route) bool { return r.pick || r.form != nil })
	f.policies.Refetch()
}

func (f *policyForm) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.nav.Pop(1)
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, func() {
		// A save that was under way may have closed the page while the question stood.
		if f.gone {
			return
		}
		unsure := f.saving.Unsure()
		f.nav.Pop(1)
		if unsure {
			f.policies.Refetch()
		}
	})
}

func (f *policyForm) remove() {
	cx, name := f.page.cx, f.old.Name
	f.confirm.Ask(locales.DeleteTitle(cx, name), locales.DeleteText(cx), kit.DeleteLabel(cx), func(ctx context.Context) error { return f.client.Delete(ctx, f.AccountID, f.old.ID) }, func() { f.close(locales.Deleted(cx)) })
}

func (f *policyForm) test() {
	f.testing.Run(func(ctx context.Context) error { return f.client.Test(ctx, f.AccountID, f.old.ID) }, func() { kit.Notify(f.page.cx, locales.Tested(f.page.cx)) })
}

func (f *policyForm) screen(cx *core.Scope) base.NavPage {
	title := locales.Add(cx)
	var actions []core.Node
	if f.old.ID != "" {
		title = locales.Edit(cx)
		actions = append(actions,
			// It goes to who is told now, not to who the fields say.
			ui.IconButton{Icon: lucide.Send, Label: locales.Test(cx), Disabled: func() bool { return f.testing.Busy() || f.changed() }, OnPress: f.test, TestID: "form-test"},
			ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: f.remove, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"})
	muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})
	return kit.Page{Title: title, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: "policy-form", Body: kit.Scroll(
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
		}},
		core.VStack(core.Style{Gap: 2},
			core.Text{ContentFunc: func() string { return f.typeText(f.old.Type) }, Style: ui.TypeTitle, TestID: "form-type"},
			core.Show{When: func() bool { t, _ := f.typeOf(f.old.Type); return t.Description != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { t, _ := f.typeOf(f.old.Type); return t.Description }, Style: muted}
			}}),
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "form-name"}),
		kit.TextField(locales.Optional(cx, locales.Description(cx)), f.description, ui.Input{TestID: "form-description"}),
		kit.Async[[]AlertType]{Resource: f.types, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, _ func() []AlertType) core.Node { return f.filterFields(cx) }},
		core.Text{Content: locales.Recipients(cx), Style: ui.TypeLabel, Role: core.RoleHeader},
		f.emailField(cx), f.hooksField(cx), f.servicesField(cx),
		core.Show{When: func() bool { return len(f.old.Others) > 0 }, Then: func(cx *core.Scope) core.Node {
			ways := make([]string, len(f.old.Others))
			for i, way := range f.old.Others {
				ways[i] = plain(way)
			}
			return core.Text{Content: locales.Others(cx, strings.Join(ways, ", ")), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "form-others"}
		}},
	)}.Screen(cx)
}

// full is a control as wide as its page.
var full = core.Style{Width: core.Pct(100)}

func (f *policyForm) emailField(cx *core.Scope) core.Node {
	return kit.Field{Label: locales.Emails(cx), Control: core.VStack(core.Style{Gap: 6},
		f.emails.Input(ui.TagInput{Placeholder: locales.EmailHint(cx), Label: locales.Emails(cx), TestID: "form-emails", Style: full, RemoveLabel: func(e string) string { return locales.Remove(cx, e) }}),
		core.Show{When: func() bool { return f.badEmail(f.emails.Entered()) != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return locales.BadEmail(cx, f.badEmail(f.emails.Entered())) }, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "bad-email"}
		}})}
}

func (f *policyForm) hooksField(cx *core.Scope) core.Node {
	return kit.Field{Label: locales.Webhooks(cx), Control: kit.Async[[]Webhook]{Resource: f.webhooks, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, get func() []Webhook) core.Node {
		return checks(func() []Choice {
			var list []Choice
			for _, w := range get() {
				list = append(list, Choice{w.ID, w.Name})
			}
			return list
		}, f.hooks, core.Text{Content: locales.NoWebhooks(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}, "form-webhook")
	}}}
}

// servicesField shows only where PagerDuty is connected, or was.
func (f *policyForm) servicesField(cx *core.Scope) core.Node {
	return kit.Async[[]Service]{Resource: f.page.services, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, get func() []Service) core.Node {
		return core.Show{When: func() bool { return len(get()) > 0 || len(f.old.To.PagerDuty) > 0 }, Then: func(cx *core.Scope) core.Node {
			return kit.Field{Label: locales.PagerDuty(cx), Control: checks(func() []Choice {
				var list []Choice
				for _, s := range get() {
					list = append(list, Choice(s))
				}
				return list
			}, f.services, nil, "form-pagerduty")}
		}}
	}}
}

// withChosen is list with what is chosen and not in it, such as a webhook that was deleted, by its ID.
func withChosen(list []Choice, chosen []string) []Choice {
	list = slices.Clone(list)
	for _, id := range chosen {
		if !slices.ContainsFunc(list, func(c Choice) bool { return c.ID == id }) {
			list = append(list, Choice{id, id})
		}
	}
	return list
}

// checks is a checkbox for each of offered, kept in chosen, or none where there is nothing to choose. What was chosen as it shows stays to be ticked again.
func checks(offered func() []Choice, chosen *core.Signal[[]string], none core.Node, testID string) core.Node {
	was := chosen.GetUntracked()
	items := func() []Choice { return withChosen(offered(), was) }
	boxes := core.Each(items, func(c Choice) string { return c.ID }, func(cx *core.Scope, item func() Choice, _ func() int) core.Node {
		return ui.Checkbox{TextFunc: func() string { return item().Name }, Checked: func() bool { return slices.Contains(chosen.Get(), item().ID) }, TestID: testID, OnChange: func(on bool) {
			chosen.Set(with(chosen.GetUntracked(), core.Untracked(cx, item).ID, on))
		}}
	})
	return core.Show{When: func() bool { return len(items()) > 0 }, Then: func(*core.Scope) core.Node { return core.VStack(core.Style{Gap: 8}, boxes) }, Else: func(*core.Scope) core.Node {
		if none == nil {
			return core.Group{}
		}
		return none
	}}
}
