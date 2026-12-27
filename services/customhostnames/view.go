package customhostnames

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

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists a zone's custom hostnames with their fallback origin, and shows for each what its owner has to add. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName and AccountID are for the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it. No hostname of ZoneName can be added.
	ZoneName, AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// typing is how long the search waits for more letters, since Cloudflare does the looking.
const typing = 300 * time.Millisecond

// page is the view's state: the list, and what its pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	// nav has a hostname for each page over the list, which is the one without an ID.
	nav           *base.Nav[Hostname]
	query, asked  *core.Signal[string]
	list          *core.Resource[Page]
	more          *kit.Task
	fallback      *core.Resource[Fallback]
	quota         *core.Resource[Quota]
	confirm       *kit.Confirm
	form          *form
	pointing      *core.Signal[bool]
	pointedOrigin *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, Hostname{}), query: core.NewSignal(cx, ""), asked: core.NewSignal(cx, ""), more: kit.NewTask(cx), confirm: kit.NewConfirm(cx), pointing: core.NewSignal(cx, false), pointedOrigin: core.NewSignal(cx, "")}
	p.list = kit.NewResource(cx, v.Session, v.ZoneID, func() (string, bool) { return p.asked.Get(), true }, func(ctx context.Context, search string, _ core.ResourceInfo) (Page, error) {
		return p.client.List(ctx, v.ZoneID, search, 1)
	})
	p.fallback = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Fallback, error) {
		return p.client.Fallback(ctx, v.ZoneID)
	})
	p.quota = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Quota, error) {
		return p.client.Quota(ctx, v.ZoneID)
	})
	p.form = newForm(p)
	stop := func() bool { return false }
	cx.Effect(func() {
		q := strings.ToLower(strings.TrimSpace(input.Narrow(p.query.Get())))
		stop()
		stop = cx.AfterFunc(typing, func() { p.asked.Set(q) })
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, h Hostname, _ func() int) base.NavPage {
			if h.ID != "" {
				return newDetail(p, cx, h).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.form.render(cx), p.confirm,
	}}
}

// off reports whether the zone can have no hostnames before Cloudflare for SaaS is turned on, which takes payment details that only the dashboard asks for.
func (p *page) off() bool {
	q, ok := p.quota.Get()
	return ok && p.quota.Err() == nil && q.Allocated == 0
}

func (p *page) refresh() {
	p.list.Refetch()
	p.fallback.Refetch()
	p.quota.Refetch()
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	dash := kit.DashHostnames.In(p.AccountID, p.ZoneName)
	add := core.Show{When: func() bool { return !p.off() }, Then: func(cx *core.Scope) core.Node {
		return kit.New(ui.Button{Text: locales.AddShort(cx), Icon: lucide.Plus, Label: locales.Add(cx), TestID: "add", OnPress: func() { p.form.ask(Hostname{Certificate: Certificate{Method: ByHTTP}}, nil) }})
	}}
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case p.asked.Get() != "":
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		case p.off():
			return kit.Blank{Icon: lucide.Globe, Title: locales.NotOn(cx), Action: kit.DashboardButton(cx, dash), TestID: "not-on"}
		}
		return kit.Blank{Icon: lucide.Globe, Title: locales.None(cx), TestID: "empty"}
	})
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Padding: core.Edges{Top: 10, Left: kit.Gutter, Right: kit.Gutter}, FlexShrink: core.NoShrink}, Children: []core.Node{p.fallbackRow(cx)}},
		core.Show{When: func() bool { return !p.off() }, Then: p.bar},
		kit.Async[Page]{Resource: p.list, IsEmpty: func(l Page) bool { return len(l.Hostnames) == 0 }, Empty: empty, Then: func(cx *core.Scope, get func() Page) core.Node {
			return kit.Table[Hostname]{TestID: "hostname", Label: locales.Title(cx), Rows: func() []Hostname { return get().Hostnames }, Key: func(h Hostname) string { return h.ID }, OnOpen: func(h Hostname) { p.nav.Push(h) }, OnLoadMore: p.loadMore,
				Columns: []kit.Column[Hostname]{
					{Title: locales.Hostname(cx), Flex: 3, Text: func(h Hostname) string { return h.Name }},
					{Title: locales.Origin(cx), Flex: 2, Wide: true, Text: func(h Hostname) string { return h.Origin }},
					{Title: locales.Expires(cx), Width: 120, Wide: true, Text: func(h Hostname) string { return date(cx, h.Certificate.Expires) }},
					{Title: locales.State(cx), Width: 170, Trailing: true, Text: func(h Hostname) string { t, _ := stateOf(cx, h); return t }, Cell: func(cx *core.Scope, row func() Hostname) core.Node {
						return badge("", func() (string, ui.BadgeVariant) { return stateOf(cx, row()) })
					}},
				}}
		}})
	return kit.Page{Title: locales.Title(cx), TestID: "customhostnames", Body: core.Group{body, p.fallbackForm(cx)},
		Actions: []core.Node{kit.Refresh(cx, p.list.Loading, p.refresh), kit.DashboardMenu(cx, dash), add}}.Screen(cx)
}

// bar has the search, which takes a phone's width, and how many hostnames the zone has of those it may.
func (p *page) bar(cx *core.Scope) core.Node {
	wide := core.Show{When: func() bool { return cx.Env().Window().Width >= kit.CompactWidth }, Then: func(*core.Scope) core.Node { return core.Spacer() }}
	return kit.Bar(kit.Search(cx, p.query, locales.Search(cx)), wide, core.Show{When: func() bool { _, ok := p.quota.Get(); return ok && p.quota.Err() == nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{TestID: "quota", MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink}), ContentFunc: func() string {
			q, _ := p.quota.Get()
			return locales.Used(cx, kit.Count(cx, float64(q.Used)), kit.Count(cx, float64(q.Allocated)))
		}}
	}})
}

// loadMore adds the page after the last one.
func (p *page) loadMore() {
	loaded := func() (now Page, ok bool) {
		p.cx.Untrack(func() {
			now, ok = p.list.Get()
			ok = ok && !p.list.Loading()
		})
		return now, ok
	}
	last, ok := loaded()
	if !ok || !last.More {
		return
	}
	search := p.asked.GetUntracked()
	var next Page
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.List(ctx, p.ZoneID, search, last.Number+1)
		return err
	}, func() {
		// Another search or a refresh may have started the list over.
		now, ok := loaded()
		if !ok || now.Number != last.Number || p.asked.GetUntracked() != search {
			return
		}
		next.Hostnames = slices.Concat(now.Hostnames, slices.DeleteFunc(next.Hostnames, func(h Hostname) bool {
			return slices.ContainsFunc(now.Hostnames, func(had Hostname) bool { return had.ID == h.ID })
		}))
		p.list.Mutate(next)
	})
}

func date(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return i18n.FormatDate(cx.Env().Language(), t.Local(), i18n.DateOptions{Date: i18n.MediumStyle})
}

// badge is a state in a view of its own, which keeps it in the middle of its row.
func badge(id string, state func() (string, ui.BadgeVariant)) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { text, _ := state(); return text }, VariantFunc: func() ui.BadgeVariant { _, v := state(); return v }, TestID: id}}}
}

// stateOf is how far a hostname is, with its certificate.
func stateOf(cx *core.Scope, h Hostname) (string, ui.BadgeVariant) {
	if h.Status == StatusActive {
		if text, variant := certificateState(cx, h.Certificate.Status); variant != ui.BadgeSuccess {
			if variant == ui.BadgeAccent {
				text = locales.WaitsCertificate(cx)
			}
			return text, variant
		}
	} else if h.Status == StatusPending {
		return locales.WaitsDomain(cx), ui.BadgeAccent
	}
	return hostState(cx, h.Status)
}

func hostState(cx *core.Scope, status string) (string, ui.BadgeVariant) {
	switch status {
	case StatusActive, "active_redeploying":
		return locales.Active(cx), ui.BadgeSuccess
	case StatusPending, "pending_provisioned", "pending_migration", "provisioned":
		return locales.Pending(cx), ui.BadgeAccent
	case StatusMoved:
		return locales.Moved(cx), ui.BadgeDanger
	case StatusDeleted:
		return locales.Removed(cx), ui.BadgeDanger
	case StatusBlocked, "pending_blocked":
		return locales.Blocked(cx), ui.BadgeDanger
	}
	// The rest pass by: their own words say them well enough.
	return strings.ReplaceAll(status, "_", " "), ui.BadgeNeutral
}

func certificateState(cx *core.Scope, status string) (string, ui.BadgeVariant) {
	switch {
	case status == StatusActive:
		return locales.Active(cx), ui.BadgeSuccess
	case status == "initializing", strings.HasPrefix(status, "pending_"), strings.HasPrefix(status, "staging_"), status == "holding_deployment":
		return locales.Pending(cx), ui.BadgeAccent
	case strings.HasSuffix(status, "_timed_out"):
		return locales.Failed(cx), ui.BadgeDanger
	case status == "expired":
		return locales.Expired(cx), ui.BadgeDanger
	}
	return strings.ReplaceAll(status, "_", " "), ui.BadgeNeutral
}

// fallbackRow says where requests go that no hostname's own origin gets.
func (p *page) fallbackRow(cx *core.Scope) core.Node {
	now := func() Fallback { f, _ := p.fallback.Get(); return f }
	name := func() string {
		_, ok := p.fallback.Get()
		switch {
		case p.fallback.Err() != nil:
			return kit.Explain(cx, p.fallback.Err())
		case !ok:
			return ""
		case now().Origin == "":
			return locales.NoFallback(cx)
		}
		return now().Origin
	}
	state := func() (string, ui.BadgeVariant) {
		switch s := now().Status; {
		case strings.HasSuffix(s, "_timed_out"):
			return locales.Failed(cx), ui.BadgeDanger
		case s == "initializing", strings.HasPrefix(s, "pending_"):
			return locales.Pending(cx), ui.BadgeAccent
		default:
			return hostState(cx, s)
		}
	}
	said := func() string { text, _ := state(); return text }
	return ui.FormSection{FooterFunc: func() string { return strings.Join(now().Problems, "\n") }, Children: []core.Node{
		kit.Row(ui.FormRow{Title: locales.Fallback(cx), DetailFunc: name, TestID: "fallback", Disabled: func() bool { _, ok := p.fallback.Get(); return !ok || p.fallback.Err() != nil },
			Control: core.Show{When: func() bool { return now().Origin != "" && p.fallback.Err() == nil }, Then: func(cx *core.Scope) core.Node { return badge("fallback-state", state) }},
			OnPress: func() {
				p.pointedOrigin.Set(core.Untracked(cx, now).Origin)
				p.pointing.Set(true)
			}}, said)}}
}

func (p *page) fallbackForm(cx *core.Scope) core.Node {
	host := func() string { return input.Host(p.pointedOrigin.Get()) }
	was := func() string { f, _ := p.fallback.Get(); return f.Origin }
	var saved Fallback
	return core.Dynamic(func(cx *core.Scope) core.Node {
		f := kit.Form{Open: p.pointing, Title: locales.Fallback(cx), TestID: "fallback-form", Reload: p.fallback.Refetch,
			Fields: []core.Node{kit.Field{Label: locales.Origin(cx), Rule: locales.OriginRule(cx), Invalid: func() bool { return host() != "" && !input.IsDomain(host()) },
				Control: ui.Input{Label: locales.Origin(cx), Value: p.pointedOrigin.Get, OnChange: p.pointedOrigin.Set, Placeholder: "origin." + example(p.ZoneName), AutoFocus: true, KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "fallback-origin"}}},
			Valid: func() bool { return input.IsDomain(host()) },
			Submit: func() func(ctx context.Context) error {
				origin := core.Untracked(cx, host)
				return func(ctx context.Context) (err error) {
					saved, err = p.client.SetFallback(ctx, p.ZoneID, origin)
					return err
				}
			},
			Done: func() {
				kit.Settle(p.cx, p.fallback, saved)
				kit.Notify(p.cx, locales.FallbackSaved(p.cx))
			}}
		if was() != "" {
			f.Danger = ui.Button{Text: locales.FallbackRemove(cx), Variant: ui.ButtonDanger, TestID: "fallback-remove", OnPress: func() {
				p.pointing.Set(false)
				p.confirm.Ask(locales.FallbackRemoveTitle(p.cx), locales.FallbackRemoveText(p.cx), locales.FallbackRemove(p.cx), func(ctx context.Context) error { return p.client.DeleteFallback(ctx, p.ZoneID) }, func() {
					kit.Notify(p.cx, locales.FallbackRemoved(p.cx))
					p.fallback.Refetch()
				})
			}}
		}
		return f
	})
}

func example(zone string) string {
	if zone == "" {
		return "example.com"
	}
	return zone
}

// form is the dialog that adds a hostname or changes one.
type form struct {
	p                            *page
	open                         *core.Signal[bool]
	editing                      *core.Signal[Hostname]
	name, origin, method, minTLS *core.Signal[string]
	saved                        func(Hostname)
}

func newForm(p *page) *form {
	return &form{p: p, open: core.NewSignal(p.cx, false), editing: core.NewSignalFunc(p.cx, Hostname{}, nil), name: core.NewSignal(p.cx, ""), origin: core.NewSignal(p.cx, ""), method: core.NewSignal(p.cx, ByHTTP), minTLS: core.NewSignal(p.cx, "")}
}

// ask opens the dialog on h, a new hostname when it has no ID, and gives saved what a changed one then is.
func (f *form) ask(h Hostname, saved func(Hostname)) {
	f.saved = saved
	f.editing.Set(h)
	f.name.Set(h.Name)
	f.origin.Set(h.Origin)
	f.method.Set(h.Certificate.Method)
	f.minTLS.Set(h.Certificate.MinTLS)
	f.open.Set(true)
}

// same reports whether the dialog has nothing to change in h to make o of it.
func (h Hostname) same(o Hostname) bool {
	return h.Name == o.Name && h.Origin == o.Origin && h.Certificate.Method == o.Certificate.Method && h.Certificate.MinTLS == o.Certificate.MinTLS
}

func methodText(cx *core.Scope, method string) string {
	switch method {
	case ByHTTP:
		return locales.ByHttp(cx)
	case ByTXT:
		return locales.ByTxt(cx)
	case ByEmail:
		return locales.ByEmail(cx)
	}
	return method
}

func (f *form) render(cx *core.Scope) core.Node {
	p := f.p
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.editing.Get()
		fresh := old.ID == ""
		full := core.Style{Width: core.Pct(100)}
		filled := func() Hostname {
			h := old
			if fresh {
				h.Name = input.Host(f.name.Get())
			}
			h.Origin, h.Certificate.Method, h.Certificate.MinTLS = input.Host(f.origin.Get()), f.method.Get(), f.minTLS.Get()
			return h
		}
		own := func(host string) bool {
			return p.ZoneName != "" && (host == input.Host(p.ZoneName) || strings.HasSuffix(host, "."+input.Host(p.ZoneName)))
		}
		goodName := func(host string) bool { return input.IsDomain(host) && !own(host) }
		badOrigin := func() bool { o := filled().Origin; return o != "" && !input.IsDomain(o) }
		methods, versions := []ui.Option[string]{}, []ui.Option[string]{{Value: "", Label: locales.AsZone(cx)}}
		for _, m := range Methods {
			methods = append(methods, ui.Option[string]{Value: m, Label: methodText(cx, m)})
		}
		for _, v := range MinTLSVersions {
			versions = append(versions, ui.Option[string]{Value: v, Label: "TLS " + v})
		}
		line := func(label, id, rule, hint string, value *core.Signal[string], focus bool, bad func() bool) core.Node {
			return kit.Field{Label: label, Rule: rule, Invalid: bad, Control: ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: hint, AutoFocus: focus, KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id}}
		}
		title, action, fields := locales.Edit(cx), "", []core.Node{}
		if fresh {
			title, action = locales.Add(cx), locales.AddShort(cx)
			fields = append(fields, line(locales.Hostname(cx), "hostname-name", locales.HostnameRule(cx), "shop.example.net", f.name, true, func() bool { n := filled().Name; return n != "" && !goodName(n) }))
		}
		if fresh || old.Certificate.Method != "" && !old.Certificate.Uploaded {
			fields = append(fields, kit.Field{Label: locales.Validation(cx), Control: ui.Select[string]{Options: methods, Value: f.method.Get, OnChange: f.method.Set, Label: locales.Validation(cx), Style: full, TestID: "hostname-method"}},
				kit.Field{Label: locales.MinTls(cx), Control: ui.Select[string]{Options: versions, Value: f.minTLS.Get, OnChange: f.minTLS.Set, Label: locales.MinTls(cx), Style: full, TestID: "hostname-tls"}})
		}
		fields = append(fields, line(locales.Origin(cx), "hostname-origin", locales.OriginRule(cx), locales.OriginHint(cx), f.origin, false, badOrigin))
		var result Hostname
		return kit.Form{Open: f.open, Title: title, Action: action, TestID: "hostname-form", Reload: p.list.Refetch, Fields: fields,
			Unsaved: func() bool { return !filled().same(old) },
			Valid: func() bool {
				h := filled()
				return !badOrigin() && (fresh && goodName(h.Name) || !fresh && !h.same(old))
			},
			Submit: func() func(ctx context.Context) error {
				next, changed := core.Untracked(cx, filled), locales.Changed(p.cx)
				return func(ctx context.Context) (err error) {
					if fresh {
						result, err = p.client.Create(ctx, p.ZoneID, Add{Name: next.Name, Origin: next.Origin, Method: next.Certificate.Method, MinTLS: next.Certificate.MinTLS})
						return err
					}
					result, err = p.client.Update(ctx, p.ZoneID, old.ID, func(now *Hostname) error {
						if !now.same(old) {
							return errors.New(changed)
						}
						now.Origin, now.Certificate.Method, now.Certificate.MinTLS = next.Origin, next.Certificate.Method, next.Certificate.MinTLS
						return nil
					})
					return err
				}
			},
			Done: func() {
				p.list.Refetch()
				p.quota.Refetch()
				if fresh {
					p.nav.Push(result)
					return
				}
				kit.Notify(p.cx, locales.Saved(p.cx))
				f.saved(result)
			}}
	})
}
