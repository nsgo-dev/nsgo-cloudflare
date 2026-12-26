package vectorize

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize/locales"
)

// read adds pages of the index's vectors to all, one at least, until it has wanted of them.
func (x *indexPage) read(ctx context.Context, all Page, wanted int) (Page, error) {
	for {
		next, err := x.client.List(ctx, x.AccountID, x.index.Name, all.Cursor)
		if err != nil {
			return Page{}, err
		}
		next.IDs = slices.Concat(all.IDs, next.IDs)
		if all = next; len(all.IDs) >= wanted || all.Cursor == "" {
			return all, nil
		}
	}
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (x *indexPage) loaded() (now Page, ok bool) {
	x.cx.Untrack(func() {
		now, ok = x.ids.Get()
		ok = ok && !x.ids.Loading()
	})
	return now, ok
}

func (x *indexPage) loadMore() {
	last, ok := x.loaded()
	if !ok {
		return
	}
	if !last.Expires.IsZero() && !time.Now().Before(last.Expires) {
		// The list goes on only for a while. After that it starts again, as long as it was and a page more.
		x.wanted.Store(int64(len(last.IDs) + 1))
		x.ids.Refetch()
		return
	}
	var next Page
	x.more.Run(func(ctx context.Context) (err error) {
		next, err = x.read(ctx, Page{Cursor: last.Cursor}, 0)
		return err
	}, func() {
		// A reload may have come first, and these belong to the list before it.
		if now, ok := x.loaded(); ok && now.Cursor == last.Cursor {
			next.IDs = slices.Concat(now.IDs, next.IDs)
			next.Total = now.Total
			x.ids.Mutate(next)
		}
	})
}

// vectors is the list of the index's vectors.
func (x *indexPage) vectors(cx *core.Scope) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	typed := func() string { return strings.TrimSpace(x.filter.Get()) }
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return len(x.selected.Get()) > 0 }, Then: x.selection, Else: func(cx *core.Scope) core.Node {
			return kit.Bar(kit.Search(cx, x.filter, locales.FilterVectors(cx)),
				// The API searches no IDs, and an index may have millions: one that is not loaded opens by its name.
				core.Show{When: func() bool { return typed() != "" }, Then: func(cx *core.Scope) core.Node {
					return ui.Button{Text: locales.Open(cx), Variant: ui.ButtonSecondary, TestID: "open-id", OnPress: func() { x.openVector(core.Untracked(cx, typed)) }}
				}})
		}},
		kit.Async[Page]{Resource: x.ids, IsEmpty: func(p Page) bool { return len(p.IDs) == 0 }, Empty: kit.Blank{Icon: lucide.Radar, Title: locales.NoVectors(cx), TestID: "no-vectors"},
			Then: func(cx *core.Scope, get func() Page) core.Node {
				shown := core.NewMemoFunc(cx, func() []string {
					return kit.Filter(get().IDs, typed(), func(m kit.Matcher, id string) bool { return m.MatchOne(id) })
				}, nil)
				return core.VStack(ui.FillRest, core.Dynamic(func(cx *core.Scope) core.Node { return x.table(cx, shown.Get, narrow.Get()) }), x.foot(cx, get, func() (int, bool) { return len(shown.Get()), typed() != "" }))
			}},
	}}
}

// table is the loaded vectors. Their checkboxes lead in a wide table, and end the row where its columns stack.
func (x *indexPage) table(cx *core.Scope, rows func() []string, narrow bool) core.Node {
	check := kit.Column[string]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() string) core.Node {
		return ui.Checkbox{LabelFunc: func() string { return locales.Select(cx, row()) }, Checked: func() bool { return x.selected.Get()[row()] },
			OnChange: func(on bool) { x.choose(on, core.Untracked(cx, row)) }}
	}}
	id := kit.Column[string]{Title: locales.Id(cx), Text: func(id string) string { return id }, Cell: func(_ *core.Scope, row func() string) core.Node {
		return core.Text{ContentFunc: row, MaxLines: 1, Style: ui.TypeLabel}
	}}
	columns := []kit.Column[string]{check, id}
	if narrow {
		columns = []kit.Column[string]{id, check}
	}
	return kit.Table[string]{TestID: "vector", Label: locales.Vectors(cx), Paged: true, Rows: rows, Key: func(id string) string { return id }, Name: func(id string) string { return id },
		Acts: func(id string) []kit.Act {
			return []kit.Act{kit.Picking(cx, x.selected.Get()[id], func(on bool) { x.choose(on, id) })}
		},
		OnOpen: x.openVector, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoIdMatch(cx), TestID: "no-id-match"}, Columns: columns}
}

// foot counts the loaded vectors: those that match, while matches says that a search is on, else those there are.
func (x *indexPage) foot(cx *core.Scope, get func() Page, matches func() (n int, searched bool)) core.Node {
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
		core.Text{TestID: "count", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1}), ContentFunc: func() string {
			if n, searched := matches(); searched {
				return locales.ShownOf(cx, kit.Count(cx, float64(n)), kit.Count(cx, float64(len(get().IDs))))
			}
			if p := get(); p.Cursor != "" {
				return locales.ShownOf(cx, kit.Count(cx, float64(len(p.IDs))), kit.Count(cx, float64(p.Total)))
			}
			return locales.Shown(cx, len(get().IDs))
		}},
		core.Show{When: func() bool { return get().Cursor != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: x.more.Busy, OnPress: x.loadMore, TestID: "load-more"}
		}},
	)
}

func (x *indexPage) choose(on bool, ids ...string) {
	next := maps.Clone(x.selected.GetUntracked())
	for _, id := range ids {
		if on {
			next[id] = true
		} else {
			delete(next, id)
		}
	}
	x.selected.Set(next)
}

// selection takes the search field's place while vectors are selected.
func (x *indexPage) selection(cx *core.Scope) core.Node {
	shown := func() []string {
		p, _ := x.ids.Get()
		return kit.Filter(p.IDs, x.filter.Get(), func(m kit.Matcher, id string) bool { return m.MatchOne(id) })
	}
	all := core.NewMemo(cx, func() bool {
		selected := x.selected.Get()
		return !slices.ContainsFunc(shown(), func(id string) bool { return !selected[id] })
	}).Get
	clear := func() { x.selected.Set(map[string]bool{}) }
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
			if !on {
				clear()
				return
			}
			x.choose(true, core.Untracked(cx, shown)...)
		}},
		core.Text{ContentFunc: func() string { return locales.Selected(cx, len(x.selected.Get())) }, Style: ui.TypeLabel, TestID: "selected"},
		core.Spacer(),
		ui.Button{Text: locales.ClearSelection(cx), Variant: ui.ButtonGhost, TestID: "clear-selection", OnPress: clear},
		ui.Button{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.ButtonDanger, TestID: "delete-vectors", OnPress: func() {
			x.removeVectors(slices.Sorted(maps.Keys(x.selected.GetUntracked())), nil)
		}},
	)
}

// removeVectors asks, naming the first few of the vectors, and runs after once they are on their way out.
func (x *indexPage) removeVectors(ids []string, after func()) {
	const named = 3
	cx := x.page.cx
	text := i18n.FormatList(cx.Env().Language(), ids[:min(len(ids), named)], i18n.Conjunction, i18n.LongWidth)
	if len(ids) > named {
		text = locales.AndMore(cx, strings.Join(ids[:named], ", "), kit.Count(cx, float64(len(ids)-named)))
	}
	x.confirm.Ask(locales.DeleteTitle(cx, len(ids)), text, kit.DeleteLabel(cx),
		func(ctx context.Context) error {
			mutation, err := x.client.DeleteVectors(ctx, x.AccountID, x.index.Name, ids...)
			// Some may be on their way out even when the rest were refused.
			cx.Post(func() { x.wrote(mutation) })
			return err
		},
		func() {
			kit.Notify(cx, locales.Deleting(cx, len(ids)))
			x.gone(ids)
			if after != nil {
				after()
			}
		})
}

// gone takes deleted vectors off the list, which Cloudflare goes on giving until it has processed the deletion.
func (x *indexPage) gone(ids []string) {
	x.choose(false, ids...)
	now, ok := x.loaded()
	if !ok {
		return
	}
	deleted := make(map[string]bool, len(ids))
	for _, id := range ids {
		deleted[id] = true
	}
	before := len(now.IDs)
	now.IDs = slices.DeleteFunc(slices.Clone(now.IDs), func(id string) bool { return deleted[id] })
	now.Total -= before - len(now.IDs)
	x.ids.Mutate(now)
}

func (x *indexPage) openVector(id string) { x.nav.Push(route{index: x.index, from: x, vector: id}) }

// short is the first few of values on one line.
func short(values []float32, most int) string {
	text := make([]string, 0, most+1)
	for _, n := range values[:min(len(values), most)] {
		text = append(text, strconv.FormatFloat(float64(n), 'g', 4, 32))
	}
	if len(values) > most {
		text = append(text, "…")
	}
	return strings.Join(text, ", ")
}

// vectorPage shows a stored vector.
func (x *indexPage) vectorPage(cx *core.Scope, id string) base.NavPage {
	load := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Vector, error) {
		return x.client.Vectors(ctx, x.AccountID, x.index.Name, id)
	})
	there := func() bool { v, _ := load.Get(); return len(v) > 0 && load.Err() == nil }
	text := func() string {
		found, _ := load.Get()
		line, _ := Encode(found...)
		return strings.TrimSpace(string(line))
	}
	menu := core.NewSignal(cx, false)
	return kit.Page{Title: id, Back: x.back, TestID: "vector-page",
		Body: kit.Async[[]Vector]{Resource: load, IsEmpty: func(l []Vector) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NotFound(cx), TestID: "not-found"},
			Then: func(cx *core.Scope, get func() []Vector) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return x.vector(cx, get()[0]) })
			}},
		Actions: []core.Node{core.Show{When: there, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				kit.More(menu, locales.More(cx),
					ui.MenuItem{Text: locales.CopyJson(cx), Icon: lucide.Braces, TestID: "copy-json", OnSelect: func() {
						cx.SetClipboard(core.Untracked(cx, text))
						kit.Notify(x.page.cx, locales.Copied(x.page.cx))
					}},
					ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-vector", OnSelect: func() {
						x.removeVectors([]string{id}, func() { x.nav.Remove(func(r route) bool { return r.index.Name == x.index.Name && r.vector == id }) })
					}}),
				ui.Button{Text: locales.FindSimilar(cx), Icon: lucide.Radar, TestID: "find-similar", OnPress: func() {
					x.tab.Set(tabQuery)
					x.back()
					x.query.similar(id)
				}},
			}
		}}}}.Screen(cx)
}

// block is a labelled box of something long, with a button that copies all of it.
func block(cx *core.Scope, label string, whole func() string, content core.Node) core.Node {
	return core.VStack(core.Style{Gap: 6},
		core.HStack(core.Style{MinHeight: core.Pt(28)}, core.Text{Content: label, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1})}, kit.CopyButton(cx, label, whole)),
		core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: 8, Overflow: core.Hidden}, Children: []core.Node{content}})
}

func (x *indexPage) vector(cx *core.Scope, v Vector) core.Node {
	namespace := func() string {
		if v.Namespace == "" {
			return locales.NoNamespace(cx)
		}
		return v.Namespace
	}
	metadata := core.Node(core.Text{Content: locales.NoMetadata(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "no-metadata"})
	if v.Metadata != nil {
		var wide bytes.Buffer
		if json.Indent(&wide, v.Metadata, "", "  ") != nil {
			wide.Write(v.Metadata)
		}
		metadata = block(cx, locales.Metadata(cx), func() string { return string(v.Metadata) },
			editor.Editor{Label: locales.Metadata(cx), DefaultValue: wide.String(), Language: "json", ReadOnly: true, NoLineNumbers: true, SoftWrap: true, ScrollBeyondLastLine: -1, MinRows: 3, MaxRows: 16, TestID: "vector-metadata"})
	}
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Id(cx), Detail: v.ID, DetailStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Control: kit.CopyButton(cx, locales.Id(cx), func() string { return v.ID }), TestID: "vector-id"},
			ui.FormRow{Title: locales.Namespace(cx), Value: namespace, TestID: "vector-namespace"},
		}},
		metadata,
		block(cx, locales.Values(cx)+" · "+kit.Count(cx, float64(len(v.Values))), func() string { text, _ := json.Marshal(v.Values); return string(text) },
			core.Text{Content: short(v.Values, 24), Style: ui.TypeCode.Merge(core.Style{Padding: core.Symmetric(8, 10)}), TestID: "vector-values"}),
	)
}
