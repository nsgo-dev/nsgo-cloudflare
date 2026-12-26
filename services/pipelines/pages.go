package pipelines

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pipelines/locales"
)

// thing is what the pages of a pipeline, a stream and a sink have for their own.
type thing[T any] struct {
	id, name, testID string
	place            kit.Place
	read             func(ctx context.Context, accountID, id string) (T, error)
	// sections show it, and again loads it anew.
	sections func(cx *core.Scope, now T, again func()) []core.Node
	// partial says that known has little more than the name, so that the page waits for the rest.
	partial bool
	// remove asks through the page's confirmation, and calls gone once it is deleted.
	remove func(confirm *kit.Confirm, gone func())
}

// thingPage shows known at once, which the list had, and then what Cloudflare says of it.
func thingPage[T any](p *page, cx *core.Scope, key int, known T, t thing[T]) base.NavPage {
	load := func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) {
		return t.read(ctx, p.AccountID, t.id)
	}
	var about *core.Resource[T]
	if t.partial {
		about = kit.NewResource(cx, p.Session, p.AccountID+"/"+t.id, nil, load)
	} else {
		about = core.NewResourceWithValue(cx, known, nil, load)
	}
	open, confirm := core.NewSignal(cx, false), kit.NewConfirm(cx)
	body := kit.Async[T]{Resource: about, Then: func(cx *core.Scope, get func() T) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node { return kit.Scroll(t.sections(cx, get(), about.Refetch)...) })
	}}
	return kit.Page{Title: t.name, Back: func() { p.drop(key) }, TestID: t.testID, Body: core.Group{body, confirm}, Actions: []core.Node{
		kit.Refresh(cx, about.Loading, about.Refetch),
		kit.More(open, locales.More(cx, t.name), kit.InDashboard(cx, t.place.In(p.AccountID)),
			ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
				t.remove(confirm, func() {
					kit.Notify(p.cx, locales.Deleted(p.cx, t.name))
					p.drop(key)
				})
			}}),
	}}.Screen(cx)
}

func row(title, value, testID string) core.Node {
	return ui.FormRow{Title: title, Value: func() string { return value }, TestID: testID}
}

// long is something to read and copy that has no room beside its title.
func long(cx *core.Scope, title, value, testID string) core.Node {
	return ui.FormRow{Title: title, Detail: value, DetailStyle: core.Style{FontFamily: ui.Mono}, TestID: testID, Control: kit.CopyButton(cx, title, func() string { return value })}
}

func (p *page) pipelinePage(cx *core.Scope, key int, known Pipeline) base.NavPage {
	task := kit.NewTask(cx)
	return thingPage(p, cx, key, known, thing[Pipeline]{id: known.ID, name: known.Name, testID: "pipeline-page", place: kit.DashPipelines, read: p.client.Pipeline,
		sections: func(cx *core.Scope, now Pipeline, again func()) []core.Node {
			state := []core.Node{ui.FormRow{Title: locales.Status(cx), Detail: now.Failure, Control: statusBadge(cx, func() string { return now.Status }), TestID: "status"}}
			if now.Outdated || now.Status == Failed {
				why := ""
				if now.Outdated {
					why = locales.Outdated(cx)
				}
				update := ui.FormRow{Title: locales.UpdatePipeline(cx), Detail: why, Control: ui.Button{Text: locales.Update(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Busy: task.Busy, TestID: "update", OnPress: func() {
					task.Run(func(ctx context.Context) error { return p.client.UpdateTables(ctx, p.AccountID, now.ID) }, func() {
						kit.Notify(p.cx, locales.Updated(p.cx, now.Name))
						p.pipelines.Refetch()
						again()
					})
				}}}
				if kit.ReadOnlyKey.Use(cx) {
					update = ui.FormRow{Title: why}
				}
				if update.Title != "" {
					state = append(state, update)
				}
			}
			var tables []core.Node
			for _, t := range now.Tables {
				kind := locales.Stream(cx)
				if t.Sink {
					kind = locales.Sink(cx)
				}
				tables = append(tables, kit.Row(ui.FormRow{Title: t.Name, Value: func() string { return kind }, OnPress: func() { p.openTable(t) }, TestID: "table-" + t.Name}))
			}
			list := []core.Node{ui.FormSection{Children: state}, sqlBox(cx, now.SQL)}
			if len(tables) > 0 {
				list = append(list, ui.FormSection{Title: locales.Tables(cx), Children: tables})
			}
			return append(list, ui.FormSection{Children: []core.Node{long(cx, "ID", now.ID, "id"), row(locales.Created(cx), kit.Time(cx, now.Created), "created"), row(locales.Modified(cx), kit.Time(cx, now.Modified), "modified")}})
		},
		remove: func(confirm *kit.Confirm, gone func()) {
			confirm.Ask(locales.DeleteTitle(p.cx, known.Name), locales.DeletePipelineText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeletePipeline(ctx, p.AccountID, known.ID) }, func() {
				p.pipelines.Refetch()
				gone()
			})
		}})
}

// openTable opens the page of a stream or a sink that a pipeline names, which loads the rest of it.
func (p *page) openTable(t Table) {
	if t.Sink {
		p.push(route{sink: &Sink{ID: t.ID, Name: t.Name}})
		return
	}
	p.push(route{stream: &Stream{ID: t.ID, Name: t.Name}})
}

// sqlBox shows SQL to read and copy.
func sqlBox(cx *core.Scope, sql string) core.Node {
	return core.View{TestID: "sql", Style: core.Style{Gap: 6}, Children: []core.Node{
		core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 12}}, core.Text{Content: "SQL", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(), kit.CopyButton(cx, "SQL", func() string { return sql })),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{DefaultValue: sql, Language: "sql", ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 1, MaxRows: 24, ScrollBeyondLastLine: -1, Label: "SQL", TestID: "sql-text"},
		}},
	}}
}

func (p *page) streamPage(cx *core.Scope, key int, known Stream) base.NavPage {
	return thingPage(p, cx, key, known, thing[Stream]{id: known.ID, name: known.Name, testID: "stream-page", place: kit.DashPipelines, read: p.client.Stream, partial: known.Created.IsZero(),
		sections: func(cx *core.Scope, now Stream, _ func()) []core.Node {
			in := []core.Node{row("HTTP", kit.OnOff(cx, now.HTTP), "http")}
			if now.HTTP {
				if now.Endpoint != "" {
					in = append(in, long(cx, locales.Endpoint(cx), now.Endpoint, "endpoint"))
				}
				in = append(in, row(locales.TokenNeeded(cx), kit.OnOff(cx, now.Authenticated), "authenticated"))
				if len(now.Origins) > 0 {
					in = append(in, ui.FormRow{Title: locales.Origins(cx), Detail: strings.Join(now.Origins, ", "), TestID: "origins"})
				}
			}
			in = append(in, row(locales.WorkerBinding(cx), kit.OnOff(cx, now.Worker), "worker"))
			var fields []core.Node
			for _, f := range now.Fields {
				must := ""
				if f.Required {
					must = locales.Required(cx)
				}
				fields = append(fields, ui.FormRow{Title: f.Name, TitleStyle: core.Style{FontFamily: ui.Mono}, Detail: f.TypeText(), Value: func() string { return must }, TestID: "field-" + f.Name})
			}
			if len(fields) == 0 {
				fields = append(fields, ui.FormRow{Title: locales.AnyJson(cx), Detail: locales.AnyJsonNote(cx), TestID: "unstructured"})
			}
			return []core.Node{ui.FormSection{Title: locales.From(cx), Children: in}, ui.FormSection{Title: locales.Fields(cx), Children: fields},
				ui.FormSection{Children: []core.Node{long(cx, "ID", now.ID, "id"), row(locales.Created(cx), kit.Time(cx, now.Created), "created"), row(locales.Modified(cx), kit.Time(cx, now.Modified), "modified")}}}
		},
		remove: func(confirm *kit.Confirm, gone func()) {
			confirm.AskTyped(known.Name, locales.DeleteTitle(p.cx, known.Name), locales.DeleteStreamText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteStream(ctx, p.AccountID, known.ID) }, func() {
				p.streams.Refetch()
				p.pipelines.Refetch()
				gone()
			})
		}})
}

func (p *page) sinkPage(cx *core.Scope, key int, known Sink) base.NavPage {
	return thingPage(p, cx, key, known, thing[Sink]{id: known.ID, name: known.Name, testID: "sink-page", place: kit.DashSinks, read: p.client.Sink, partial: known.Created.IsZero(),
		sections: func(cx *core.Scope, now Sink, _ func()) []core.Node {
			var to []core.Node
			add := func(title, value, testID string) {
				if value != "" {
					to = append(to, row(title, value, testID))
				}
			}
			add(locales.Bucket(cx), now.Bucket, "bucket")
			add(locales.Jurisdiction(cx), strings.ToUpper(now.Jurisdiction), "jurisdiction")
			if now.Kind == Catalog {
				add(locales.Namespace(cx), now.Namespace, "namespace")
				add(locales.Table(cx), now.Table, "table")
			} else {
				add(locales.Folder(cx), now.Path, "path")
			}
			if now.Partition != "" {
				to = append(to, ui.FormRow{Title: locales.Partition(cx), Detail: now.Partition, DetailStyle: core.Style{FontFamily: ui.Mono}, TestID: "partition"})
			}
			add(locales.Format(cx), now.formatName(), "format")
			add(locales.Compression(cx), now.Compression, "compression")
			if now.Interval > 0 {
				add(locales.Interval(cx), kit.Length(cx, now.Interval), "interval")
			}
			if now.Size > 0 {
				add(locales.FileSize(cx), kit.Bytes(cx, float64(now.Size)), "size")
			}
			return []core.Node{ui.FormSection{Title: locales.Destination(cx), Children: to},
				ui.FormSection{Children: []core.Node{long(cx, "ID", now.ID, "id"), row(locales.Created(cx), kit.Time(cx, now.Created), "created"), row(locales.Modified(cx), kit.Time(cx, now.Modified), "modified")}}}
		},
		remove: func(confirm *kit.Confirm, gone func()) {
			confirm.Ask(locales.DeleteTitle(p.cx, known.Name), locales.DeleteSinkText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteSink(ctx, p.AccountID, known.ID) }, func() {
				p.sinks.Refetch()
				gone()
			})
		}})
}
