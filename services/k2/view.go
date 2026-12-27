package k2

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/k2/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's K2 streams with their settings and subscriptions, and creates, edits and deletes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the stream with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the navigation stack: the list when its stream has no ID.
type route struct{ stream Stream }

type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	streams *core.Resource[[]Stream]
	query   *core.Signal[string]
	confirm *kit.Confirm
	form    *form
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.streams = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Stream, error) {
		return p.client.Streams(ctx, v.AccountID)
	})
	p.form = newForm(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.streams, func(s Stream) route { return route{s} }), func(r route) kit.Item { return kit.Item{ID: r.stream.ID, Name: r.stream.Name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.stream.ID != "" {
			return newDetail(p, cx, r.stream).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form, p.confirm}}
}

// inputsText says who writes to a stream.
func inputsText(cx *core.Scope, s Settings) string {
	switch {
	case s.Workers && s.HTTP.Enabled:
		return locales.WorkersAndHttp(cx)
	case s.HTTP.Enabled:
		return "HTTP"
	case s.Workers:
		return "Workers"
	}
	return "–"
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		p.form.open(Stream{Settings: Settings{Retention: DefaultRetention, Workers: true, HTTP: HTTP{Authentication: true}}}, p.streams.Refetch, func(s Stream) { p.nav.Push(route{s}) })
	}})
	body := kit.Async[[]Stream]{Resource: p.streams, IsEmpty: func(l []Stream) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Radio, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Stream) core.Node {
			shown := func() []Stream {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(s Stream) bool { return !kit.Matches(q, s.Name, s.ID) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Stream]{TestID: "stream", Label: locales.Title(cx), Rows: shown, Key: func(s Stream) string { return s.ID }, OnOpen: func(s Stream) { p.nav.Push(route{s}) },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Stream]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(s Stream) string { return s.Name }), Text: func(s Stream) string { return s.Name }},
						{Title: locales.WrittenBy(cx), Flex: 2, Text: func(s Stream) string { return inputsText(cx, s.Settings) }},
						{Title: locales.Retention(cx), Flex: 2, Compare: kit.ByNumber(func(s Stream) int { return int(s.Retention / time.Second) }), Text: func(s Stream) string { return kit.Length(cx, s.Retention) }},
						{Title: locales.Changed(cx), Width: 120, Trailing: true, Compare: kit.ByTime(func(s Stream) time.Time { return s.Updated }), Text: func(s Stream) string { return kit.Ago(cx, s.Updated) }},
					}})
		}}
	return kit.Page{Title: "K2", TestID: "k2", Body: body, Actions: []core.Node{kit.Refresh(cx, p.streams.Loading, p.streams.Refetch), kit.DashboardMenu(cx, ""), add}}.Screen(cx)
}

// detail is a stream's page.
type detail struct {
	*page
	cx            *core.Scope
	id            string
	stream        *core.Resource[Stream]
	subscriptions *core.Resource[[]Subscription]
}

func newDetail(p *page, cx *core.Scope, s Stream) *detail {
	d := &detail{page: p, cx: cx, id: s.ID}
	d.stream = core.NewResourceWithValue(cx, s, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Stream, error) {
		return p.client.Stream(ctx, p.AccountID, d.id)
	})
	d.subscriptions = kit.NewResource(cx, p.Session, p.AccountID+"/"+d.id, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Subscription, error) {
		return p.client.Subscriptions(ctx, p.AccountID, d.id)
	})
	return d
}

func (d *detail) now() Stream {
	s, _ := d.stream.Get()
	return s
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.form.open(core.Untracked(cx, d.now), func() { d.stream.Refetch(); d.streams.Refetch() }, func(s Stream) {
			kit.Settle(d.cx, d.stream, s)
			kit.Notify(d.cx, locales.Saved(d.cx))
		})
	}}
	refresh := func() { d.stream.Refetch(); d.subscriptions.Refetch() }
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Back: func() { d.nav.Pop(1) }, TestID: "stream-page",
		Body:    kit.Async[Stream]{Resource: d.stream, Then: func(cx *core.Scope, get func() Stream) core.Node { return d.sections(cx, get) }},
		Actions: []core.Node{kit.Refresh(cx, func() bool { return d.stream.Loading() || d.subscriptions.Loading() }, refresh), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx), kit.InDashboard(cx, ""), ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
		name := core.Untracked(cx, d.now).Name
		d.confirm.AskTyped(name, locales.DeleteTitle(d.cx, name), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx), func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.id) }, func() {
			kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
			d.streams.Refetch()
			d.nav.Remove(func(r route) bool { return r.stream.ID == d.id })
		})
	}})
}

func accessText(cx *core.Scope, h HTTP) string {
	switch {
	case !h.Enabled:
		return kit.OnOff(cx, false)
	case h.Authentication:
		return locales.WithToken(cx)
	}
	return locales.Anyone(cx)
}

func originsText(cx *core.Scope, origins []string) string {
	switch {
	case len(origins) == 0:
		return locales.NoOrigins(cx)
	case slices.Contains(origins, "*"):
		return locales.AnyOrigin(cx)
	}
	return strings.Join(origins, ", ")
}

func (d *detail) sections(cx *core.Scope, get func() Stream) core.Node {
	return kit.Scroll(
		ui.FormSection{Title: locales.WrittenBy(cx), Children: []core.Node{
			ui.FormRow{Title: "Workers", Value: func() string { return kit.OnOff(cx, get().Workers) }},
			ui.FormRow{Title: "HTTP", TestID: "http", Value: func() string { return accessText(cx, get().HTTP) }},
			core.Show{When: func() bool { return get().HTTP.Enabled }, Then: func(cx *core.Scope) core.Node {
				// A word stands at the end as the other rows' do; addresses take the room under the title.
				word := func() bool { o := get().HTTP.Origins; return len(o) == 0 || slices.Contains(o, "*") }
				shown := func(here func() bool) func() string {
					return func() string {
						if !here() {
							return ""
						}
						return originsText(cx, get().HTTP.Origins)
					}
				}
				return ui.FormRow{Title: locales.Origins(cx), Value: shown(word), DetailFunc: shown(func() bool { return !word() })}
			}},
		}},
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Retention(cx), Value: func() string { return kit.Length(cx, get().Retention) }},
			ui.FormRow{Title: locales.Endpoint(cx), Below: core.Text{ContentFunc: func() string { return get().Endpoint }, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "endpoint"}, Control: kit.Shared(cx, locales.Endpoint(cx), func() string { return get().Endpoint })},
			kit.Value(cx, locales.Id(cx), func() string { return get().ID }),
			ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, get().Created) }},
			ui.FormRow{Title: locales.Changed(cx), Value: func() string { return kit.Time(cx, get().Updated) }},
		}},
		d.readers(cx))
}

// readers are the stream's subscriptions and how far behind each is.
func (d *detail) readers(cx *core.Scope) core.Node {
	section := func(rows ...core.Node) core.Node {
		return ui.FormSection{Title: locales.Subscriptions(cx), Children: rows, TestID: "subscriptions"}
	}
	return kit.Async[[]Subscription]{Resource: d.subscriptions, Style: core.Style{MinHeight: core.Pt(96)}, IsEmpty: func(l []Subscription) bool { return len(l) == 0 },
		Empty: section(ui.FormRow{Title: locales.NoSubscriptions(cx)}),
		Then: func(cx *core.Scope, get func() []Subscription) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				var rows []core.Node
				for _, s := range get() {
					from := locales.FromEnd(cx)
					if s.FromStart {
						from = locales.FromStart(cx)
					}
					rows = append(rows, ui.FormRow{Title: s.Name, Detail: kit.Sentences(from, locales.SinceTime(cx, kit.Ago(cx, s.Created))), TestID: "subscription", Value: func() string { return lagText(cx, s) }})
				}
				return section(rows...)
			})
		}}
}

func lagText(cx *core.Scope, s Subscription) string {
	switch {
	case s.Lag != Known:
		return "–"
	case s.Behind == 0:
		return locales.UpToDate(cx)
	}
	return locales.Behind(cx, int(s.Behind))
}

// form is the dialog that creates a stream, or edits one that has an ID.
type form struct {
	*page
	shown *core.Signal[bool]
	// old is what the fields started from, saved receives the stream as Cloudflare then keeps it, and reload loads what shows it again when that cannot be told.
	old                 *core.Signal[Stream]
	saved               func(Stream)
	reload              func()
	name                *core.Signal[string]
	workers, http, auth *core.Signal[bool]
	origins             *kit.Tags
	retention           *core.Signal[time.Duration]
}

func newForm(p *page) *form {
	return &form{page: p, shown: core.NewSignal(p.cx, false), old: core.NewSignalFunc(p.cx, Stream{}, nil), name: core.NewSignal(p.cx, ""), workers: core.NewSignal(p.cx, false), http: core.NewSignal(p.cx, false), auth: core.NewSignal(p.cx, false),
		origins: kit.NewTags(p.cx, nil, cleanOrigins), retention: core.NewSignal(p.cx, DefaultRetention)}
}

// cleanOrigins are the websites typed or pasted, each once. "*" stands for all others.
func cleanOrigins(tags, _ []string) []string {
	var list []string
	for _, tag := range tags {
		for _, word := range strings.FieldsFunc(input.Narrow(tag), func(r rune) bool { return r == ',' || r == '、' || r == ' ' || r == '\t' || r == '\n' }) {
			if origin, ok := ParseOrigin(word); ok {
				word = origin
			}
			if !slices.Contains(list, word) {
				list = append(list, word)
			}
		}
	}
	if slices.Contains(list, "*") {
		return []string{"*"}
	}
	return list
}

func badOrigins(list []string) bool {
	return len(list) > MaxOrigins || slices.ContainsFunc(list, func(s string) bool { _, ok := ParseOrigin(s); return !ok })
}

func (f *form) open(s Stream, reload func(), saved func(Stream)) {
	f.saved, f.reload = saved, reload
	f.old.Set(s)
	f.name.Set(s.Name)
	f.workers.Set(s.Workers)
	f.http.Set(s.HTTP.Enabled)
	f.auth.Set(s.HTTP.Authentication)
	if s.ID != "" && !s.HTTP.Enabled {
		f.auth.Set(true)
	}
	f.origins.Set(slices.Clone(s.HTTP.Origins))
	f.retention.Set(s.Retention)
	f.shown.Set(true)
}

func (f *form) filled() Settings {
	return Settings{Retention: f.retention.Get(), Workers: f.workers.Get(), HTTP: HTTP{Enabled: f.http.Get(), Authentication: f.auth.Get(), Origins: f.origins.Get()}}
}

func (f *form) valid() bool {
	old, next := f.old.Get(), f.filled()
	return (next.Workers || next.HTTP.Enabled) && (!next.HTTP.Enabled || !badOrigins(next.HTTP.Origins)) && (old.ID != "" && !next.Equal(old.Settings) || old.ID == "" && ValidName(f.name.Get()))
}

// merge puts into now what the dialog changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Settings, old, next Settings) bool {
	if !next.HTTP.Equal(old.HTTP) && !next.HTTP.Equal(now.HTTP) {
		if !now.HTTP.Equal(old.HTTP) {
			return false
		}
		now.HTTP = next.HTTP
	}
	if next.Retention != old.Retention {
		if now.Retention != old.Retention && now.Retention != next.Retention {
			return false
		}
		now.Retention = next.Retention
	}
	if next.Workers != old.Workers {
		now.Workers = next.Workers
	}
	return true
}

// Render implements core.Node.
func (f *form) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		var result Stream
		title, action := locales.Edit(cx), ""
		if old.ID == "" {
			title, action = locales.Add(cx), locales.Create(cx)
		}
		return kit.Form{Open: f.shown, Title: title, Action: action, TestID: "stream-form", Reload: func() { f.reload() }, Valid: f.valid, Fields: f.fields(cx, old),
			Unsaved: func() bool { return f.name.Get() != old.Name || !f.filled().Equal(old.Settings) },
			Submit: func() func(ctx context.Context) error {
				name, next, changed := f.name.GetUntracked(), core.Untracked(cx, f.filled), locales.ChangedElsewhere(cx)
				return func(ctx context.Context) (err error) {
					if old.ID == "" {
						result, err = f.client.Create(ctx, f.AccountID, name, next)
						return err
					}
					result, err = f.client.Update(ctx, f.AccountID, old.ID, func(now *Settings) error {
						if !merge(now, old.Settings, next) {
							return errors.New(changed)
						}
						return nil
					})
					return err
				}
			},
			Done: func() {
				f.streams.Refetch()
				f.saved(result)
			}}
	})
}

func (f *form) fields(cx *core.Scope, old Stream) []core.Node {
	full, caption := core.Style{Width: core.Pct(100)}, ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	toggle := func(title string, on *core.Signal[bool], testID string) core.Node {
		return kit.Toggle{Title: title, Value: on, TestID: testID}
	}
	var fields []core.Node
	if old.ID == "" {
		name := kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, MaxLength: MaxName, Placeholder: "orders", TestID: "stream-name", Invalid: func() bool { return f.name.Get() != "" && !ValidName(f.name.Get()) }})
		name.Rule = locales.BadName(cx)
		fields = append(fields, name, core.Text{Content: locales.NameNote(cx), Style: caption})
	}
	var lengths []ui.Option[time.Duration]
	for _, d := range []time.Duration{MinRetention, 6 * time.Hour, 24 * time.Hour, 3 * 24 * time.Hour, DefaultRetention, 14 * 24 * time.Hour, MaxRetention, old.Retention} {
		if !slices.ContainsFunc(lengths, func(o ui.Option[time.Duration]) bool { return o.Value == d }) {
			lengths = append(lengths, ui.Option[time.Duration]{Value: d, Label: kit.Length(cx, d), TestID: "keep-" + d.String()})
		}
	}
	slices.SortFunc(lengths, func(a, b ui.Option[time.Duration]) int { return int(a.Value/time.Second) - int(b.Value/time.Second) })
	return append(fields,
		kit.Field{Label: locales.Retention(cx), Control: ui.Select[time.Duration]{Options: lengths, Value: f.retention.Get, OnChange: f.retention.Set, Label: locales.Retention(cx), Style: full, TestID: "stream-retention"}},
		toggle(locales.FromWorkers(cx), f.workers, "stream-workers"),
		toggle(locales.OverHttp(cx), f.http, "stream-http"),
		core.Show{When: func() bool { return !f.workers.Get() && !f.http.Get() }, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.OneInput(cx), Style: caption.Merge(core.Style{Color: core.ColorDanger}), TestID: "one-input"}
		}},
		core.Show{When: f.http.Get, Then: func(cx *core.Scope) core.Node {
			bad := func() bool { return badOrigins(f.origins.Entered()) }
			return core.VStack(core.Style{Gap: 14}, toggle(locales.NeedToken(cx), f.auth, "stream-auth"),
				core.Show{When: func() bool { return !f.auth.Get() }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.OpenNote(cx), Style: caption.Merge(core.Style{Color: core.ColorDanger}), TestID: "open-note"}
				}},
				kit.Field{Label: locales.Origins(cx), Invalid: bad, Rule: locales.BadOrigins(cx), Control: f.origins.Input(ui.TagInput{Label: locales.Origins(cx), Placeholder: "https://example.com, *", Style: full, TestID: "stream-origins", RemoveLabel: func(o string) string { return locales.Remove(cx, o) }})})
		}})
}
