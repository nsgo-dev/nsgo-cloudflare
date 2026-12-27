package secretsstore

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore/locales"
)

// detail is the page of a secret.
func (p *page) detail(cx *core.Scope, s Secret) base.NavPage {
	secret := core.NewResourceWithValue(cx, s, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Secret, error) {
		return p.client.Get(ctx, p.AccountID, s.StoreID, s.ID)
	})
	now := func() Secret { v, _ := secret.Get(); return v }
	p.form.follow(cx, s.ID, secret)
	menu := core.NewSignal(cx, false)
	act := func(k kind) func() { return func() { p.form.show(k, core.Untracked(cx, now)) } }
	body := kit.Async[Secret]{Resource: secret, Then: func(cx *core.Scope, _ func() Secret) core.Node {
		row := func(title string, value func() string) core.Node { return ui.FormRow{Title: title, DetailFunc: value} }
		return kit.Scroll(
			ui.FormSection{Children: []core.Node{
				kit.Value(cx, locales.Name(cx), func() string { return now().Name }),
				row(locales.Services(cx), func() string { return scopesText(cx, now().Scopes) }),
				core.Show{When: func() bool { return now().Comment != "" }, Then: func(cx *core.Scope) core.Node {
					return row(locales.Comment(cx), func() string { return now().Comment })
				}},
				ui.FormRow{Title: locales.Status(cx), Value: func() string { return statusText(cx, now().Status) }},
				ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, now().Created) }},
				ui.FormRow{Title: locales.Modified(cx), Value: func() string { return kit.Time(cx, now().Modified) }},
			}},
			ui.FormSection{Title: locales.Ids(cx), Children: []core.Node{
				id(cx, locales.SecretId(cx), func() string { return now().ID }),
				id(cx, locales.StoreId(cx), func() string { return s.StoreID }),
			}},
		)
	}}
	rotate := ui.Button{Text: locales.Rotate(cx), Icon: lucide.KeyRound, TestID: "rotate", OnPress: act(rotates)}
	return kit.Page{TitleFunc: func() string { return now().Name }, Back: func() { p.nav.Pop(1) }, TestID: "secret-page", Body: body, Actions: []core.Node{
		kit.Refresh(cx, secret.Loading, secret.Refetch),
		kit.More(menu, locales.More(cx), kit.InDashboard(cx, kit.DashSecretsStore.In(p.AccountID)),
			ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, TestID: "edit", OnSelect: act(edits)},
			ui.MenuItem{Text: locales.Duplicate(cx), Icon: lucide.CopyPlus, TestID: "duplicate", OnSelect: act(duplicates)},
			ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() { p.delete(core.Untracked(cx, now)) }}),
		// Beside its words a narrow window has no room for the secret's name.
		core.Show{When: func() bool { return cx.Env().Window().Width >= kit.CompactWidth }, Then: func(*core.Scope) core.Node { return rotate }, Else: func(*core.Scope) core.Node {
			alone := rotate
			alone.Icon, alone.Text, alone.Label = nil, locales.RotateShort(cx), rotate.Text
			return alone
		}},
	}}.Screen(cx)
}

// id is a row of an ID to copy, under its title where it has room on a phone.
func id(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Below: core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, title, text)}
}

func (p *page) delete(s Secret) {
	p.confirm.AskTyped(s.Name, locales.DeleteTitle(p.cx, s.Name), locales.DeleteText(p.cx), kit.DeleteLabel(p.cx),
		func(ctx context.Context) error { return p.client.Delete(ctx, p.AccountID, s.StoreID, s.ID) },
		func() {
			kit.Notify(p.cx, locales.SecretDeleted(p.cx))
			p.changed()
			p.nav.Remove(func(r route) bool { return r.secret.ID == s.ID })
		})
}

// kind is what a form does.
type kind int

const (
	creates kind = iota
	edits
	duplicates
	rotates
)

// request is what a form is open for: what it does, and the secret it does it to.
type request struct {
	kind   kind
	secret Secret
}

// form is the dialog that writes a secret.
type form struct {
	p       *page
	open    *core.Signal[bool]
	request *core.Signal[request]
	// value goes with the dialog.
	name, value, comment *core.Signal[string]
	// lines takes a value of several lines, such as a private key, which a masked field cannot.
	lines *core.Signal[bool]
	// inherit is the store's scopes, in place of scopes.
	inherit *core.Signal[bool]
	scopes  *core.Signal[[]string]
	// pages are the secrets that have a page, by their IDs.
	pages map[string]*core.Resource[Secret]
}

func newForm(p *page) *form {
	cx := p.cx
	f := &form{p: p, open: core.NewSignal(cx, false), request: core.NewSignalFunc(cx, request{}, nil), name: core.NewSignal(cx, ""), value: core.NewSignal(cx, ""), comment: core.NewSignal(cx, ""),
		lines: core.NewSignal(cx, false), inherit: core.NewSignal(cx, false), scopes: core.NewSignalFunc(cx, []string{}, nil), pages: map[string]*core.Resource[Secret]{}}
	cx.Effect(func() {
		if !f.open.Get() {
			f.value.Set("")
		}
	})
	return f
}

// follow has page show the secret id as a form saves it, for as long as cx lives.
func (f *form) follow(cx *core.Scope, id string, page *core.Resource[Secret]) {
	f.pages[id] = page
	cx.Cleanup(func() { delete(f.pages, id) })
}

func (f *form) show(k kind, s Secret) {
	f.request.Set(request{k, s})
	name := s.Name
	if k == duplicates {
		// Two secrets cannot have one name.
		name += "_COPY"
	}
	f.name.Set(name)
	f.value.Set("")
	f.comment.Set(s.Comment)
	f.lines.Set(false)
	f.inherit.Set(s.Scopes == nil)
	f.scopes.Set(append([]string{}, s.Scopes...))
	f.open.Set(true)
}

// chosen are the fields' scopes.
func (f *form) chosen() []string {
	if f.inherit.Get() {
		return nil
	}
	return f.scopes.Get()
}

// Render implements core.Node.
func (f *form) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		r := f.request.Get()
		title, action, done := locales.Add(cx), locales.Create(cx), locales.SecretCreated(cx)
		switch r.kind {
		case edits:
			title, action, done = locales.Edit(cx), kit.SaveLabel(cx), locales.Saved(cx)
		case duplicates:
			title, action = locales.DuplicateOf(cx, r.secret.Name), locales.Duplicate(cx)
		case rotates:
			title, action, done = locales.RotateOf(cx, r.secret.Name), locales.Rotate(cx), locales.Rotated(cx)
		}
		var fields []core.Node
		if r.kind == creates || r.kind == duplicates {
			bad := func() bool { n := strings.TrimSpace(f.name.Get()); return n != "" && !ValidName(n) }
			name := kit.TextField(locales.Name(cx), f.name, ui.Input{Placeholder: "API_KEY", AutoFocus: true, Invalid: bad, TestID: "secret-name"})
			name.Rule = locales.NameRule(cx)
			fields = append(fields, name)
		}
		if r.kind == creates || r.kind == rotates {
			fields = append(fields, f.valueField(cx, r.kind == rotates))
		}
		if r.kind == rotates {
			fields = append(fields, core.Text{Content: locales.RotateNote(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		if r.kind != rotates {
			fields = append(fields, f.scopeField(cx, r.secret), kit.TextField(locales.Comment(cx), f.comment, ui.Input{TestID: "secret-comment"}))
		}
		var saved Secret
		reload := func() {
			f.p.changed()
			if page := f.pages[r.secret.ID]; page != nil {
				page.Refetch()
			}
		}
		return kit.Form{Open: f.open, Title: title, Action: action, TestID: "secret-form", Fields: fields, Reload: reload, Valid: func() bool { return f.valid(r) },
			Submit: func() func(ctx context.Context) error {
				send := f.submit(r)
				return func(ctx context.Context) (err error) { saved, err = send(ctx); return err }
			},
			Done: func() {
				kit.Notify(f.p.cx, done)
				kit.Put(f.p.cx, f.p.secrets, saved, func(s Secret) string { return s.ID })
				f.p.changed()
				if r.kind == creates || r.kind == duplicates {
					f.p.nav.Push(route{saved})
				} else if page := f.pages[saved.ID]; page != nil {
					kit.Settle(f.p.cx, page, saved)
				}
			}}
	})
}

func (f *form) valueField(cx *core.Scope, focus bool) core.Node {
	long := func() bool { return len(f.value.Get()) > MaxValue }
	return core.VStack(core.Style{Gap: 10},
		core.Dynamic(func(cx *core.Scope) core.Node {
			in := ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, AutoFocus: focus, Invalid: long, TestID: "secret-value"}
			if f.lines.Get() {
				in = ui.Input{Multiline: true, Invalid: long, TestID: "secret-value", Style: core.Style{MinHeight: core.Pt(96), MaxHeight: core.Pt(160), FontFamily: ui.Mono, FontSize: 12}}
			}
			value := kit.TextField(locales.Value(cx), f.value, in)
			value.Rule = locales.ValueRule(cx, kit.Count(cx, MaxValue))
			return value
		}),
		core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.Lines(cx), Style: ui.TypeBody},
			ui.Switch{Label: locales.Lines(cx), Checked: f.lines.Get, OnChange: f.lines.Set, TestID: "secret-lines"}))
}

// scopeField picks the services that can use the secret, with those s has though this package does not know them.
func (f *form) scopeField(cx *core.Scope, s Secret) core.Node {
	offered := slices.Clone(Scopes)
	for _, scope := range s.Scopes {
		if !slices.Contains(offered, scope) {
			offered = append(offered, scope)
		}
	}
	return kit.Field{Label: locales.Services(cx), Control: core.VStack(core.Style{Gap: 8},
		ui.Checkbox{Text: locales.Inherited(cx), Checked: f.inherit.Get, OnChange: f.inherit.Set, TestID: "scope-inherit"},
		core.Show{When: func() bool { return !f.inherit.Get() }, Then: func(cx *core.Scope) core.Node {
			boxes := make([]core.Node, len(offered))
			for i, scope := range offered {
				boxes[i] = core.VStack(core.Style{Width: core.Pct(50)}, ui.Checkbox{Text: scopeName(cx, scope), Checked: func() bool { return slices.Contains(f.scopes.Get(), scope) }, TestID: "scope-" + scope, OnChange: func(on bool) {
					next := slices.DeleteFunc(slices.Clone(f.scopes.GetUntracked()), func(o string) bool { return o == scope })
					if on {
						next = append(next, scope)
					}
					f.scopes.Set(next)
				}})
			}
			return core.HStack(core.Style{RowGap: 8, Wrap: core.Wrap}, boxes...)
		}},
	)}
}

// valid holds the button until Cloudflare can take the fields of r.
func (f *form) valid(r request) bool {
	value := func() bool { return f.value.Get() != "" && len(f.value.Get()) <= MaxValue }
	// Cloudflare documents that a secret can be for no service, but its API has been seen to refuse one. One that is stays editable.
	services := func() bool {
		return f.inherit.Get() || len(f.scopes.Get()) > 0 || r.kind == edits && r.secret.Scopes != nil && len(r.secret.Scopes) == 0
	}
	switch r.kind {
	case rotates:
		return value()
	case edits:
		return services() && (typed(f.comment.Get(), r.secret.Comment) != r.secret.Comment || !SameScopes(f.chosen(), r.secret.Scopes))
	case duplicates:
		return services() && ValidName(strings.TrimSpace(f.name.Get())) && strings.TrimSpace(f.name.Get()) != r.secret.Name
	}
	return services() && ValidName(strings.TrimSpace(f.name.Get())) && value()
}

// submit reads the fields into the request that does r.
func (f *form) submit(r request) func(ctx context.Context) (Secret, error) {
	p, old := f.p, r.secret
	next := Secret{Name: strings.TrimSpace(f.name.GetUntracked()), Comment: typed(f.comment.GetUntracked(), old.Comment), Scopes: core.Untracked(p.cx, f.chosen)}
	value, store := f.value.GetUntracked(), core.Untracked(p.cx, p.store).ID
	taken, changed := errors.New(locales.NameTaken(p.cx, next.Name)), errors.New(locales.Changed(p.cx))
	unique := func(s Secret, err error) (Secret, error) {
		if NameTaken(err) {
			err = taken
		}
		return s, err
	}
	switch r.kind {
	case edits:
		return func(ctx context.Context) (Secret, error) {
			return p.client.Update(ctx, p.AccountID, old.StoreID, old.ID, func(now *Secret) error {
				if !merge(now, old, next) {
					return changed
				}
				return nil
			})
		}
	case duplicates:
		return func(ctx context.Context) (Secret, error) {
			return unique(p.client.Duplicate(ctx, p.AccountID, old.StoreID, old.ID, next))
		}
	case rotates:
		return func(ctx context.Context) (Secret, error) {
			return p.client.Rotate(ctx, p.AccountID, old.StoreID, old.ID, value)
		}
	}
	return func(ctx context.Context) (Secret, error) {
		return unique(p.client.Create(ctx, p.AccountID, store, next, value))
	}
}

// typed is a field's text without the spaces around it, unless it is the one the secret has.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// merge puts into now what the form changed from old to next, and reports false when that was changed elsewhere too.
func merge(now *Secret, old, next Secret) bool {
	if !SameScopes(next.Scopes, old.Scopes) && !SameScopes(next.Scopes, now.Scopes) {
		if !SameScopes(now.Scopes, old.Scopes) {
			return false
		}
		now.Scopes = next.Scopes
	}
	if next.Comment != old.Comment && next.Comment != now.Comment {
		if now.Comment != old.Comment {
			return false
		}
		now.Comment = next.Comment
	}
	return true
}
