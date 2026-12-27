package members

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members/locales"
)

// form is the page that invites someone, or changes the roles of old, whose ID is empty for an invitation.
type form struct {
	*page
	cx    *core.Scope
	old   Member
	saved func(Member)
	// reload is the route's.
	reload func()

	roles *core.Resource[[]Role]
	names *core.Resource[map[string]string]

	email, query *core.Signal[string]
	// picked are the roles' IDs.
	picked *core.Signal[[]string]
	saving *kit.Task
	// closed is whether the form is gone, so that nothing closes the page behind it.
	closed bool
}

func newForm(p *page, cx *core.Scope, r route) *form {
	f := &form{page: p, cx: cx, old: r.member, saved: r.saved, reload: r.reload, email: core.NewSignal(cx, ""), query: core.NewSignal(cx, ""), picked: core.NewSignalFunc(cx, ids(r.member.AccountRoles()), nil), saving: kit.NewTask(cx)}
	cx.Cleanup(func() { f.closed = true })
	f.roles = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Role, error) {
		return p.client.Roles(ctx, p.AccountID)
	})
	f.names = p.namesOf(cx, f.old.kept)
	return f
}

func ids(roles []Role) []string {
	list := make([]string, len(roles))
	for i, r := range roles {
		list[i] = r.ID
	}
	return list
}

// sameRoles reports whether a and b are the same roles, in whatever order.
func sameRoles(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(id string) bool { return !slices.Contains(b, id) })
}

// offers are the roles to choose from, those the member has first. A deprecated one can only be kept.
func (f *form) offers() []Role {
	list := f.old.AccountRoles()
	known, _ := f.roles.Get()
	for _, r := range known {
		if !r.Deprecated && !holds(list, r.ID) {
			list = append(list, r)
		}
	}
	return list
}

// next are the roles the form gives.
func (f *form) next() []Role {
	picked := f.picked.Get()
	return slices.DeleteFunc(f.offers(), func(r Role) bool { return !slices.Contains(picked, r.ID) })
}

func (f *form) address() string { return strings.TrimSpace(input.Narrow(f.email.Get())) }

func (f *form) changed() bool {
	return f.address() != "" || !sameRoles(f.picked.Get(), ids(f.old.AccountRoles()))
}

func (f *form) valid() bool {
	if f.old.ID == "" {
		return ValidEmail(f.address()) && len(f.next()) > 0
	}
	return f.changed() && len(f.next())+len(f.old.kept()) > 0
}

// save asks first when what it changes could shut out the person signed in, or leave the account without anyone who can manage it.
func (f *form) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	cx, next := f.page.cx, core.Untracked(f.cx, f.next)
	loses := slices.ContainsFunc(f.old.AccountRoles(), func(r Role) bool { return !holds(next, r.ID) }) && !slices.ContainsFunc(next, Role.Super)
	self, known := f.self(f.old)
	var text []string
	switch {
	case !loses:
	case self:
		text = append(text, locales.OwnRoles(cx))
	case !known && f.old.Status == Accepted:
		text = append(text, locales.MaybeOwnRoles(cx))
	}
	if loses && f.lastSuper(f.old) {
		text = append(text, locales.LastSuper(cx))
	}
	if len(text) == 0 {
		f.send()
		return
	}
	f.confirm.Ask(locales.SaveTitle(cx, f.old.Name()), kit.Sentences(text...), kit.SaveLabel(cx), func(context.Context) error { return nil }, f.send)
}

func (f *form) send() {
	if f.closed || !core.Untracked(f.cx, f.valid) {
		return
	}
	cx, changed := f.page.cx, locales.Changed(f.page.cx)
	email, next, had := core.Untracked(f.cx, f.address), core.Untracked(f.cx, f.next), ids(f.old.AccountRoles())
	var member Member
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			member, err = f.client.Invite(ctx, f.AccountID, email, next)
			return err
		}
		member, err = f.client.SetRoles(ctx, f.AccountID, f.old.ID, func(now []Role) ([]Role, error) {
			if !sameRoles(ids(now), had) && !sameRoles(ids(now), ids(next)) {
				return nil, errors.New(changed)
			}
			return next, nil
		})
		return err
	}, func() {
		kit.Put(cx, f.members, member, func(m Member) string { return m.ID })
		f.members.Refetch()
		f.close()
		if f.old.ID == "" {
			kit.Notify(cx, locales.Sent(cx))
			return
		}
		f.saved(member)
		kit.Notify(cx, locales.Saved(cx))
	})
}

// close takes the form's page away, once.
func (f *form) close() {
	if !f.closed {
		f.closed = true
		f.nav.Remove(func(r route) bool { return r.edit })
	}
}

// leave goes back, and asks first when that loses what was entered.
func (f *form) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.close()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, func() {
		// The change may have been made although its answer never came.
		unsure := f.saving.Unsure()
		f.close()
		if unsure {
			f.members.Refetch()
			if f.reload != nil {
				f.reload()
			}
		}
	})
}

func (f *form) screen(cx *core.Scope) base.NavPage {
	title, action := f.old.Name(), kit.SaveLabel(cx)
	if f.old.ID == "" {
		title, action = locales.Invite(cx), locales.Send(cx)
	}
	save := ui.Button{Text: action, Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"}
	body := kit.Async[[]Role]{Resource: f.roles, Then: func(cx *core.Scope, _ func() []Role) core.Node { return f.fields(cx) }}
	return kit.Page{Title: title, Body: body, Back: f.leave, Unsaved: f.changed, Actions: []core.Node{save}, TestID: "member-form"}.Screen(cx)
}

func (f *form) fields(cx *core.Scope) core.Node {
	parts := []core.Node{core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
	}}}
	if f.old.ID == "" {
		parts = append(parts, kit.TextField(locales.Email(cx), f.email, ui.Input{Placeholder: "name@example.com", AutoFocus: true, KeyboardType: core.KeyboardEmail, MaxLength: emailLimit, TestID: "form-email"}))
	}
	if kept := f.old.kept(); len(kept) > 0 {
		parts = append(parts, core.Text{Content: locales.Kept(cx), Style: ui.TypeLabel, TestID: "kept"}, policies(cx, kept, f.names))
	}
	matching := func() []Role {
		q := f.query.Get()
		return slices.DeleteFunc(f.offers(), func(r Role) bool { return !kit.Matches(q, r.Name, r.Description) })
	}
	parts = append(parts, core.VStack(core.Style{Gap: 10}, core.HStack(core.Style{}, kit.Search(cx, f.query, locales.SearchRoles(cx))),
		core.Show{When: func() bool { return len(matching()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.WholeAccount(cx), Children: []core.Node{core.Each(matching, func(r Role) string { return r.ID }, func(cx *core.Scope, item func() Role, _ func() int) core.Node {
				return f.choice(core.Untracked(cx, item))
			})}}
		}, Else: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoRole(cx), TestID: "no-role"}
		}}))
	return kit.Scroll(parts...)
}

// choice is a role to tick, with the whole row to press.
func (f *form) choice(r Role) core.Node {
	texts := []core.Node{core.Text{Content: r.Name, Style: ui.TypeBody}}
	label := r.Name
	if r.Description != "" {
		texts = append(texts, core.Text{Content: r.Description, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
		label += ", " + r.Description
	}
	return ui.Checkbox{Label: label, TestID: "role", Style: core.Style{Gap: 12, Padding: core.Symmetric(8, 12)},
		Children: []core.Node{core.VStack(core.Style{Gap: 1, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, texts...)},
		Checked:  func() bool { return slices.Contains(f.picked.Get(), r.ID) },
		OnChange: func(on bool) {
			list := slices.DeleteFunc(slices.Clone(f.picked.GetUntracked()), func(id string) bool { return id == r.ID })
			if on {
				list = append(list, r.ID)
			}
			f.picked.Set(list)
		}}
}
