package pipelines

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pipelines/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

var full = core.Style{Width: core.Pct(100)}

// nameField is the field of a new thing's name.
func nameField(cx *core.Scope, name *core.Signal[string], testID string) core.Node {
	f := kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: testID, Invalid: func() bool {
		n := strings.TrimSpace(name.Get())
		return n != "" && !ValidName(n)
	}})
	f.Rule = locales.NameRule(cx)
	return f
}

// code edits text in a form.
func code(value *core.Signal[string], label, language, placeholder, testID string) core.Node {
	return core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorFieldBorder, Background: ui.ColorField, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 6), Overflow: core.Hidden, FocusWithin: &core.Style{BorderColor: core.ColorAccent}}, Children: []core.Node{
		editor.Editor{Value: value.Get, OnChange: value.Set, Language: language, Label: label, Placeholder: placeholder, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 4, MaxRows: 12, ScrollBeyondLastLine: -1, TestID: testID},
	}}
}

func note(text string) core.Node {
	return core.Text{Content: text, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
}

// toggle is a switch with its words before it.
func toggle(on *core.Signal[bool], text, testID string) core.Node {
	return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1)})}, ui.Switch{Label: text, Checked: on.Get, OnChange: on.Set, TestID: testID})
}

// pipelineForm makes a pipeline. Choosing a stream and a sink writes the SQL that moves everything from one to the other, until the user writes their own.
func (p *page) pipelineForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	name, from, into, sql := text(), text(), text(), text()
	written := ""
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			for _, s := range []*core.Signal[string]{name, from, into, sql} {
				s.Set("")
			}
			written = ""
		}
	})
	choose := func(which *core.Signal[string]) func(string) {
		return func(to string) {
			which.Set(to)
			source, target := from.GetUntracked(), into.GetUntracked()
			if source == "" || target == "" || sql.GetUntracked() != written {
				return
			}
			written = "INSERT INTO " + target + "\nSELECT * FROM " + source
			sql.Set(written)
		}
	}
	names := func(label, placeholder, none string, options func() []ui.Option[string], which *core.Signal[string], loaded func() bool, testID string) core.Node {
		return kit.Field{Label: label, Control: ui.Select[string]{Label: label, OptionsFunc: options, Value: which.Get, OnChange: choose(which), Style: full, TestID: testID, Disabled: func() bool { return len(options()) == 0 }, PlaceholderFunc: func() string {
			if len(options()) == 0 && loaded() {
				return none
			}
			return placeholder
		}}}
	}
	option := func(prefix, name string) ui.Option[string] {
		return ui.Option[string]{Value: name, Label: name, TestID: prefix + name}
	}
	streams := func() (list []ui.Option[string]) {
		all, _ := p.streams.Get()
		for _, s := range all {
			list = append(list, option("from-", s.Name))
		}
		return list
	}
	sinks := func() (list []ui.Option[string]) {
		all, _ := p.sinks.Get()
		for _, s := range all {
			list = append(list, option("into-", s.Name))
		}
		return list
	}
	var made Pipeline
	return kit.Form{Open: open, Title: locales.AddPipeline(cx), Action: locales.Create(cx), TestID: "pipeline-form", Reload: p.pipelines.Refetch,
		Valid:   func() bool { return ValidName(strings.TrimSpace(name.Get())) && strings.TrimSpace(sql.Get()) != "" },
		Unsaved: func() bool { return sql.Get() != written },
		Submit: func() func(ctx context.Context) error {
			name, sql := strings.TrimSpace(name.GetUntracked()), strings.TrimSpace(sql.GetUntracked())
			return func(ctx context.Context) (err error) {
				made, err = p.client.CreatePipeline(ctx, p.AccountID, name, sql)
				return err
			}
		},
		Done: func() {
			p.pipelines.Refetch()
			p.push(route{pipeline: &made})
		},
		Fields: []core.Node{
			nameField(cx, name, "pipeline-name"),
			names(locales.FromStream(cx), locales.ChooseStream(cx), locales.NoStreams(cx), streams, from, func() bool { _, ok := p.streams.Get(); return ok }, "pipeline-from"),
			names(locales.IntoSink(cx), locales.ChooseSink(cx), locales.NoSinks(cx), sinks, into, func() bool { _, ok := p.sinks.Get(); return ok }, "pipeline-into"),
			kit.Field{Label: "SQL", Control: core.VStack(core.Style{Gap: 6}, code(sql, "SQL", "sql", "INSERT INTO … SELECT * FROM …", "pipeline-sql"), note(locales.SqlNote(cx)))},
		}}
}

// fieldsExample is what a stream's fields look like.
const fieldsExample = `{
  "fields": [
    {"name": "user_id", "type": "string", "required": true},
    {"name": "amount", "type": "float64"}
  ]
}`

// streamForm makes a stream.
func (p *page) streamForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, fields := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	overHTTP, authenticated, worker, structured := core.NewSignal(cx, true), core.NewSignal(cx, true), core.NewSignal(cx, true), core.NewSignal(cx, false)
	origins := kit.NewTags(cx, nil, func(tags, _ []string) []string {
		var list []string
		for _, t := range tags {
			if t = strings.TrimSuffix(strings.TrimSpace(t), "/"); t != "" && !slices.Contains(list, t) {
				list = append(list, t)
			}
		}
		return list
	})
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			name.Set("")
			fields.Set(fieldsExample)
			overHTTP.Set(true)
			authenticated.Set(true)
			worker.Set(true)
			structured.Set(false)
			origins.Set(nil)
		}
	})
	unread := func() bool { _, err := ParseFields(fields.Get()); return err != nil }
	var made Stream
	return kit.Form{Open: open, Title: locales.AddStream(cx), Action: locales.Create(cx), TestID: "stream-form", Reload: p.streams.Refetch,
		Valid: func() bool {
			return ValidName(strings.TrimSpace(name.Get())) && (!structured.Get() || !unread())
		},
		Unsaved: func() bool { return structured.Get() && fields.Get() != fieldsExample },
		Submit: func() func(ctx context.Context) error {
			s := Stream{Name: strings.TrimSpace(name.GetUntracked()), HTTP: overHTTP.GetUntracked(), Worker: worker.GetUntracked()}
			if s.HTTP {
				s.Authenticated, s.Origins = authenticated.GetUntracked(), core.Untracked(cx, origins.Get)
			}
			if structured.GetUntracked() {
				s.Fields, _ = ParseFields(fields.GetUntracked())
			}
			return func(ctx context.Context) (err error) {
				made, err = p.client.CreateStream(ctx, p.AccountID, s)
				return err
			}
		},
		Done: func() {
			p.streams.Refetch()
			p.push(route{stream: &made})
		},
		Fields: []core.Node{
			nameField(cx, name, "stream-name"),
			toggle(worker, locales.WorkerBinding(cx), "stream-worker"),
			toggle(overHTTP, "HTTP", "stream-http"),
			core.Show{When: overHTTP.Get, Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 12},
					toggle(authenticated, locales.TokenNeeded(cx), "stream-authenticated"),
					kit.Field{Label: locales.Origins(cx), Control: origins.Input(ui.TagInput{Placeholder: "https://example.com", Label: locales.Origins(cx), TestID: "stream-origins", Style: full, RemoveLabel: func(o string) string { return locales.Remove(cx, o) }})})
			}},
			kit.Field{Label: locales.Events(cx), Control: ui.Tabs[bool]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Events(cx), Value: structured.Get, OnChange: structured.Set, TestID: "stream-events",
				Options: []ui.Option[bool]{{Label: locales.AnyJson(cx), TestID: "events-any"}, {Value: true, Label: locales.FixedFields(cx), TestID: "events-fixed"}}}},
			core.Show{When: structured.Get, Then: func(cx *core.Scope) core.Node {
				return kit.Field{Label: locales.Fields(cx), Control: code(fields, locales.Fields(cx), "json", "", "stream-fields"), Invalid: unread, Rule: locales.FieldsRule(cx)}
			}},
			note(locales.StreamFixed(cx)),
		}}
}

// sinkForm makes a sink. The keys it writes with stay in its fields, which closing empties.
func (p *page) sinkForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	name, kind, bucket, folder, format := text(), core.NewSignal(cx, Catalog), text(), text(), core.NewSignal(cx, Parquet)
	namespace, table, token, keyID, secret := text(), text(), text(), text(), text()
	core.Watch(cx, open.Get, func(o bool) {
		for _, s := range []*core.Signal[string]{name, bucket, folder, namespace, table, token, keyID, secret} {
			s.Set("")
		}
		if o {
			kind.Set(Catalog)
			format.Set(Parquet)
		}
	})
	buckets := core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, open.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]r2.Bucket, error) {
		return r2.NewClient(p.Session).Buckets(ctx, p.AccountID)
	})
	filled := func(list ...*core.Signal[string]) bool {
		return !slices.ContainsFunc(list, func(s *core.Signal[string]) bool { return strings.TrimSpace(s.Get()) == "" })
	}
	secrets := func(label string, value *core.Signal[string], testID string) core.Node {
		return kit.TextField(label, value, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: testID})
	}
	var made Sink
	return kit.Form{Open: open, Title: locales.AddSink(cx), Action: locales.Create(cx), TestID: "sink-form", Reload: p.sinks.Refetch,
		Valid: func() bool {
			if !ValidName(strings.TrimSpace(name.Get())) || !filled(bucket) {
				return false
			}
			if kind.Get() == Catalog {
				return filled(namespace, table, token)
			}
			return filled(keyID, secret)
		},
		Unsaved: func() bool { return token.Get()+secret.Get() != "" },
		Submit: func() func(ctx context.Context) error {
			get := func(s *core.Signal[string]) string { return strings.TrimSpace(s.GetUntracked()) }
			s, access := Sink{Name: get(name), Kind: get(kind)}, Access{}
			s.Bucket = get(bucket)
			// Typed by hand it is a name alone.
			if jurisdiction, name, chosen := strings.Cut(s.Bucket, "/"); chosen {
				s.Jurisdiction, s.Bucket = jurisdiction, name
			}
			if s.Kind == Catalog {
				s.Namespace, s.Table, access.Token = get(namespace), get(table), get(token)
			} else {
				s.Path, s.Format = strings.Trim(get(folder), "/"), get(format)
				access.KeyID, access.Secret = get(keyID), get(secret)
			}
			return func(ctx context.Context) (err error) {
				made, err = p.client.CreateSink(ctx, p.AccountID, s, access)
				return err
			}
		},
		Done: func() {
			p.sinks.Refetch()
			p.push(route{sink: &made})
		},
		Fields: []core.Node{
			nameField(cx, name, "sink-name"),
			kit.Field{Label: locales.WritesTo(cx), Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.WritesTo(cx), Value: kind.Get, TestID: "sink-kind", OnChange: func(to string) {
				kind.Set(to)
				// The buckets to choose from are others.
				bucket.Set("")
			}, Options: []ui.Option[string]{{Value: Catalog, Label: locales.IcebergTable(cx), TestID: "kind-catalog"}, {Value: Files, Label: locales.FilesInBucket(cx), TestID: "kind-files"}}}},
			core.Dynamic(func(cx *core.Scope) core.Node { return bucketField(cx, bucket, kind.Get() == Catalog, buckets) }),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if kind.Get() == Catalog {
					return core.VStack(core.Style{Gap: 12},
						kit.TextField(locales.Namespace(cx), namespace, ui.Input{Placeholder: "sales", TestID: "sink-namespace"}),
						kit.TextField(locales.Table(cx), table, ui.Input{Placeholder: "orders", TestID: "sink-table"}),
						secrets(locales.ApiToken(cx), token, "sink-token"),
						note(locales.TokenNote(cx)))
				}
				return core.VStack(core.Style{Gap: 12},
					kit.TextField(locales.Folder(cx), folder, ui.Input{Placeholder: "events", TestID: "sink-folder"}),
					kit.Field{Label: locales.Format(cx), Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Format(cx), Value: format.Get, OnChange: format.Set, TestID: "sink-format",
						Options: []ui.Option[string]{{Value: Parquet, Label: "Parquet", TestID: "format-parquet"}, {Value: JSON, Label: "JSON", TestID: "format-json"}}}},
					kit.TextField(locales.AccessKeyId(cx), keyID, ui.Input{TestID: "sink-key-id"}),
					secrets(locales.SecretAccessKey(cx), secret, "sink-secret"),
					note(locales.KeyNote(cx)))
			}),
		}}
}

// bucketField picks one of the account's buckets, as its jurisdiction, a slash and its name, or takes the name of one where the list does not come, as for a token that may not read it.
func bucketField(cx *core.Scope, bucket *core.Signal[string], catalog bool, choices *core.Resource[[]r2.Bucket]) core.Node {
	return core.Show{When: func() bool { return choices.Err() != nil && !choices.Loading() },
		Then: func(cx *core.Scope) core.Node {
			return kit.TextField(locales.Bucket(cx), bucket, ui.Input{TestID: "sink-bucket"})
		},
		Else: func(cx *core.Scope) core.Node {
			options := func() []ui.Option[string] {
				var list []ui.Option[string]
				all, _ := choices.Get()
				for _, b := range all {
					// A catalog's table cannot be in a bucket held to a jurisdiction.
					if b.Jurisdiction != "" && catalog {
						continue
					}
					label := b.Name
					if b.Jurisdiction != "" {
						label += " · " + strings.ToUpper(b.Jurisdiction)
					}
					list = append(list, ui.Option[string]{Value: b.Jurisdiction + "/" + b.Name, Label: label, TestID: "bucket-" + b.Name})
				}
				return list
			}
			return kit.Field{Label: locales.Bucket(cx), Control: ui.Select[string]{Label: locales.Bucket(cx), OptionsFunc: options, Value: bucket.Get, OnChange: bucket.Set, Searchable: true, Style: full, TestID: "sink-bucket", Disabled: func() bool { return len(options()) == 0 }, PlaceholderFunc: func() string {
				if _, ok := choices.Get(); ok && len(options()) == 0 {
					return locales.NoBuckets(cx)
				}
				return locales.ChooseBucket(cx)
			}}}
		}}
}
