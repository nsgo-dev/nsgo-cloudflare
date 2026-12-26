package vectorize

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Vectorize indexes, with a page for each: what it holds, its vectors, and queries of them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the index of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the indexes, one of them when index has a name, and the vector with this ID when from is its index's page.
type route struct {
	index  Index
	from   *indexPage
	vector string
}

// page is what the view's pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	indexes *core.Resource[[]Index]
	confirm *kit.Confirm
	// writing is each index's last write until the index has taken it in, by the index's name, for its page to go on with when it opens again.
	writing map[string]*core.Signal[*write]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), confirm: kit.NewConfirm(cx), writing: map[string]*core.Signal[*write]{}}
	p.indexes = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Index, error) {
		return p.client.Indexes(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.indexes, func(i Index) route { return route{index: i} }), func(r route) kit.Item { return kit.Item{ID: r.index.Name, Name: r.index.Name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.from != nil:
			return r.from.vectorPage(cx, r.vector)
		case r.index.Name != "":
			return p.indexPage(cx, r.index)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.confirm}}
}

func (p *page) back() { p.nav.Pop(1) }

func (p *page) open(i Index) { p.nav.Push(route{index: i}) }

// list is the first page, of the account's indexes.
func (p *page) list(cx *core.Scope) base.NavPage {
	query, creating := core.NewSignal(cx, ""), core.NewSignal(cx, false)
	body := kit.Async[[]Index]{Resource: p.indexes, IsEmpty: func(l []Index) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Radar, Title: locales.None(cx), TestID: "no-indexes"},
		Then: func(cx *core.Scope, get func() []Index) core.Node {
			shown := func() []Index {
				return kit.Filter(get(), query.Get(), func(m kit.Matcher, i Index) bool { return m.Match(i.Name, i.Description, i.Preset) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, locales.Filter(cx))),
				sized(cx, func(cx *core.Scope, narrow bool) core.Node { return p.table(cx, shown, narrow) }))
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "vectorize", Body: core.Group{body, p.createForm(cx, creating)},
		Actions: []core.Node{kit.Refresh(cx, p.indexes.Loading, p.indexes.Refetch), kit.DashboardMenu(cx, kit.DashVectorize.In(p.AccountID)),
			kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, TestID: "create", OnPress: func() { creating.Set(true) }})}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, rows func() []Index, narrow bool) core.Node {
	return kit.Table[Index]{TestID: "index", Label: locales.Title(cx), Rows: rows, Key: func(i Index) string { return i.Name }, OnOpen: p.open,
		Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
		Columns: []kit.Column[Index]{
			{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(i Index) string { return i.Name }), Text: func(i Index) string { return i.Name }},
			{Title: locales.Description(cx), Flex: 3, Wide: true, Text: func(i Index) string { return i.Description }},
			{Title: locales.Dimensions(cx), Width: 80, End: true, Text: func(i Index) string {
				if narrow {
					return locales.DimensionsOf(cx, i.Dimensions)
				}
				return kit.Count(cx, float64(i.Dimensions))
			}},
			{Title: locales.Metric(cx), Width: 88, Text: func(i Index) string { return metricName(cx, i.Metric) }},
			{Title: locales.CreatedOn(cx), Width: 96, Wide: true, Text: func(i Index) string { return kit.Ago(cx, i.Created) }},
		}}
}

// sized fills the rest of a page with what build makes for its width, again when it passes the one where a table's rows stack.
func sized(cx *core.Scope, build func(cx *core.Scope, narrow bool) core.Node) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node { return build(cx, narrow.Get()) }),
	}}
}

// metricName is a metric's name, or as the API has it when newer than this package.
func metricName(cx *core.Scope, metric string) string {
	switch metric {
	case Cosine:
		return locales.Cosine(cx)
	case Euclidean:
		return locales.Euclidean(cx)
	case DotProduct:
		return locales.DotProduct(cx)
	}
	return metric
}

// problem is a line under a field that says what is wrong with it, and nothing while text is empty.
func problem(text func() string, id string) core.Node {
	return core.Show{When: func() bool { return text() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: id}
	}}
}

func note(text string) core.Node {
	return core.Text{Content: text, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
}

func stack(children ...core.Node) core.Node { return core.VStack(core.Style{Gap: 6}, children...) }

// pair puts two short fields side by side.
func pair(a, b core.Node) core.Node {
	half := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{core.VStack(half, a), core.VStack(half, b)}}
}

// whole is a whole number as it is typed, from least to most. A ui.NumberInput has what is typed only once its field is left, which a press on the button that uses it need not do.
type whole struct {
	text  *core.Signal[string]
	least int
	most  func() int
}

func newWhole(cx *core.Scope, n, least int, most func() int) whole {
	return whole{core.NewSignal(cx, strconv.Itoa(n)), least, most}
}

func (w whole) valid() bool {
	n, ok := input.Number(w.text.Get())
	return ok && n >= w.least && n <= w.most()
}

// get is the number, once it is valid.
func (w whole) get() int {
	n, _ := input.Number(w.text.GetUntracked())
	return n
}

func (w whole) field(cx *core.Scope, label, id string) core.Node {
	return stack(kit.TextField(label, w.text, ui.Input{KeyboardType: core.KeyboardNumber, TestID: id}), problem(func() string {
		if w.valid() {
			return ""
		}
		return locales.Between(cx, kit.Count(cx, float64(w.least)), kit.Count(cx, float64(w.most())))
	}, id+"-problem"))
}

var full = core.Style{Width: core.Pct(100)}

// createForm asks for a new index, and opens it once made.
func (p *page) createForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, description, model, metric := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, Cosine)
	dimensions := newWhole(cx, 768, MinDimensions, func() int { return MaxDimensions })
	core.Watch(cx, open.Get, func(bool) {
		name.Set("")
		description.Set("")
		model.Set("")
		metric.Set(Cosine)
		dimensions.text.Set("768")
	})
	models := []ui.Option[string]{{Label: locales.Custom(cx), TestID: "model-custom"}}
	for i, one := range Presets {
		models = append(models, ui.Option[string]{Value: one.Model, Label: locales.ModelSize(cx, one.Model, kit.Count(cx, float64(one.Dimensions))), TestID: "model-" + strconv.Itoa(i)})
	}
	metrics := make([]ui.Option[string], len(Metrics))
	for i, m := range Metrics {
		metrics[i] = ui.Option[string]{Value: m, Label: metricName(cx, m), TestID: "metric-" + m}
	}
	var made Index
	return kit.Form{Open: open, Title: locales.Create(cx), Action: locales.Create(cx), TestID: "index-form",
		Valid: func() bool {
			return CheckName(strings.TrimSpace(name.Get())) == nil && (model.Get() != "" || dimensions.valid())
		},
		Submit: func() func(ctx context.Context) error {
			i := Index{Name: strings.TrimSpace(name.GetUntracked()), Description: strings.TrimSpace(description.GetUntracked()), Preset: model.GetUntracked(), Dimensions: dimensions.get(), Metric: metric.GetUntracked()}
			return func(ctx context.Context) (err error) {
				if made, err = p.client.Create(ctx, p.AccountID, i); err != nil {
					// The index may be there all the same, when only the answer was lost.
					cx.Post(p.indexes.Refetch)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.Created(p.cx))
			p.indexes.Refetch()
			p.open(made)
		},
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			stack(kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "index-name"}),
				problem(func() string {
					if n := strings.TrimSpace(name.Get()); n != "" && CheckName(n) != nil {
						return locales.BadName(cx)
					}
					return ""
				}, "index-name-problem")),
			kit.TextField(locales.Description(cx), description, ui.Input{TestID: "index-description"}),
			kit.Field{Label: locales.Model(cx), Control: ui.Select[string]{Options: models, Value: model.Get, OnChange: model.Set, Label: locales.Model(cx), Style: full, TestID: "index-model"}},
			core.Show{When: func() bool { return model.Get() == "" }, Then: func(cx *core.Scope) core.Node {
				return pair(
					dimensions.field(cx, locales.Dimensions(cx), "index-dimensions"),
					kit.Field{Label: locales.Metric(cx), Control: ui.Select[string]{Options: metrics, Value: metric.Get, OnChange: metric.Set, Label: locales.Metric(cx), Style: full, TestID: "index-metric"}})
			}},
			note(locales.Fixed(cx)),
		)}}
}

// write is a change that the index has yet to take in.
type write struct {
	mutation string
	// last is the mutation the index had taken in when last seen, nil until it is; passed counts those that came since the write, and at is when the latest did.
	last   *string
	passed int
	at     time.Time
}

// rest is how long after somebody else's write the index is taken to hold this one too.
const rest = 30 * time.Second

// done reports whether the index has taken w in, by what it says of itself at now. It names only the last write of the batch it took in, which may be another program's that came with this one. The next batch is then sure to have both, or no news for a while.
func (w *write) done(i Info, now time.Time) bool {
	switch {
	case i.Mutation == w.mutation:
		return true
	case w.last == nil:
	case *w.last == i.Mutation:
		return w.passed > 0 && now.Sub(w.at) >= rest
	default:
		w.passed, w.at = w.passed+1, now
	}
	w.last = &i.Mutation
	return w.passed > 1
}
