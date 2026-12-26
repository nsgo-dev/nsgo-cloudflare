package turnstile

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Turnstile widgets, and shows each one's keys, settings and code. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the widget with this sitekey, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list with no widget, else the widget's own, with its secret in sight when reveal says so.
type route struct {
	widget Widget
	reveal bool
}

// page is the view's state: the list, and the dialogs its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	widgets *core.Resource[[]Widget]
	query   *core.Signal[string]
	confirm *kit.Confirm

	// The dialog edits a copy of editing, which has no sitekey for a new widget. saved receives it as Cloudflare then keeps it.
	open            *core.Signal[bool]
	editing         *core.Signal[Widget]
	name            *core.Signal[string]
	domains         *kit.Tags
	mode, clearance *core.Signal[string]
	saved           func(Widget)
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false),
		editing: core.NewSignalFunc(cx, Widget{}, nil), name: core.NewSignal(cx, ""), domains: kit.NewTags(cx, nil, cleanDomains), mode: core.NewSignal(cx, ""), clearance: core.NewSignal(cx, "")}
	p.widgets = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Widget, error) {
		return client.List(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.widgets, func(w Widget) route { return route{widget: w} }), func(r route) kit.Item { return kit.Item{ID: r.widget.Sitekey, Name: r.widget.Name} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			if r.widget.Sitekey == "" {
				if v.Back != nil {
					kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
				}
				return p.list(cx)
			}
			return newDetail(p, cx, r).screen(cx)
		}),
		p.form(cx), p.confirm,
	}}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		p.edit(Widget{Mode: Managed, Clearance: NoClearance}, func(w Widget) {
			p.nav.Push(route{widget: w, reveal: true})
		})
	}})
	body := kit.Async[[]Widget]{Resource: p.widgets, IsEmpty: func(l []Widget) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ShieldCheck, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Widget) core.Node {
			shown := func() []Widget {
				return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, w Widget) bool {
					return m.Match(w.Name, w.Sitekey) || m.MatchSlice(w.Domains)
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Widget]{TestID: "widget", Label: locales.Title(cx), Rows: shown, Key: func(w Widget) string { return w.Sitekey },
					OnOpen: func(w Widget) { p.nav.Push(route{widget: w}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Widget]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(w Widget) string { return w.Name }), Text: func(w Widget) string { return w.Name }},
						{Title: locales.Domains(cx), Flex: 3, Text: func(w Widget) string { return domainsText(cx, w) }},
						{Title: locales.Mode(cx), Width: 104, Trailing: true, Text: func(w Widget) string { return modeText(cx, w.Mode) }, Cell: func(cx *core.Scope, row func() Widget) core.Node {
							// It keeps its width beside long domains on a phone.
							return core.Text{ContentFunc: func() string { return modeText(cx, row().Mode) }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})}
						}},
						{Title: locales.Sitekey(cx), Width: 190, Mono: true, Wide: true, Text: func(w Widget) string { return w.Sitekey }},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "widgets", Body: body, Actions: []core.Node{kit.Refresh(cx, p.widgets.Loading, p.widgets.Refetch), kit.DashboardMenu(cx, kit.DashTurnstile.In(p.AccountID)), add}}.Screen(cx)
}

func domainsText(cx *core.Scope, w Widget) string {
	if len(w.Domains) == 0 {
		return locales.AnyDomain(cx)
	}
	return strings.Join(w.Domains, ", ")
}

func modeText(cx *core.Scope, m Mode) string {
	switch m {
	case Managed:
		return locales.Managed(cx)
	case NonInteractive:
		return locales.NonInteractive(cx)
	case Invisible:
		return locales.Invisible(cx)
	}
	return string(m)
}

func clearanceText(cx *core.Scope, c Clearance) string {
	switch c {
	case NoClearance, "":
		return locales.ClearanceNone(cx)
	case ClearNonInteractive:
		return locales.ClearanceLow(cx)
	case ClearManaged:
		return locales.ClearanceMedium(cx)
	case ClearInteractive:
		return locales.ClearanceHigh(cx)
	}
	return string(c)
}

// edit opens the dialog on w, a new widget when it has no sitekey, and gives saved what comes of it.
func (p *page) edit(w Widget, saved func(Widget)) {
	p.saved = saved
	p.editing.Set(w)
	p.name.Set(w.Name)
	p.domains.Set(slices.Clone(w.Domains))
	p.mode.Set(string(w.Mode))
	p.clearance.Set(string(w.Clearance))
	p.open.Set(true)
}

func (p *page) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.editing.Get()
		var result Widget
		title, action := locales.Edit(cx), ""
		if old.Sitekey == "" {
			title, action = locales.Add(cx), locales.Create(cx)
		}
		modes, clearances := []ui.Option[string]{}, []ui.Option[string]{}
		for _, m := range []Mode{Managed, NonInteractive, Invisible} {
			modes = append(modes, ui.Option[string]{Value: string(m), Label: modeText(cx, m)})
		}
		for _, c := range []Clearance{NoClearance, ClearNonInteractive, ClearManaged, ClearInteractive} {
			clearances = append(clearances, ui.Option[string]{Value: string(c), Label: clearanceText(cx, c)})
		}
		full := core.Style{Width: core.Pct(100)}
		// refused reports a domain Turnstile would refuse, but for those the widget already has.
		refused := func(d string) bool { return !ValidDomain(d) && !slices.Contains(old.Domains, d) }
		bad := func() string {
			list := p.domains.Entered()
			if i := slices.IndexFunc(list, refused); i >= 0 {
				return list[i]
			}
			return ""
		}
		// filled is the widget the fields say.
		filled := func() Widget {
			w := old
			w.Name, w.Domains, w.Mode, w.Clearance = strings.TrimSpace(p.name.Get()), p.domains.Get(), Mode(p.mode.Get()), Clearance(p.clearance.Get())
			return w
		}
		return kit.Form{Open: p.open, Title: title, Action: action, TestID: "widget-form",
			Reload: p.widgets.Refetch,
			// A widget for any domain, which Cloudflare gives some customers, may stay one.
			Valid: func() bool {
				return (old.Sitekey == "" || !same(old, filled())) && strings.TrimSpace(p.name.Get()) != "" && !slices.ContainsFunc(p.domains.Get(), refused) && (len(p.domains.Get()) > 0 || old.Sitekey != "" && len(old.Domains) == 0)
			},
			Fields: []core.Node{
				kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: old.Sitekey == "", TestID: "widget-name"}),
				kit.Field{Label: locales.Domains(cx), Control: core.VStack(core.Style{Gap: 6}, p.domains.Input(ui.TagInput{Placeholder: locales.DomainsHint(cx), Label: locales.Domains(cx), TestID: "widget-domains", Style: full,
					RemoveLabel: func(d string) string { return locales.RemoveDomain(cx, d) }}), core.Show{When: func() bool { return bad() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.BadDomain(cx, bad()) }, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "bad-domain"}
				}})},
				kit.Field{Label: locales.Mode(cx), Control: ui.Select[string]{Options: modes, Value: p.mode.Get, OnChange: p.mode.Set, Label: locales.Mode(cx), Style: full, TestID: "widget-mode"}},
				kit.Field{Label: locales.Clearance(cx), Control: ui.Select[string]{Options: clearances, Value: p.clearance.Get, OnChange: p.clearance.Set, Label: locales.Clearance(cx), Style: full, TestID: "widget-clearance"}},
			},
			Submit: func() func(ctx context.Context) error {
				w := core.Untracked(p.cx, filled)
				changed := locales.Changed(p.cx)
				return func(ctx context.Context) (err error) {
					if w.Sitekey == "" {
						result, err = p.client.Create(ctx, p.AccountID, w)
						return err
					}
					result, err = p.client.Update(ctx, p.AccountID, w.Sitekey, func(now *Widget) error {
						if !merge(now, old, w) {
							return errors.New(changed)
						}
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Put(p.cx, p.widgets, result, func(w Widget) string { return w.Sitekey })
				p.widgets.Refetch()
				p.saved(result)
			}}
	})
}

// same reports whether the dialog has nothing to change in a to make b of it.
func same(a, b Widget) bool {
	return a.Name == b.Name && slices.Equal(a.Domains, b.Domains) && a.Mode == b.Mode && a.Clearance == b.Clearance
}

// merge puts into now what the dialog changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Widget, old, next Widget) bool {
	if !slices.Equal(next.Domains, old.Domains) && !slices.Equal(next.Domains, now.Domains) {
		if !slices.Equal(now.Domains, old.Domains) {
			return false
		}
		now.Domains = next.Domains
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.Mode, old.Mode, next.Mode) && set(&now.Clearance, old.Clearance, next.Clearance)
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// cleanDomains are the domains of tags, each once.
func cleanDomains(tags, before []string) []string {
	list := make([]string, 0, len(tags))
	for _, tag := range tags {
		for _, d := range domainsIn(tag, before) {
			if !slices.Contains(list, d) {
				list = append(list, d)
			}
		}
	}
	return list
}

// domainsIn are the domains typed or pasted as one tag, which an input method's own commas do not end. One among has stays as it is.
func domainsIn(tag string, has []string) []string {
	if slices.Contains(has, tag) {
		return []string{tag}
	}
	var list []string
	for _, d := range strings.FieldsFunc(input.Narrow(tag), func(r rune) bool { return r == ',' || r == '、' }) {
		if d = input.Host(d); d != "" {
			list = append(list, d)
		}
	}
	return list
}

// detail is a widget's page.
type detail struct {
	*page
	cx       *core.Scope
	sitekey  string
	widget   *core.Resource[Widget]
	solves   *core.Resource[Solves]
	reveal   *core.Signal[bool]
	language *core.Signal[string]
	rotating *core.Signal[bool]
	drop     *core.Signal[bool]
}

func newDetail(p *page, cx *core.Scope, r route) *detail {
	d := &detail{page: p, cx: cx, sitekey: r.widget.Sitekey, reveal: core.NewSignal(cx, r.reveal), language: core.NewSignal(cx, Languages[0]), rotating: core.NewSignal(cx, false), drop: core.NewSignal(cx, false)}
	d.widget = core.NewResourceWithValue(cx, r.widget, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Widget, error) {
		return p.client.Get(ctx, p.AccountID, d.sitekey)
	})
	d.solves = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Solves, error) {
		return p.client.Solves(ctx, p.AccountID, d.sitekey)
	})
	return d
}

func (d *detail) now() Widget {
	w, _ := d.widget.Get()
	return w
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.edit(core.Untracked(cx, d.now), func(w Widget) {
			kit.Settle(d.cx, d.widget, w)
			kit.Notify(d.cx, locales.Saved(d.cx))
		})
	}}
	body := core.Group{kit.Async[Widget]{Resource: d.widget, Then: func(cx *core.Scope, _ func() Widget) core.Node { return d.sections(cx) }}, d.rotateForm(cx)}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "widget-page",
		Actions: []core.Node{kit.Refresh(cx, func() bool { return d.widget.Loading() || d.solves.Loading() }, func() {
			d.widget.Refetch()
			d.solves.Refetch()
		}), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Rotate(cx), Icon: lucide.KeyRound, TestID: "rotate", OnSelect: func() {
			d.drop.Set(false)
			d.rotating.Set(true)
		}},
		kit.InDashboard(cx, kit.DashWidget.In(d.AccountID, d.sitekey)),
		ui.MenuItem{Text: locales.DeleteWidget(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			name := core.Untracked(cx, d.now).Name
			d.confirm.AskTyped(name, locales.DeleteTitle(d.cx, name), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
				func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.sitekey) }, func() {
					kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
					d.widgets.Refetch()
					d.nav.Remove(func(r route) bool { return r.widget.Sitekey == d.sitekey })
				})
		}},
	)
}

func (d *detail) sections(cx *core.Scope) core.Node {
	row := func(title string, value func() string) core.Node { return ui.FormRow{Title: title, Value: value} }
	names := map[string]string{"js": "JavaScript", "go": "Go", "sh": "curl"}
	languages := make([]ui.Option[string], len(Languages))
	for i, l := range Languages {
		languages[i] = ui.Option[string]{Value: l, Label: names[l]}
	}
	return kit.Scroll(
		ui.FormSection{Title: locales.Keys(cx), Children: []core.Node{
			kit.Value(cx, locales.Sitekey(cx), func() string { return d.now().Sitekey }),
			d.secret(cx),
		}},
		ui.FormSection{Title: locales.SolvesTitle(cx, SolvesDays), TestID: "solves", Children: []core.Node{kit.Async[Solves]{Resource: d.solves, Style: core.Style{MinHeight: core.Pt(56)}, Then: solvesRows}.Render(cx)}},
		ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
			ui.FormRow{Title: locales.Domains(cx), DetailFunc: func() string { return domainsText(cx, d.now()) }},
			row(locales.Mode(cx), func() string { return modeText(cx, d.now().Mode) }),
			row(locales.Clearance(cx), func() string { return clearanceText(cx, d.now().Clearance) }),
			core.Show{When: func() bool { return d.now().Region == China }, Then: func(cx *core.Scope) core.Node {
				return row(locales.Region(cx), func() string { return locales.China(cx) })
			}},
			row(locales.Created(cx), func() string { return kit.Time(cx, d.now().Created) }),
			row(locales.Modified(cx), func() string { return kit.Time(cx, d.now().Modified) }),
		}},
		snippet(cx, locales.Page(cx), "page-code", nil, func() string { return "html" }, func() string { return d.now().PageSnippet() }),
		snippet(cx, locales.Server(cx), "server-code", ui.Tabs[string]{Options: languages, Value: d.language.Get, OnChange: d.language.Set, Label: locales.Language(cx), Size: ui.SizeSmall, TestID: "language"},
			d.language.Get, func() string { return d.now().CheckSnippet(d.language.Get()) }),
	)
}

// solvesRows are the numbers of a widget's challenges.
func solvesRows(cx *core.Scope, get func() Solves) core.Node {
	count := func(id, title string, n func(Solves) int) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return kit.Count(cx, float64(n(get()))) }, TestID: id}
	}
	return core.Group{
		count("issued", locales.Issued(cx), func(s Solves) int { return s.Issued }),
		ui.FormRow{Title: locales.SolveRate(cx), TestID: "solve-rate", Value: func() string {
			if get().Issued == 0 {
				return "—"
			}
			return i18n.FormatPercent(cx.Env().Language(), get().Rate())
		}},
		count("non-interactive", locales.SolvedAlone(cx), func(s Solves) int { return s.NonInteractive }),
		count("interactive", locales.SolvedClick(cx), func(s Solves) int { return s.Interactive }),
		count("accepted", locales.TokensAccepted(cx), func(s Solves) int { return s.Accepted }),
		count("refused", locales.TokensRefused(cx), func(s Solves) int { return s.Refused }),
	}
}

// secretExpiry is how long a copied secret stays on the clipboard.
const secretExpiry = 5 * time.Minute

// secret is the row of the widget's secret, hidden until the user asks for it.
func (d *detail) secret(cx *core.Scope) core.Node {
	waits := func() bool { return d.now().Secret == "" }
	// Under the title, since a phone has no room for a secret beside it.
	text := core.Text{TestID: "secret", Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
		if d.reveal.Get() {
			return d.now().Secret
		}
		return strings.Repeat("•", 16)
	}}
	return ui.FormRow{Title: locales.Secret(cx), Below: text, Control: core.HStack(core.Style{Gap: 4},
		core.Dynamic(func(cx *core.Scope) core.Node {
			icon, label := lucide.Eye, locales.ShowSecret(cx)
			if d.reveal.Get() {
				icon, label = lucide.EyeOff, locales.HideSecret(cx)
			}
			return ui.IconButton{Icon: icon, Label: label, Disabled: waits, OnPress: func() { d.reveal.Set(!d.reveal.GetUntracked()) }, TestID: "reveal"}
		}),
		ui.IconButton{Icon: lucide.Copy, Label: locales.CopySecret(cx), Disabled: waits, TestID: "copy-secret", OnPress: func() {
			cx.SetClipboard(core.Untracked(cx, d.now).Secret, core.ClipboardOptions{Sensitive: true, Expire: secretExpiry})
			kit.Notify(cx, locales.Copied(cx))
		}})}
}

// snippet is code to copy under its title, with controls at the title's end.
func snippet(cx *core.Scope, title, testID string, controls core.Node, language, code func() string) core.Node {
	head := []core.Node{core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer()}
	if controls != nil {
		head = append(head, controls)
	}
	return core.VStack(core.Style{Gap: 6}, core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 12}}, append(head, kit.CopyButton(cx, title, code))...),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{Value: code, LanguageFunc: language, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 1, MaxRows: 40, ScrollBeyondLastLine: -1, Label: title, TestID: testID},
		}})
}

func (d *detail) rotateForm(cx *core.Scope) core.Node {
	var changed Widget
	choice := func(text string, drop bool, testID string) core.Node {
		return ui.Radio{Text: text, Checked: func() bool { return d.drop.Get() == drop }, OnChange: func(bool) { d.drop.Set(drop) }, TestID: testID}
	}
	return kit.Form{Open: d.rotating, Title: locales.Rotate(cx), Action: locales.Rotate(cx), TestID: "rotate-form",
		Fields: []core.Node{kit.Field{Label: locales.OldSecret(cx), Control: ui.RadioGroup{Label: locales.OldSecret(cx), Children: []core.Node{
			choice(locales.KeepOld(cx), false, "keep-old"), choice(locales.DropOld(cx), true, "drop-old"),
		}}}},
		Submit: func() func(ctx context.Context) error {
			drop := d.drop.GetUntracked()
			return func(ctx context.Context) (err error) {
				changed, err = d.client.RotateSecret(ctx, d.AccountID, d.sitekey, drop)
				return err
			}
		},
		Done: func() {
			kit.Settle(d.cx, d.widget, changed)
			d.reveal.Set(true)
			kit.Notify(d.cx, locales.Rotated(d.cx))
		}}
}
