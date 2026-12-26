package r2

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// catalogSection turns the bucket's catalog on and off, and says what an engine connects with.
func (p *settings) catalogSection(cx *core.Scope, catalog *core.Resource[Catalog]) core.Node {
	// The API takes no jurisdiction, and may have another bucket of the same name.
	if p.bucket.Jurisdiction != "" {
		return core.Group(nil)
	}
	set := func(on bool) func(ctx context.Context) error {
		return func(ctx context.Context) error { return p.client.SetCatalog(ctx, p.AccountID, p.bucket.Name, on) }
	}
	return ui.FormSection{Title: basinCatalog, TestID: "catalog", Children: []core.Node{
		rows(cx, catalog, func(cx *core.Scope, get func() Catalog) core.Node {
			on := func() bool { return get().On }
			return core.Group{
				ui.FormRow{Title: locales.IcebergCatalog(cx), Control: ui.Switch{Label: locales.IcebergCatalog(cx), Checked: on, Disabled: p.task.Busy, TestID: "catalog-switch", OnChange: func(on bool) {
					if on {
						p.task.Run(set(true), catalog.Refetch)
						return
					}
					p.confirm.Ask(locales.CatalogOffTitle(p.cx, p.bucket.Name), locales.CatalogOffText(p.cx), locales.TurnOff(p.cx), set(false), catalog.Refetch)
				}}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					c := get()
					if !c.On {
						return nil
					}
					return core.Group{
						longRow(cx, locales.CatalogUri(cx), c.URI, "catalog-uri"),
						longRow(cx, locales.Warehouse(cx), c.Warehouse, "catalog-warehouse"),
						ui.FormRow{Title: locales.Tables(cx), Variant: ui.FormRowAccent, OnPress: func() { p.nav.Push(route{Page: pageCatalog, Bucket: p.bucket}) }, TestID: "catalog-tables"},
					}
				}),
			}
		}),
	}}
}

// basinCatalog is the product's name, which no language translates.
const basinCatalog = "Basin Catalog"

// catalogEntry is a namespace, or a table, on a page of a catalog.
type catalogEntry struct {
	// namespace is the path of a namespace, nil for a table.
	namespace []string
	table     CatalogTable
}

func (e catalogEntry) name() string {
	if e.namespace != nil {
		return e.namespace[len(e.namespace)-1]
	}
	return e.table.Name
}

// catalogPage lists what is in a namespace of a bucket's catalog, or the namespaces that are in none.
func (v *view) catalogPage(cx *core.Scope, r route) base.NavPage {
	var path []string
	title := locales.Tables(cx)
	if r.Namespace != "" {
		path = strings.Split(r.Namespace, namespaceSeparator)
		title = path[len(path)-1]
	}
	entries := kit.NewResource(cx, v.Session, v.AccountID+"/"+r.Bucket.Name+"/"+r.Namespace, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]catalogEntry, error) {
		namespaces, err := v.client.Namespaces(ctx, v.AccountID, r.Bucket.Name, path)
		if err != nil {
			return nil, err
		}
		var list []catalogEntry
		for _, n := range namespaces {
			if len(n) > 0 {
				list = append(list, catalogEntry{namespace: n})
			}
		}
		// A table is always in a namespace.
		if path == nil {
			return list, nil
		}
		tables, err := v.client.Tables(ctx, v.AccountID, r.Bucket.Name, path)
		for _, t := range tables {
			list = append(list, catalogEntry{table: t})
		}
		return list, err
	})
	query := core.NewSignal(cx, "")
	shown, about := core.NewSignal(cx, false), core.NewSignalFunc(cx, CatalogTable{}, nil)
	open := func(e catalogEntry) {
		if e.namespace != nil {
			v.nav.Push(route{Page: pageCatalog, Bucket: r.Bucket, Namespace: joinNamespace(e.namespace)})
			return
		}
		about.Set(e.table)
		shown.Set(true)
	}
	kind := func(e catalogEntry) string {
		if e.namespace != nil {
			return locales.Namespace(cx)
		}
		return locales.Table(cx)
	}
	list := kit.Async[[]catalogEntry]{Resource: entries, IsEmpty: func(l []catalogEntry) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Table2, Title: locales.NoTables(cx), TestID: "no-tables"},
		Then: func(cx *core.Scope, get func() []catalogEntry) core.Node {
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, query, locales.SearchTables(cx))),
				kit.Table[catalogEntry]{TestID: "entry", Label: title, OnOpen: open,
					Rows: func() []catalogEntry {
						q := query.Get()
						return slices.DeleteFunc(slices.Clone(get()), func(e catalogEntry) bool { return !kit.Matches(q, e.name()) })
					},
					// A namespace and a table can have the same name.
					Key: func(e catalogEntry) string {
						if e.namespace != nil {
							return e.name() + Delimiter
						}
						return e.name()
					},
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoTableMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[catalogEntry]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(catalogEntry.name), Text: catalogEntry.name},
						{Title: locales.Kind(cx), Flex: 1, Text: kind},
						{Title: locales.Modified(cx), Width: 110, Trailing: true, Compare: kit.ByTime(func(e catalogEntry) time.Time { return e.table.changed() }), Text: func(e catalogEntry) string { return kit.Ago(cx, e.table.changed()) }},
					}})
		}}
	return kit.Page{Title: title, Back: v.back, TestID: "catalog-page", Body: core.Group{list, tableInfo(cx, shown, about)},
		Actions: []core.Node{kit.Refresh(cx, entries.Loading, entries.Refetch), kit.DashboardMenu(cx, kit.DashBucketSettings.In(v.AccountID, cmp.Or(r.Bucket.Jurisdiction, "default"), r.Bucket.Name))}}.Screen(cx)
}

// tableInfo shows where a table is.
func tableInfo(cx *core.Scope, open *core.Signal[bool], about *core.Signal[CatalogTable]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		t := about.Get()
		rows := []core.Node{ui.FormRow{Title: locales.Namespace(cx), Value: func() string { return strings.Join(t.Namespace, ".") }, TestID: "table-namespace"}}
		for _, at := range []struct{ title, value, id string }{{locales.Location(cx), t.Location, "table-location"}, {locales.MetadataFile(cx), t.Metadata, "table-metadata"}} {
			if at.value != "" {
				rows = append(rows, longRow(cx, at.title, at.value, at.id))
			}
		}
		for _, at := range []struct {
			title, value string
		}{{locales.Created(cx), kit.Time(cx, t.Created)}, {locales.Modified(cx), kit.Time(cx, t.Updated)}} {
			if at.value != "" {
				rows = append(rows, ui.FormRow{Title: at.title, Value: func() string { return at.value }})
			}
		}
		return kit.Info{Open: open, Title: t.Name, TestID: "table-info", Children: []core.Node{ui.FormSection{Children: rows}}}
	})
}
