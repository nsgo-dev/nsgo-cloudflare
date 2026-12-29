package vectorize

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize/locales"
)

const (
	nearVector = "vector"
	nearID     = "id"
)

// queryForm is a query of an index and what it found, both kept while the index's page is open.
type queryForm struct {
	x  *indexPage
	cx *core.Scope

	near, vector, id, namespace, filter, metadata *core.Signal[string]
	topK                                          whole
	values                                        *core.Signal[bool]
	// size is how many numbers the vector's text has, -1 when it is no list of them.
	size *core.Memo[int]
	most *core.Memo[int]

	task *kit.Task
	// turn numbers the queries, for the answer to one that was given up to be left out.
	turn int
	// found is nil until a query was answered.
	found *core.Signal[*[]Match]
}

func newQueryForm(cx *core.Scope, x *indexPage) *queryForm {
	text := func(s string) *core.Signal[string] { return core.NewSignal(cx, s) }
	q := &queryForm{x: x, cx: cx, near: text(nearVector), vector: text(""), id: text(""), namespace: text(""), filter: text(""), metadata: text(MetadataAll), values: core.NewSignal(cx, false),
		task: kit.NewTask(cx), found: core.NewSignal[*[]Match](cx, nil)}
	q.size = core.NewMemo(cx, func() int {
		v, err := parseVector(q.vector.Get())
		if err != nil {
			return -1
		}
		return len(v)
	})
	q.most = core.NewMemo(cx, func() int { return Query{Values: q.values.Get(), Metadata: q.metadata.Get()}.Most() })
	q.topK = newWhole(cx, 10, 1, q.most.Get)
	core.Watch(cx, q.most.Get, func(most int) {
		if q.topK.get() > most {
			q.topK.text.Set(strconv.Itoa(most))
		}
	})
	return q
}

// parseVector reads a vector as people have it at hand: a JSON array, its numbers without the brackets, an array around one such as embedding APIs answer, or a whole stored vector.
func parseVector(text string) ([]float32, error) {
	text = strings.Trim(strings.TrimSpace(text), ",")
	if text == "" {
		return nil, nil
	}
	if gjson.Parse(text).IsObject() {
		var v Vector
		err := segjson.Unmarshal([]byte(text), &v)
		return v.Values, err
	}
	if !strings.HasPrefix(text, "[") {
		text = "[" + text + "]"
	}
	var values []float32
	err := segjson.Unmarshal([]byte(text), &values)
	if err != nil {
		var around [][]float32
		if segjson.Unmarshal([]byte(text), &around) == nil && len(around) == 1 {
			return around[0], nil
		}
	}
	return values, err
}

func (q *queryForm) vectorProblem() string {
	switch n, size := q.size.Get(), q.x.index.Dimensions; {
	case strings.TrimSpace(q.vector.Get()) == "" || n == size:
		return ""
	case n < 0:
		return locales.BadVector(q.cx)
	default:
		return locales.VectorSize(q.cx, n, kit.Count(q.cx, float64(size)))
	}
}

// compactFilter is the filter's JSON without spaces, nil when it is empty.
func compactFilter(text string) (json.RawMessage, error) {
	if text = strings.TrimSpace(text); text == "" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := segjson.Unmarshal([]byte(text), &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("null is no filter")
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return pretty.Ugly([]byte(text)), nil
}

func (q *queryForm) filterProblem() string {
	switch filter, err := compactFilter(q.filter.Get()); {
	case err != nil:
		return locales.BadFilter(q.cx)
	case len(filter) >= MaxFilter:
		return locales.LongFilter(q.cx)
	}
	return ""
}

func (q *queryForm) namespaceProblem() string {
	if len(strings.TrimSpace(q.namespace.Get())) > MaxName {
		return locales.BadNamespace(q.cx)
	}
	return ""
}

func (q *queryForm) valid() bool {
	if q.near.Get() == nearID && strings.TrimSpace(q.id.Get()) == "" || q.near.Get() == nearVector && q.size.Get() != q.x.index.Dimensions {
		return false
	}
	return q.topK.valid() && q.filterProblem() == "" && q.namespaceProblem() == ""
}

// similar asks for the vectors nearest to the stored one with this ID, everywhere in the index.
func (q *queryForm) similar(id string) {
	q.cx.Batch(func() {
		q.near.Set(nearID)
		q.id.Set(id)
		q.namespace.Set("")
		q.filter.Set("")
	})
	// What a query before this one is about to find is for other fields.
	q.task.Stop()
	q.found.Set(nil)
	q.run()
}

func (q *queryForm) run() {
	if !core.Untracked(q.cx, q.valid) {
		return
	}
	in := Query{TopK: q.topK.get(), Namespace: strings.TrimSpace(q.namespace.GetUntracked()), Values: q.values.GetUntracked(), Metadata: q.metadata.GetUntracked()}
	if q.near.GetUntracked() == nearID {
		in.ID = strings.TrimSpace(q.id.GetUntracked())
	} else {
		in.Vector, _ = parseVector(q.vector.GetUntracked())
	}
	in.Filter, _ = compactFilter(q.filter.GetUntracked())
	// Return in the ID's field asks again while a query is on its way, whose answer nobody waits for then.
	q.task.Stop()
	q.turn++
	turn := q.turn
	var found []Match
	q.task.RunQuiet(func(ctx context.Context) (err error) {
		found, err = q.x.client.Query(ctx, q.x.AccountID, q.x.index.Name, in)
		return err
	}, func() {
		if turn == q.turn {
			q.found.Set(&found)
		}
	})
}

// render is the fields beside what the query found, or over it in a narrow window.
func (q *queryForm) render(cx *core.Scope) core.Node {
	return sized(cx, func(cx *core.Scope, narrow bool) core.Node {
		if narrow {
			return kit.Scroll(q.fields(cx), q.results(cx, true))
		}
		return core.View{Style: ui.FillRest.Merge(core.Style{Direction: core.Row, Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(320), FlexShrink: core.NoShrink, Borders: core.Edges{Right: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{kit.Scroll(q.fields(cx))}},
			core.VStack(ui.FillRest, q.results(cx, false)),
		}}
	})
}

func (q *queryForm) fields(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	returned := []ui.Option[string]{{Value: MetadataAll, Label: locales.ReturnAll(cx), TestID: "return-all"}, {Value: MetadataIndexed, Label: locales.ReturnIndexed(cx), TestID: "return-indexed"}, {Value: MetadataNone, Label: locales.ReturnNone(cx), TestID: "return-none"}}
	// filterable names the properties a filter can use, which nothing else on the page does.
	filterable := func() string {
		list, ok := q.x.properties.Get()
		if !ok || q.x.properties.Err() != nil {
			return ""
		}
		if len(list) == 0 {
			return locales.NotFilterable(cx)
		}
		names := make([]string, len(list))
		for i, m := range list {
			names[i] = m.Property
		}
		return locales.Filterable(cx, strings.Join(names, ", "))
	}
	return core.VStack(core.Style{Gap: 14},
		ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Near(cx), Value: q.near.Get, OnChange: q.near.Set, TestID: "near", Options: []ui.Option[string]{
			{Value: nearVector, Label: locales.ByVector(cx), TestID: "near-vector"}, {Value: nearID, Label: locales.ById(cx), TestID: "near-id"}}},
		core.Show{When: func() bool { return q.near.Get() == nearID },
			Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.Id(cx), q.id, ui.Input{Style: mono, TestID: "query-id", OnSubmit: func(string) { q.run() }})
			},
			Else: func(cx *core.Scope) core.Node {
				return stack(kit.TextField(locales.Vector(cx), q.vector, ui.Input{Placeholder: "[0.12, -0.03, …]", Multiline: true, Style: mono.Merge(core.Style{MinHeight: core.Pt(64), MaxHeight: core.Pt(120)}), TestID: "query-vector"}),
					problem(q.vectorProblem, "vector-problem"))
			}},
		pair(
			q.topK.field(cx, locales.TopK(cx), "query-top"),
			stack(kit.TextField(locales.Namespace(cx), q.namespace, ui.Input{Placeholder: locales.Everywhere(cx), TestID: "query-namespace"}), problem(q.namespaceProblem, "namespace-problem"))),
		stack(kit.TextField(locales.FilterBy(cx), q.filter, ui.Input{Placeholder: `{"price": {"$lt": 20}}`, Multiline: true, Style: mono.Merge(core.Style{MinHeight: core.Pt(44), MaxHeight: core.Pt(96)}), TestID: "query-filter"}),
			problem(q.filterProblem, "filter-problem"),
			core.Show{When: func() bool { return filterable() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: filterable, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "filterable"}
			}}),
		kit.Field{Label: locales.ReturnMetadata(cx), Control: ui.Select[string]{Options: returned, Value: q.metadata.Get, OnChange: q.metadata.Set, Label: locales.ReturnMetadata(cx), Style: full, TestID: "return-metadata"}},
		core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween, Gap: 8}, core.Text{Content: locales.ReturnValues(cx), Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			ui.Switch{Label: locales.ReturnValues(cx), Checked: q.values.Get, OnChange: q.values.Set, TestID: "return-values"}),
		ui.Button{Text: locales.Run(cx), Icon: lucide.Play, Busy: q.task.Busy, Disabled: func() bool { return !q.valid() }, OnPress: q.run, Style: full, TestID: "run"},
		core.Show{When: func() bool { return q.task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string {
				if err := q.task.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "query-error"}
		}},
	)
}

// scoreText is a score with as many digits as tell near ones apart.
func scoreText(cx *core.Scope, score float64) string {
	return i18n.FormatNumberWith(cx.Env().Language(), score, i18n.NumberOptions{MinFraction: 4, MaxFraction: 4})
}

// results are the matches, at most a hundred. In a narrow window they stand on the page that the fields scroll in.
func (q *queryForm) results(_ *core.Scope, narrow bool) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		found := q.found.Get()
		switch {
		case found == nil && narrow:
			return nil
		case found == nil && q.task.Busy():
			return core.View{Style: ui.FillRest.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{ui.Spinner{Label: locales.Run(cx)}}}
		case found == nil:
			return kit.Blank{Icon: lucide.Radar, Title: locales.NoQuery(cx), TestID: "no-query"}
		case len(*found) == 0:
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoResults(cx), TestID: "no-results"}
		}
		rows := make([]core.Node, len(*found))
		for i, m := range *found {
			score := scoreText(cx, m.Score)
			rows[i] = ui.FormRow{Title: m.ID, TitleStyle: ui.TypeLabel, TestID: "match", Label: locales.ScoreOf(cx, m.ID, score), OnPress: func() { q.x.openVector(m.ID) }, Below: details(m),
				Control: core.Text{Content: score, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}}
		}
		section := ui.FormSection{Title: locales.Results(cx, len(*found)), Children: rows, TestID: "results"}
		if narrow {
			return section
		}
		return kit.Scroll(section)
	})
}

// details are what a match has beside its ID and score.
func details(m Match) core.Node {
	var under []core.Node
	line := func(text string, lines int, style core.Style) {
		under = append(under, core.Text{Content: text, MaxLines: lines, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}).Merge(style)})
	}
	mono := core.Style{FontFamily: ui.Mono, FontSize: 11}
	if m.Namespace != "" {
		line(m.Namespace, 1, core.Style{})
	}
	if m.Metadata != nil {
		line(string(m.Metadata), 2, mono)
	}
	if len(m.Values) > 0 {
		line(short(m.Values, 8), 1, mono)
	}
	if len(under) == 0 {
		return nil
	}
	return core.VStack(core.Style{Gap: 2, MinWidth: core.Pt(0)}, under...)
}
