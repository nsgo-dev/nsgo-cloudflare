package d1

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// insights are the statements that take the most of a database, and the indexes Cloudflare suggests for them.
type insights struct {
	d     *databasePage
	order *core.Signal[Order]
	top   *core.Resource[[]Insight]
	// indexes are not of a period: Cloudflare looks at a day at a time.
	indexes *core.Resource[[]Recommendation]
}

// asked is which statements the list has.
type asked struct {
	period Period
	order  Order
}

// newInsights loads the statements of period, once it reports true.
func newInsights(cx *core.Scope, d *databasePage, period func() (Period, bool)) *insights {
	n := &insights{d: d, order: core.NewSignal(cx, ByRowsRead)}
	n.top = core.NewResource(cx, func() (asked, bool) {
		at, ok := period()
		return asked{at, n.order.Get()}, ok
	}, func(ctx context.Context, a asked, _ core.ResourceInfo) ([]Insight, error) {
		return d.client.Insights(ctx, d.AccountID, d.db.ID, a.period, a.order)
	})
	n.indexes = core.NewResource(cx, d.on(tabMetrics), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Recommendation, error) {
		return d.client.Recommendations(ctx, d.AccountID, d.db.ID)
	})
	return n
}

func (n *insights) loading() bool { return n.top.Loading() || n.indexes.Loading() }

func (n *insights) refetch() {
	n.top.Refetch()
	n.indexes.Refetch()
}

// fewStatements are what the list shows until the user asks for the rest.
const fewStatements = 10

// statements lists the statements by what they took. Pressing one puts it in the console, to ask for its plan.
func (n *insights) statements(cx *core.Scope) core.Node {
	every := core.NewSignal(cx, false)
	names := map[Order]string{ByRowsRead: locales.RowsRead(cx), ByRowsWritten: locales.RowsWritten(cx), ByTime: locales.TotalTime(cx), ByRuns: locales.Runs(cx)}
	options := make([]ui.Option[Order], len(orders))
	for i := range options {
		options[i] = ui.Option[Order]{Value: Order(i), Label: names[Order(i)], TestID: "order-" + strconv.Itoa(i)}
	}
	list := func(cx *core.Scope, get func() []Insight) core.Node {
		shown := func() []Insight {
			l := get()
			if !every.Get() {
				l = l[:min(len(l), fewStatements)]
			}
			return l
		}
		return ui.FormSection{TestID: "statements", FooterFunc: func() string {
			if every.Get() && len(get()) >= InsightLimit {
				return locales.Highest(cx, strconv.Itoa(InsightLimit))
			}
			return ""
		}, Children: []core.Node{
			core.Each(shown, func(i Insight) string { return i.SQL }, n.statement),
			core.Show{When: func() bool { return !every.Get() && len(get()) > fewStatements }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.ShowMore(cx), Variant: ui.FormRowAccent, OnPress: func() { every.Set(true) }, TestID: "more-statements"}
			}},
		}}
	}
	return core.VStack(core.Style{Gap: 8},
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: 12}}, Children: []core.Node{
			core.Text{Content: locales.TopStatements(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium, FlexShrink: core.Shrink(1)})},
			ui.Select[Order]{Value: n.order.Get, OnChange: n.order.Set, Options: options, Label: locales.SortBy(cx), Style: core.Style{Width: core.Pt(150), FlexShrink: core.NoShrink}, TestID: "order"},
		}},
		kit.Async[[]Insight]{Resource: n.top, IsEmpty: func(l []Insight) bool { return len(l) == 0 }, Style: core.Style{MinHeight: core.Pt(160)},
			Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoStatements(cx), TestID: "no-statements"}, Then: list})
}

// statement is a row of the list: the number it is ordered by at its end, and all of them under the statement.
func (n *insights) statement(cx *core.Scope, item func() Insight, _ func() int) core.Node {
	count := func(v int64) string { return kit.Count(cx, float64(v)) }
	value := func() string {
		switch i := item(); n.order.Get() {
		case ByRowsWritten:
			return count(i.RowsWritten)
		case ByTime:
			return spent(cx, i.Time)
		case ByRuns:
			return count(i.Runs)
		default:
			return count(i.RowsRead)
		}
	}
	return kit.Row(ui.FormRow{TitleFunc: func() string { return oneLine(item().SQL, 300) }, TitleMaxLines: 2, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 17},
		DetailFunc: func() string {
			i := item()
			parts := []string{locales.RunCount(cx, int(i.Runs)), locales.OnAverage(cx, spent(cx, i.Average())), locales.ReadWritten(cx, count(i.RowsRead), count(i.RowsWritten))}
			if share, ok := i.Efficiency(); ok {
				parts = append(parts, locales.Returned(cx, i18n.FormatNumberWith(cx.Env().Language(), share, i18n.NumberOptions{Percent: true, MaxSignificant: 2})))
			}
			return strings.Join(parts, " · ")
		},
		Control: kit.Aside(value),
		OnPress: func() { n.d.query(Explain(core.Untracked(cx, item).SQL)) }}, value)
}

// recommended is a section of the suggested indexes, or what kept them from loading; there is none without either. The user runs what it puts in the console.
func (n *insights) recommended(cx *core.Scope) core.Node {
	list := func() []Recommendation {
		l, _ := n.indexes.Get()
		return l
	}
	return core.Group{
		kit.Trouble(cx, n.indexes.Err, n.indexes.Refetch),
		core.Show{When: func() bool { return n.indexes.Err() == nil && len(list()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.RecommendedIndexes(cx), Footer: locales.RecommendedNote(cx), TestID: "recommended", Children: []core.Node{
				core.Each(list, func(r Recommendation) string { return r.ID + r.SQL }, n.recommendation),
			}}
		}},
	}
}

func (n *insights) recommendation(cx *core.Scope, item func() Recommendation, _ func() int) core.Node {
	helps := func() string {
		r := item()
		var runs, read int64
		for _, s := range r.Statements {
			runs, read = runs+s.Runs, read+s.RowsRead
		}
		if len(r.Statements) == 0 {
			return ""
		}
		return locales.Helps(cx, len(r.Statements), kit.Count(cx, float64(read)), locales.RunCount(cx, int(runs)))
	}
	return ui.FormRow{TitleFunc: func() string { return item().Summary }, DetailFunc: func() string { return kit.Sentences(item().Reasoning, helps()) }, TestID: "recommendation-" + core.Untracked(cx, item).ID,
		Below: core.VStack(core.Style{Gap: 8, Padding: core.Edges{Top: 6, Bottom: 4}},
			core.Text{ContentFunc: func() string { return item().SQL }, Selectable: core.SelectableOn, Style: ui.TypeCode},
			ui.Button{Text: locales.ToConsole(cx), LabelFunc: func() string { return locales.ToConsole(cx) + ": " + item().Summary }, Variant: ui.ButtonSecondary, Style: core.Style{AlignSelf: core.AlignStart},
				OnPress: func() { n.d.query(core.Untracked(cx, item).SQL) }, TestID: "try-index"}),
		Control: core.Show{When: func() bool { return item().High }, Then: func(cx *core.Scope) core.Node {
			return ui.Badge{Text: locales.HighPriority(cx), Variant: ui.BadgeWarn}
		}}}
}

// spent writes a time inside the database in the unit that suits it.
func spent(cx *core.Scope, d time.Duration) string {
	if d < 10*time.Second {
		return milliseconds(cx, float64(d)/float64(time.Millisecond))
	}
	n, unit := d.Seconds(), "second"
	switch {
	case d >= 2*time.Hour:
		n, unit = d.Hours(), "hour"
	case d >= 2*time.Minute:
		n, unit = d.Minutes(), "minute"
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(int64(n)), unit, i18n.ShortWidth)
}
