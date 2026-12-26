package vectorize

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	tabOverview = "overview"
	tabVectors  = "vectors"
	tabQuery    = "query"
)

// indexPage is the state of the page of an index, which the pages of its vectors share.
type indexPage struct {
	*page
	cx         *core.Scope
	index      Index
	tab        *core.Signal[string]
	info       *core.Resource[Info]
	properties *core.Resource[[]MetadataIndex]
	// writing is the last write until the index has taken it in.
	writing *core.Signal[*write]

	// ids are the loaded vectors, and wanted how many a reload is to bring back.
	ids      *core.Resource[Page]
	wanted   atomic.Int64
	more     *kit.Task
	filter   *core.Signal[string]
	selected *core.Signal[map[string]bool]

	query     *queryForm
	importing *importing
}

func (p *page) indexPage(cx *core.Scope, index Index) base.NavPage {
	x := &indexPage{page: p, cx: cx, index: index, tab: core.NewSignal(cx, tabOverview), more: kit.NewTask(cx), filter: core.NewSignal(cx, ""), selected: core.NewSignalFunc(cx, map[string]bool{}, nil)}
	if p.writing[index.Name] == nil {
		p.writing[index.Name] = core.NewSignal[*write](p.cx, nil)
	}
	x.writing = p.writing[index.Name]
	gone := errors.New(locales.IndexGone(cx))
	// known is err in the user's language when it says that the index is not there.
	known := func(err error) error {
		if missing(err) {
			return gone
		}
		return err
	}
	x.info = kit.NewResource(cx, p.Session, p.AccountID+"/"+index.Name, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Info, error) {
		i, err := p.client.Info(ctx, p.AccountID, index.Name)
		return i, known(err)
	})
	x.properties = kit.NewResource(cx, p.Session, p.AccountID+"/"+index.Name, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]MetadataIndex, error) {
		list, err := p.client.MetadataIndexes(ctx, p.AccountID, index.Name)
		return list, known(err)
	})
	x.ids = core.NewResource(cx, x.on(tabVectors), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Page, error) {
		all, err := x.read(ctx, Page{}, int(x.wanted.Load()))
		return all, known(err)
	})
	kit.Steady(cx, func() bool { return len(x.selected.Get()) > 0 })
	x.query = newQueryForm(cx, x)
	x.importing = newImporting(cx, x)
	core.Watch(cx, x.writing.Get, func(w *write) {
		if w != nil {
			x.poll(w, time.Second)
		}
	})

	menu := core.NewSignal(cx, false)
	adding := core.NewSignal(cx, false)
	shows := func(tab string) func() bool { return func() bool { return x.tab.Get() == tab } }
	body := core.VStack(ui.FillRest,
		kit.Bar(ui.Tabs[string]{Variant: ui.TabsSegmented, Value: x.tab.Get, OnChange: x.tab.Set, Label: locales.Section(cx), TestID: "tabs", Options: []ui.Option[string]{
			{Value: tabOverview, Label: locales.Overview(cx), TestID: "tab-overview"},
			{Value: tabVectors, Label: locales.Vectors(cx), TestID: "tab-vectors"},
			{Value: tabQuery, Label: locales.Query(cx), TestID: "tab-query"},
		}}),
		core.Show{When: func() bool { return x.writing.Get() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.View{Role: core.RoleStatus, TestID: "processing", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.NoShrink, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}}, Children: []core.Node{
				ui.Spinner{Size: 14, Label: locales.Processing(cx)},
				core.Text{Content: locales.Processing(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
			}}
		}},
		core.Show{When: shows(tabOverview), Then: func(cx *core.Scope) core.Node { return x.overview(cx, adding) }},
		core.Show{When: shows(tabVectors), Then: x.vectors},
		core.Show{When: shows(tabQuery), Then: x.query.render},
	)
	add := func(variant ui.ButtonVariant) func(cx *core.Scope) core.Node {
		return func(cx *core.Scope) core.Node {
			return kit.New(ui.Button{Icon: lucide.Upload, Variant: variant, Label: locales.AddVectors(cx), TestID: "add-vectors", OnPress: x.importing.pick, TextFunc: func() string {
				// The index's name needs the room in a narrow window.
				if cx.Env().Window().Width < kit.CompactWidth {
					return locales.Add(cx)
				}
				return locales.AddVectors(cx)
			}})
		}
	}
	return kit.Page{Title: index.Name, Back: p.back, TestID: "index-page", Body: core.Group{body, x.propertyForm(cx, adding), x.importing.dialog(cx)}, Actions: []core.Node{
		kit.Refresh(cx, func() bool { return x.info.Loading() || x.properties.Loading() || x.ids.Loading() }, x.reload),
		kit.More(menu, locales.More(cx),
			kit.InDashboard(cx, kit.DashVectorize.In(p.AccountID)),
			ui.MenuItem{Text: locales.DeleteIndex(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-index", OnSelect: x.remove}),
		// A query's own button is that tab's main one.
		core.Show{When: shows(tabQuery), Then: add(ui.ButtonSecondary), Else: add(ui.ButtonPrimary)},
	}}.Screen(cx)
}

// on is a resource's source that has something to load once tab shows, and from then on.
func (x *indexPage) on(tab string) func() (struct{}, bool) {
	shown := false
	return func() (struct{}, bool) {
		shown = shown || x.tab.Get() == tab
		return struct{}{}, shown
	}
}

// reload reads again what the page shows, the vectors as far as they were loaded.
func (x *indexPage) reload() {
	now, _ := x.loaded()
	x.wanted.Store(int64(len(now.IDs)))
	x.info.Refetch()
	x.properties.Refetch()
	x.ids.Refetch()
}

// wrote follows a write until the index has taken it in, over an earlier one, which it takes in first.
func (x *indexPage) wrote(mutation string) {
	if mutation == "" {
		return
	}
	w := &write{mutation: mutation}
	x.cx.Untrack(func() {
		if i, ok := x.info.Get(); ok && x.info.Err() == nil {
			w.last = &i.Mutation
		}
	})
	x.writing.Set(w)
}

// slowest is the longest between two looks at what the index has taken in.
const slowest = 15 * time.Second

// poll looks after wait whether the index has taken w in, and shows what became of the index once it has.
func (x *indexPage) poll(w *write, wait time.Duration) {
	x.cx.Run(func() {
		ctx := x.cx.Context()
		x.cx.AfterFunc(wait, func() {
			if x.writing.GetUntracked() != w {
				return
			}
			go func() {
				i, err := x.client.Info(ctx, x.AccountID, x.index.Name)
				x.cx.Post(func() {
					switch {
					case x.writing.GetUntracked() != w:
					// An index that is gone, or no longer this token's to read, takes nothing in that shows here: loading it again says so.
					case err == nil && w.done(i, time.Now()), missing(err), session.KindOf(err) == session.KindForbidden, session.KindOf(err) == session.KindSignedOut:
						x.writing.Set(nil)
						x.reload()
					default:
						x.poll(w, min(2*wait, slowest))
					}
				})
			}()
		})
	})
}

// overview is what the index is and holds.
func (x *indexPage) overview(cx *core.Scope, adding *core.Signal[bool]) core.Node {
	return kit.Async[Info]{Resource: x.info, Then: func(cx *core.Scope, get func() Info) core.Node {
		facts := []core.Node{
			ui.FormRow{Title: locales.Vectors(cx), TestID: "vector-count", Value: func() string { return kit.Count(cx, float64(get().Vectors)) }},
			ui.FormRow{Title: locales.LastProcessed(cx), TestID: "processed", Value: func() string {
				if at := get().Processed; !at.IsZero() {
					return kit.Time(cx, at)
				}
				return locales.Never(cx)
			}},
			core.Show{When: func() bool { return get().Mutation != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Mutation(cx), TestID: "mutation", Detail: "", DetailFunc: func() string { return get().Mutation }, DetailStyle: core.Style{FontFamily: ui.Mono, FontSize: 12},
					Control: kit.CopyButton(cx, locales.Mutation(cx), func() string { return get().Mutation })}
			}},
		}
		about := []core.Node{
			ui.FormRow{Title: locales.Dimensions(cx), Value: func() string { return kit.Count(cx, float64(x.index.Dimensions)) }},
			ui.FormRow{Title: locales.Metric(cx), Value: func() string { return metricName(cx, x.index.Metric) }},
		}
		if x.index.Preset != "" {
			about = append(about, ui.FormRow{Title: locales.Model(cx), Value: func() string { return x.index.Preset }})
		}
		if x.index.Description != "" {
			about = append(about, ui.FormRow{Title: locales.Description(cx), Detail: x.index.Description, TestID: "description"})
		}
		about = append(about, ui.FormRow{Title: locales.CreatedOn(cx), Value: func() string { return kit.Time(cx, x.index.Created) }})
		return kit.Scroll(ui.FormSection{Children: facts}, x.metadataSection(cx, adding), ui.FormSection{Children: about})
	}}
}

// typeName is a property's type, or as the API has it when newer than this package.
func typeName(cx *core.Scope, t string) string {
	switch t {
	case String:
		return locales.String(cx)
	case Number:
		return locales.Number(cx)
	case Boolean:
		return locales.Boolean(cx)
	}
	return t
}

func (x *indexPage) metadataSection(_ *core.Scope, adding *core.Signal[bool]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if x.properties.State() == core.ResourceErrored {
			return ui.FormSection{Title: locales.MetadataIndexes(cx), Children: []core.Node{kit.Trouble(cx, x.properties.Err, x.properties.Refetch)}}
		}
		list, ok := x.properties.Get()
		if !ok {
			return ui.FormSection{Title: locales.MetadataIndexes(cx), Children: []core.Node{ui.FormRow{Title: "…", TitleStyle: core.Style{Color: core.ColorTextMuted}}}}
		}
		var rows []core.Node
		for _, m := range list {
			rows = append(rows, ui.FormRow{Title: m.Property, Value: func() string { return typeName(cx, m.Type) }, TestID: "property-" + m.Property,
				Control: ui.IconButton{Icon: lucide.Trash, Label: locales.DeleteProperty(cx, m.Property), OnPress: func() { x.removeProperty(m.Property) }, TestID: "delete-property-" + m.Property}})
		}
		if len(rows) == 0 {
			rows = append(rows, ui.FormRow{Title: locales.NoMetadataIndexes(cx), TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "no-properties"})
		}
		footer := ""
		if len(list) < MaxMetadataIndexes {
			rows = append(rows, ui.FormRow{Title: locales.AddMetadataIndex(cx), Variant: ui.FormRowAccent, TestID: "add-property", OnPress: func() { adding.Set(true) }})
		} else {
			footer = locales.MetadataIndexesFull(cx)
		}
		return ui.FormSection{Title: locales.MetadataIndexes(cx), Footer: footer, Children: rows}
	})
}

// propertyForm adds a metadata index.
func (x *indexPage) propertyForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, kind := core.NewSignal(cx, ""), core.NewSignal(cx, String)
	core.Watch(cx, open.Get, func(bool) {
		name.Set("")
		kind.Set(String)
	})
	kinds := make([]ui.Option[string], len(PropertyTypes))
	for i, t := range PropertyTypes {
		kinds[i] = ui.Option[string]{Value: t, Label: typeName(cx, t), TestID: "type-" + t}
	}
	wrong := func() string {
		n := strings.TrimSpace(name.Get())
		have, _ := x.properties.Get()
		switch {
		case strings.HasPrefix(n, "$") || strings.ContainsAny(n, `"|`) || len(n) > 512:
			return locales.BadProperty(cx)
		case slices.ContainsFunc(have, func(m MetadataIndex) bool { return m.Property == n }):
			return locales.DuplicateProperty(cx)
		}
		return ""
	}
	mutation, added := "", ""
	return kit.Form{Open: open, Title: locales.AddMetadataIndex(cx), Action: locales.AddMetadataIndex(cx), TestID: "property-form",
		Reload: x.properties.Refetch,
		Valid:  func() bool { return strings.TrimSpace(name.Get()) != "" && wrong() == "" },
		Submit: func() func(ctx context.Context) error {
			m := MetadataIndex{Property: strings.TrimSpace(name.GetUntracked()), Type: kind.GetUntracked()}
			added = m.Property
			return func(ctx context.Context) (err error) {
				mutation, err = x.client.AddMetadataIndex(ctx, x.AccountID, x.index.Name, m)
				return err
			}
		},
		Done: func() {
			kit.Notify(x.page.cx, locales.AddingProperty(x.page.cx, added))
			x.wrote(mutation)
		},
		Fields: []core.Node{core.VStack(core.Style{Gap: 14},
			stack(kit.TextField(locales.Property(cx), name, ui.Input{AutoFocus: true, TestID: "property-name"}), problem(wrong, "property-problem")),
			kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: kinds, Value: kind.Get, OnChange: kind.Set, Label: locales.Type(cx), Style: full, TestID: "property-type"}},
			note(locales.MetadataIndexNote(cx)),
		)}}
}

func (x *indexPage) removeProperty(name string) {
	mutation := ""
	x.confirm.Ask(locales.DeletePropertyTitle(x.page.cx, name), locales.DeletePropertyText(x.page.cx), kit.DeleteLabel(x.page.cx),
		func(ctx context.Context) (err error) {
			mutation, err = x.client.DeleteMetadataIndex(ctx, x.AccountID, x.index.Name, name)
			return err
		},
		func() {
			kit.Notify(x.page.cx, locales.DeletingProperty(x.page.cx, name))
			if mutation == "" {
				x.properties.Refetch()
			}
			x.wrote(mutation)
		})
}

func (x *indexPage) remove() {
	name := x.index.Name
	x.confirm.AskTyped(name, locales.DeleteIndexTitle(x.page.cx), locales.DeleteIndexText(x.page.cx, name), locales.DeleteIndex(x.page.cx),
		func(ctx context.Context) error { return x.client.Delete(ctx, x.AccountID, name) },
		func() {
			kit.Notify(x.page.cx, locales.IndexDeleted(x.page.cx))
			x.writing.Set(nil)
			x.nav.Remove(func(r route) bool { return r.index.Name == name })
			x.indexes.Refetch()
		})
}
