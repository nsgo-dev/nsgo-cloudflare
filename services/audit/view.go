package audit

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View is an account's audit log.
type View struct {
	Session   *session.Session
	AccountID string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const day = 24 * time.Hour

// chosenDates is the choice of a period by its first and last day.
const chosenDates = "dates"

// period is a length up to now, or from and to when it has none.
type period struct {
	length   time.Duration
	from, to time.Time
}

// query is what the list asks for. The filter's times are the period's.
type query struct {
	period period
	filter Filter
}

// batch is the first page of a query with the filter that found it, or that the session may not read the log.
type batch struct {
	query  query
	filter Filter
	page   Page
	locked bool
}

type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[Entry]

	// span is the period's choice, which period follows once the dates are complete.
	span          *core.Signal[string]
	dates         *core.Signal[base.DateValue]
	period        *core.Signal[period]
	actor, action *core.Signal[string]
	// typedActor and typedAction are what stands in the fields, which counts once it is entered.
	typedActor, typedAction *core.Signal[string]
	// zone, result, product and resource are the filters that show once more is asked for.
	zone, product, resource *core.Signal[string]
	result                  *core.Signal[Result]
	typedZone, typedProduct *core.Signal[string]
	typedResource           *core.Signal[string]
	filters                 *core.Signal[bool]
	// products loads once the filters were shown.
	products      *core.Resource[[]Product]
	wantsProducts *core.Signal[bool]
	// legacy is whether the account only has version 1, whose actions are a field rather than a choice.
	legacy *core.Signal[bool]

	first *core.Resource[batch]
	// older are the pages after first's.
	older *core.Signal[batch]
	more  *kit.Task
	// wanted is whether the list asked for more, which it does once for as many rows, while that could not be had.
	wanted bool
	// lists counts the times the list began anew.
	lists int

	exporting *kit.Task
	// exported counts the entries that are in the file so far.
	exported *core.Signal[int]
}

func (v View) build(cx *core.Scope) core.Node {
	text := func(s string) *core.Signal[string] { return core.NewSignal(cx, s) }
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, Entry{}), span: text((7 * day).String()), dates: core.NewSignal(cx, base.DateValue{Range: true}), period: core.NewSignal(cx, period{length: 7 * day}),
		actor: text(""), action: text(ActionChanges), typedActor: text(""), typedAction: text(""), legacy: core.NewSignal(cx, false), older: core.NewSignalFunc(cx, batch{}, nil), more: kit.NewTask(cx),
		zone: text(""), product: text(""), resource: text(""), typedZone: text(""), typedProduct: text(""), typedResource: text(""), result: core.NewSignal(cx, Result("")), filters: core.NewSignal(cx, false), wantsProducts: core.NewSignal(cx, false),
		exporting: kit.NewTask(cx), exported: core.NewSignal(cx, 0)}
	kit.Hold(cx, p.exporting.Busy)
	p.products = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, p.wantsProducts.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Product, error) {
		return p.client.Products(ctx, v.AccountID)
	})
	p.first = core.NewResource(cx, func() (query, bool) {
		return query{p.period.Get(), Filter{Actor: p.actor.Get(), Action: p.action.Get(), Zone: p.zone.Get(), Result: p.result.Get(), Product: p.product.Get(), ResourceID: p.resource.Get()}}, true
	}, func(ctx context.Context, q query, _ core.ResourceInfo) (batch, error) {
		f := q.filter
		f.Since, f.Before = q.period.from, q.period.to
		if q.period.length > 0 {
			f.Before = time.Now()
			f.Since = f.Before.Add(-q.period.length)
		}
		page, err := p.client.List(ctx, v.AccountID, f, Cursor{})
		if errors.Is(err, ErrOnlyV2) {
			err = nil
		}
		if locked(err) {
			return batch{query: q, locked: true}, nil
		}
		return batch{query: q, filter: f, page: page}, err
	})
	cx.Effect(func() {
		b, ok := p.first.Get()
		p.lists++
		p.wanted = p.more.Stop() || p.wanted
		p.more.Reset()
		p.older.Set(batch{filter: b.filter, page: Page{Next: b.page.Next, More: b.page.More}})
		if ok && b.page.Legacy {
			p.legacy.Set(true)
			// It has no such filters, and nothing would show those that are set.
			p.result.Set("")
			p.product.Set("")
			p.resource.Set("")
		}
		if p.wanted {
			p.wanted = false
			cx.Post(p.loadMore)
		}
	})
	return core.VStack(ui.FillRest, p.nav.Stack(ui.FillRest, func(cx *core.Scope, e Entry, _ func() int) base.NavPage {
		if e.ID != "" {
			return p.detail(cx, e)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	}), p.progress(cx))
}

// codeUnauthorized is Cloudflare's code for a request that credentials it knows may not make.
const codeUnauthorized = 9109

// locked reports whether err says that the session is good, but may not read the log.
func locked(err error) bool {
	switch session.KindOf(err) {
	case session.KindForbidden:
		return true
	case session.KindSignedOut:
		e, ok := session.AsAPIError(err)
		return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool {
			return p.Code == session.CodeAuthentication || p.Code == codeUnauthorized
		})
	}
	return false
}

// loadMore adds the page after the last one.
func (p *page) loadMore() {
	older := p.older.GetUntracked()
	if core.Untracked(p.cx, p.first.Loading) {
		p.wanted = true
		return
	}
	if !older.page.More {
		return
	}
	var next Page
	list := p.lists
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.List(ctx, p.AccountID, older.filter, older.page.Next)
		return err
	}, func() {
		// Another filter, or a refresh, has begun a new list meanwhile.
		if p.lists != list {
			return
		}
		next.Entries = append(slices.Clone(older.page.Entries), next.Entries...)
		p.older.Set(batch{filter: older.filter, page: next})
	})
}

// bar is the filters.
func (p *page) bar(cx *core.Scope) core.Node {
	// Two choices share a phone's line.
	half := core.Style{FlexGrow: 1, FlexBasis: core.Pt(150), MinWidth: core.Pt(0), MaxWidth: core.Pt(190)}
	rest := core.Style{FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(0), MaxWidth: core.Pt(480)}
	// The field for the actor shares a phone's line with the button for more filters.
	beside := core.Style{FlexGrow: 1, FlexBasis: core.Pt(190), MinWidth: core.Pt(0), MaxWidth: core.Pt(480)}
	spans := []ui.Option[string]{{Value: day.String(), Label: locales.LastDay(cx)}, {Value: (7 * day).String(), Label: locales.LastWeek(cx)}, {Value: (30 * day).String(), Label: locales.LastMonth(cx)},
		{Value: (90 * day).String(), Label: locales.LastQuarter(cx)}, {Value: Retention.String(), Label: locales.Everything(cx)}, {Value: chosenDates, Label: locales.Dates(cx), TestID: chosenDates}}
	actions := []ui.Option[string]{{Value: ActionChanges, Label: locales.AllChanges(cx)}, {Value: Created, Label: actionText(cx, Created), TestID: "action-" + Created}, {Value: Updated, Label: actionText(cx, Updated), TestID: "action-" + Updated}, {Value: Deleted, Label: actionText(cx, Deleted), TestID: "action-" + Deleted}, {Value: Viewed, Label: actionText(cx, Viewed), TestID: "action-" + Viewed}, {Value: ActionAll, Label: locales.AllActions(cx)}}
	line := core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink}
	return core.VStack(core.Style{Gap: 8, FlexShrink: core.NoShrink, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}}, core.HStack(line,
		ui.Select[string]{Options: spans, Value: p.span.Get, Label: locales.Period(cx), Style: half, TestID: "period", OnChange: func(s string) {
			p.span.Set(s)
			if length, err := time.ParseDuration(s); err == nil {
				p.period.Set(period{length: length})
			} else {
				p.choose(p.dates.GetUntracked())
			}
		}},
		core.Show{When: p.legacy.Get, Then: func(cx *core.Scope) core.Node {
			return entered(p.typedAction, p.action, locales.ActionType(cx), "action-type", half)
		}, Else: func(cx *core.Scope) core.Node {
			return ui.Select[string]{Options: actions, Value: p.action.Get, OnChange: p.action.Set, Label: locales.Action(cx), Style: half, TestID: "action"}
		}},
		core.Show{When: func() bool { return p.span.Get() == chosenDates }, Then: func(cx *core.Scope) core.Node {
			return ui.DatePicker{Range: true, Label: locales.Dates(cx), Placeholder: locales.DatesHint(cx), Value: p.dates.Get, TestID: "dates-field", Style: rest,
				OnChange: func(v base.DateValue) {
					p.dates.Set(v)
					p.choose(v)
				},
				DisabledMatcher: func(d time.Time) bool {
					start := localDay(d)
					return start.After(time.Now()) || start.Before(time.Now().Add(-Retention))
				}}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			hint := locales.ActorHint(cx)
			if p.legacy.Get() {
				hint = locales.ActorHintLegacy(cx)
			}
			return entered(p.typedActor, p.actor, hint, "actor", beside)
		}),
		ui.Button{TextFunc: func() string {
			if n := p.narrowed(); n > 0 {
				return locales.FiltersSet(cx, kit.Count(cx, float64(n)))
			}
			return locales.Filters(cx)
		}, Icon: lucide.ListFilter, Variant: ui.ButtonGhost, TestID: "filters", OnPress: func() {
			p.wantsProducts.Set(true)
			p.filters.Set(!p.filters.GetUntracked())
		}}),
		core.Show{When: p.filters.Get, Then: func(cx *core.Scope) core.Node {
			zone := func(hint string) core.Node { return entered(p.typedZone, p.zone, hint, "zone", half) }
			return core.Show{When: p.legacy.Get, Then: func(cx *core.Scope) core.Node { return core.HStack(line, zone(locales.Zone(cx))) }, Else: func(cx *core.Scope) core.Node {
				return core.HStack(line, zone(locales.ZoneHint(cx)),
					ui.Select[Result]{Options: []ui.Option[Result]{{Label: locales.AnyResult(cx)}, {Value: Succeeded, Label: locales.Succeeded(cx), TestID: "result-success"}, {Value: Failed, Label: locales.Failed(cx), TestID: "result-failure"}}, Value: p.result.Get, OnChange: p.result.Set, Label: locales.Result(cx), Style: half, TestID: "result-filter"},
					p.productFilter(half),
					entered(p.typedResource, p.resource, locales.ResourceId(cx), "resource", half))
			}}
		}})
}

// narrowed is how many of the filters behind the button are set.
func (p *page) narrowed() int {
	n := 0
	for _, set := range []bool{p.zone.Get() != "", p.result.Get() != "", p.product.Get() != "", p.resource.Get() != ""} {
		if set {
			n++
		}
	}
	return n
}

// productFilter is a choice of the products Cloudflare names, or a field for one while it names none.
func (p *page) productFilter(style core.Style) core.Node {
	unnamed := func() bool {
		list, ok := p.products.Get()
		return p.products.State() == core.ResourceErrored || ok && len(list) == 0
	}
	return core.Show{When: unnamed, Then: func(cx *core.Scope) core.Node {
		return entered(p.typedProduct, p.product, locales.Product(cx), "product-name", style)
	}, Else: func(cx *core.Scope) core.Node {
		return ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
			list, _ := p.products.Get()
			options := []ui.Option[string]{{Label: locales.AllProducts(cx)}}
			for _, o := range list {
				options = append(options, ui.Option[string]{Value: o.Value, Label: o.Label, Group: o.Group, TestID: "product-" + o.Value})
			}
			return options
		}, Value: p.product.Get, OnChange: p.product.Set, Searchable: true, Label: locales.Product(cx), Style: style, TestID: "product"}
	}}
}

// choose makes a complete range of days the period, both days within it.
func (p *page) choose(v base.DateValue) {
	if v.Complete() {
		p.period.Set(period{from: localDay(v.Start), to: localDay(v.End).AddDate(0, 0, 1)})
	}
}

// localDay is the start of the user's day that d, a day in UTC as date values are, stands for.
func localDay(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}

// entered is a field for a filter Cloudflare compares as a whole, which therefore waits for the return key, or for the user to leave the field.
func entered(typed, value *core.Signal[string], label, testID string, style core.Style) core.Node {
	enter := func(s string) { value.Set(strings.TrimSpace(s)) }
	return ui.Input{Value: typed.Get, OnChange: func(s string) {
		typed.Set(s)
		if s == "" {
			enter(s)
		}
	}, OnSubmit: enter, OnBlur: func() { enter(typed.GetUntracked()) }, Placeholder: label, Label: label, Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: testID, Style: style}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	table := func(cx *core.Scope, get func() batch) core.Node {
		rows := func() []Entry {
			b, older := get(), p.older.Get()
			if older.filter != b.filter {
				return b.page.Entries
			}
			return append(slices.Clone(b.page.Entries), older.page.Entries...)
		}
		return kit.Table[Entry]{TestID: "entry", Label: locales.Title(cx), Rows: rows, Key: func(e Entry) string { return e.ID }, OnOpen: func(e Entry) { p.nav.Push(e) }, OnLoadMore: p.loadMore,
			Empty: kit.Blank{Icon: lucide.ScrollText, Title: locales.None(cx), TestID: "empty"},
			Columns: []kit.Column[Entry]{
				{Title: locales.Action(cx), Flex: 3, Text: func(e Entry) string { return whatText(cx, e) }},
				{Title: locales.Result(cx), Width: 88, Trailing: true, Text: func(e Entry) string { return resultText(cx, e.Failed) }, Cell: func(cx *core.Scope, row func() Entry) core.Node {
					return resultBadge(cx, func() bool { return row().Failed })
				}},
				{Title: locales.Resource(cx), Flex: 2, Wide: true, Text: func(e Entry) string { return onText(e) }},
				{Title: locales.Actor(cx), Flex: 2, Text: func(e Entry) string { return actorText(cx, e.Actor) }},
				{Title: locales.Ip(cx), Width: 112, Mono: true, Wide: true, Text: func(e Entry) string { return e.Actor.IP }},
				{Title: locales.Time(cx), Width: 128, Text: func(e Entry) string { return shortTime(cx, e.Time) }},
			}}
	}
	body := core.VStack(ui.FillRest,
		core.Show{When: func() bool { b, _ := p.first.Get(); return !b.locked }, Then: p.bar},
		kit.Async[batch]{Resource: p.first, Locked: func(b batch) bool { return b.locked }, Then: func(cx *core.Scope, get func() batch) core.Node {
			return core.Show{When: func() bool { return get().locked }, Then: lockedNote, Else: func(cx *core.Scope) core.Node { return table(cx, get) }}
		}}, kit.Trouble(cx, p.more.Err, p.loadMore))
	return kit.Page{Title: locales.Title(cx), TestID: "audit", Body: body, Actions: []core.Node{p.exportMenu(cx), kit.Refresh(cx, p.first.Loading, p.first.Refetch), kit.DashboardMenu(cx, kit.DashAudit.In(p.AccountID))}}.Screen(cx)
}

// lockedNote says what a session needs to read the log.
func lockedNote(cx *core.Scope) core.Node {
	return core.View{TestID: "locked", Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Padding: core.All(kit.Gutter * 2)}, Children: []core.Node{
		core.Icon{SVGFunc: lucide.LockKeyhole, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), Color: ui.ColorFaint}},
		core.Text{Content: locales.LockedTitle(cx), Style: ui.TypeTitle.Merge(core.Style{TextAlign: core.TextAlignCenter})},
		core.Text{Content: locales.Locked(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(420)})},
		kit.EditToken(cx),
	}}
}

// resultText is the word for how an action went.
func resultText(cx *core.Scope, failed bool) string {
	if failed {
		return locales.Failed(cx)
	}
	return locales.Succeeded(cx)
}

func resultBadge(cx *core.Scope, failed func() bool) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TestID: "result", TextFunc: func() string { return resultText(cx, failed()) }, VariantFunc: func() ui.BadgeVariant {
		if failed() {
			return ui.BadgeDanger
		}
		return ui.BadgeSuccess
	}}}}
}

func actionText(cx *core.Scope, action string) string {
	switch action {
	case Created:
		return locales.Create(cx)
	case Updated:
		return locales.Update(cx)
	case Deleted:
		return locales.Delete(cx)
	case Viewed:
		return locales.View(cx)
	}
	return action
}

// plain is a name of Cloudflare's, such as "dns_records", without what stands for its spaces.
func plain(name string) string { return strings.NewReplacer("_", " ", ".", " ").Replace(name) }

func kindText(r Resource) string { return plain(cmp.Or(r.Type, r.Product)) }

// whatText is what was done: in Cloudflare's words, or else by its action and the type of the resource.
func whatText(cx *core.Scope, e Entry) string {
	if e.Description != "" {
		return e.Description
	}
	return cmp.Or(strings.TrimSpace(plain(actionText(cx, e.Action))+" "+kindText(e.Resource)), e.ID)
}

// onText is what it was done to, by the zone's name where there is one.
func onText(e Entry) string { return cmp.Or(e.ZoneName, e.Resource.ID, kindText(e.Resource)) }

func actorText(cx *core.Scope, a Actor) string { return cmp.Or(a.Name(), typeText(cx, a.Type)) }

func typeText(cx *core.Scope, kind string) string {
	switch kind {
	case "user":
		return locales.TypeUser(cx)
	case "account":
		return locales.TypeAccount(cx)
	case "system":
		return locales.TypeSystem(cx)
	case "cloudflare_admin":
		return locales.TypeStaff(cx)
	case "delegated_service":
		return locales.TypeService(cx)
	}
	return kind
}

// contextText is how an actor reached Cloudflare.
func contextText(cx *core.Scope, context string) string {
	switch context {
	case "dash", "UI":
		return locales.ViaDash(cx)
	case "api", "API":
		return locales.ViaApi(cx)
	case "api_token":
		return locales.ViaToken(cx)
	case "api_key":
		return locales.ViaKey(cx)
	case "oauth":
		return locales.ViaOauth(cx)
	case "origin_ca_key":
		return locales.ViaOriginCa(cx)
	}
	return context
}

// shortTime is t to the minute, with its year unless that is this one.
func shortTime(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	skeleton := "MMMdjm"
	if t = t.Local(); t.Year() != time.Now().Year() {
		skeleton = "yMMMdjm"
	}
	return kit.Date(cx, t, skeleton)
}
