package pipelines

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pipelines/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's pipelines, streams and sinks, with a page for each, and makes and deletes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the pipeline, stream or sink with this ID, over the lists. One that is not there says so and leaves the lists.
	Item string
	// Back, when set, puts a back button before the first page's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page.
const (
	tabPipelines = "pipelines"
	tabStreams   = "streams"
	tabSinks     = "sinks"
)

// route is a page of the stack: the tabs when it names nothing.
type route struct {
	// key tells the pages apart, so that each can take itself off wherever it stands.
	key      int
	pipeline *Pipeline
	stream   *Stream
	sink     *Sink
}

// page is the view's state, which its pages share.
type page struct {
	View
	cx        *core.Scope
	client    *Client
	nav       *base.Nav[route]
	keys      int
	tab       *core.Signal[string]
	query     *core.Signal[string]
	pipelines *core.Resource[[]Pipeline]
	streams   *core.Resource[[]Stream]
	sinks     *core.Resource[[]Sink]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabPipelines), query: core.NewSignal(cx, "")}
	p.pipelines = resource(p, p.client.Pipelines)
	p.streams = resource(p, p.client.Streams)
	p.sinks = resource(p, p.client.Sinks)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, p.items, itemOf, p.push)
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.pipeline != nil:
			return p.pipelinePage(cx, r.key, *r.pipeline)
		case r.stream != nil:
			return p.streamPage(cx, r.key, *r.stream)
		case r.sink != nil:
			return p.sinkPage(cx, r.key, *r.sink)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.screen(cx)
	})
}

// items are the pages of what View.Item can name.
func (p *page) items() (all []route, known bool, err error) {
	pipelines, ok, _ := kit.Listed(p.pipelines, func(one Pipeline) route { return route{pipeline: &one} })()
	streams, found, _ := kit.Listed(p.streams, func(one Stream) route { return route{stream: &one} })()
	sinks, have, _ := kit.Listed(p.sinks, func(one Sink) route { return route{sink: &one} })()
	return slices.Concat(pipelines, streams, sinks), ok && found && have, nil
}

func itemOf(r route) kit.Item {
	switch {
	case r.pipeline != nil:
		return kit.Item{ID: r.pipeline.ID, Name: r.pipeline.Name}
	case r.stream != nil:
		return kit.Item{ID: r.stream.ID, Name: r.stream.Name}
	case r.sink != nil:
		return kit.Item{ID: r.sink.ID, Name: r.sink.Name}
	}
	return kit.Item{}
}

// resource is a list of the account's.
func resource[T any](p *page, read func(ctx context.Context, accountID string) ([]T, error)) *core.Resource[[]T] {
	return kit.NewResource(p.cx, p.Session, p.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]T, error) { return read(ctx, p.AccountID) })
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others, one that came to stand on it too.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

func (p *page) screen(cx *core.Scope) base.NavPage {
	making := map[string]*core.Signal[bool]{}
	for _, tab := range []string{tabPipelines, tabStreams, tabSinks} {
		making[tab] = core.NewSignal(cx, false)
	}
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, Label: locales.Title(cx), TestID: "tabs", OnChange: func(tab string) {
		p.query.Set("")
		p.tab.Set(tab)
	}, Options: []ui.Option[string]{{Value: tabPipelines, Label: locales.Pipelines(cx), TestID: "tab-pipelines"}, {Value: tabStreams, Label: locales.Streams(cx), TestID: "tab-streams"}, {Value: tabSinks, Label: locales.Sinks(cx), TestID: "tab-sinks"}}}
	body := core.VStack(ui.FillRest, kit.Strip(cx, tabs), core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabStreams:
			return p.streamsView(cx)
		case tabSinks:
			return p.sinksView(cx)
		}
		return p.pipelinesView(cx)
	}))
	loading := func() bool {
		switch p.tab.Get() {
		case tabStreams:
			return p.streams.Loading()
		case tabSinks:
			return p.sinks.Loading()
		}
		return p.pipelines.Loading()
	}
	// A pipeline's form offers the streams and sinks there are, so all of them load again.
	refresh := func() {
		p.pipelines.Refetch()
		p.streams.Refetch()
		p.sinks.Refetch()
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		tab := p.tab.Get()
		label := map[string]string{tabPipelines: locales.AddPipeline(cx), tabStreams: locales.AddStream(cx), tabSinks: locales.AddSink(cx)}[tab]
		// Beside the whole words a phone cuts the page's own name.
		text := func() string {
			if cx.Env().Window().Width < kit.CompactWidth {
				return locales.Add(cx)
			}
			return label
		}
		return kit.New(ui.Button{TextFunc: text, Label: label, Icon: lucide.Plus, TestID: "add", OnPress: func() { making[tab].Set(true) }})
	})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.tab.Get() == tabSinks {
			return kit.DashboardMenu(cx, kit.DashSinks.In(p.AccountID))
		}
		return kit.DashboardMenu(cx, kit.DashPipelines.In(p.AccountID))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "pipelines", Body: core.Group{body, p.pipelineForm(cx, making[tabPipelines]), p.streamForm(cx, making[tabStreams]), p.sinkForm(cx, making[tabSinks])},
		Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// listing is the table of a tab, with a field that searches the texts of each row.
func listing[T any](cx *core.Scope, p *page, r *core.Resource[[]T], empty kit.Blank, search string, texts func(T) []string, t kit.Table[T]) core.Node {
	return kit.Async[[]T]{Resource: r, IsEmpty: func(l []T) bool { return len(l) == 0 }, Empty: empty, Then: func(cx *core.Scope, get func() []T) core.Node {
		t.Rows = func() []T {
			q := p.query.Get()
			return slices.DeleteFunc(slices.Clone(get()), func(one T) bool { return !kit.Matches(q, texts(one)...) })
		}
		t.Empty = kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, search)), t)
	}}
}

func (p *page) pipelinesView(cx *core.Scope) core.Node {
	return listing(cx, p, p.pipelines, kit.Blank{Icon: lucide.Combine, Title: locales.NoPipelines(cx), TestID: "no-pipelines"}, locales.SearchPipelines(cx),
		func(p Pipeline) []string { return []string{p.Name, p.SQL} },
		kit.Table[Pipeline]{TestID: "pipeline", Label: locales.Pipelines(cx), Key: func(p Pipeline) string { return p.Name }, OnOpen: func(one Pipeline) { p.push(route{pipeline: &one}) },
			Columns: []kit.Column[Pipeline]{
				{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(p Pipeline) string { return p.Name }), Text: func(p Pipeline) string { return p.Name }},
				{Title: "SQL", Flex: 4, Mono: true, Text: func(p Pipeline) string { return strings.Join(strings.Fields(p.SQL), " ") }},
				{Title: locales.Status(cx), Width: 104, Trailing: true, Text: func(p Pipeline) string { return statusText(cx, p.Status) }, Cell: func(cx *core.Scope, row func() Pipeline) core.Node {
					return statusBadge(cx, func() string { return row().Status })
				}},
			}})
}

// statusText is a pipeline's state, or Cloudflare's word for one the documentation does not have.
func statusText(cx *core.Scope, status string) string {
	switch status {
	case Running:
		return locales.Running(cx)
	case Failed:
		return locales.Failed(cx)
	}
	return status
}

func statusBadge(cx *core.Scope, status func() string) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return statusText(cx, status()) }, VariantFunc: func() ui.BadgeVariant {
		switch status() {
		case Running:
			return ui.BadgeSuccess
		case Failed:
			return ui.BadgeDanger
		}
		return ui.BadgeNeutral
	}}}}
}

func (p *page) streamsView(cx *core.Scope) core.Node {
	return listing(cx, p, p.streams, kit.Blank{Icon: lucide.Inbox, Title: locales.NoStreams(cx), TestID: "no-streams"}, locales.SearchStreams(cx),
		func(s Stream) []string { return []string{s.Name, s.Endpoint} },
		kit.Table[Stream]{TestID: "stream", Label: locales.Streams(cx), Key: func(s Stream) string { return s.Name }, OnOpen: func(one Stream) { p.push(route{stream: &one}) },
			Columns: []kit.Column[Stream]{
				{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(s Stream) string { return s.Name }), Text: func(s Stream) string { return s.Name }},
				{Title: locales.From(cx), Flex: 2, Text: func(s Stream) string {
					var from []string
					if s.HTTP {
						from = append(from, "HTTP")
					}
					if s.Worker {
						from = append(from, "Workers")
					}
					return strings.Join(from, ", ")
				}},
				{Title: locales.Events(cx), Flex: 2, Text: func(s Stream) string {
					if len(s.Fields) == 0 {
						return locales.AnyJson(cx)
					}
					return locales.FieldCount(cx, len(s.Fields))
				}},
				{Title: locales.Created(cx), Width: 104, Trailing: true, Compare: kit.ByTime(func(s Stream) time.Time { return s.Created }), Text: func(s Stream) string { return kit.Ago(cx, s.Created) }},
			}})
}

func (p *page) sinksView(cx *core.Scope) core.Node {
	return listing(cx, p, p.sinks, kit.Blank{Icon: lucide.Cylinder, Title: locales.NoSinks(cx), TestID: "no-sinks"}, locales.SearchSinks(cx),
		func(s Sink) []string { return []string{s.Name, s.destination()} },
		kit.Table[Sink]{TestID: "sink", Label: locales.Sinks(cx), Key: func(s Sink) string { return s.Name }, OnOpen: func(one Sink) { p.push(route{sink: &one}) },
			Columns: []kit.Column[Sink]{
				{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(s Sink) string { return s.Name }), Text: func(s Sink) string { return s.Name }},
				{Title: locales.Destination(cx), Flex: 3, Compare: kit.ByText(Sink.destination), Text: Sink.destination},
				{Title: locales.Format(cx), Width: 104, Trailing: true, Text: func(s Sink) string { return s.formatName() }},
			}})
}

// destination is where a sink writes: a bucket and a folder of it, or a table in a bucket's catalog.
func (s Sink) destination() string {
	if s.Kind == Catalog {
		return s.Bucket + " · " + strings.TrimPrefix(s.Namespace+"."+s.Table, ".")
	}
	return strings.TrimSuffix(s.Bucket+"/"+strings.TrimPrefix(s.Path, "/"), "/")
}

// formatName is what the files of a sink are.
func (s Sink) formatName() string {
	switch {
	case s.Kind == Catalog:
		return "Iceberg"
	case s.Format == JSON:
		return "JSON"
	case s.Format == Parquet:
		return "Parquet"
	}
	return cmp.Or(s.Format, s.Kind)
}
