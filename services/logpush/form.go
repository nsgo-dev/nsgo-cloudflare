package logpush

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/logpush/locales"
)

// The destinations of the form: those that take a job without proving first who owns them, and the rest, which the dashboard sets up.
const (
	toBucket   = "r2"
	toEndpoint = "https"
	toOther    = "other"
)

// form is the dialog that creates a job.
type form struct {
	*page
	shown         *core.Signal[bool]
	dataset       *core.Signal[Dataset]
	name, kind    *core.Signal[string]
	bucket, path  *core.Signal[string]
	daily         *core.Signal[bool]
	key, secret   *core.Signal[string]
	url           *core.Signal[string]
	header, value *core.Signal[string]
	fields        *kit.Tags
	// known are the fields of the dataset, all of which are sent unless some are picked.
	known *core.Resource[[]string]
}

func newForm(p *page) *form {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	f := &form{page: p, shown: core.NewSignal(p.cx, false), dataset: core.NewSignal(p.cx, Dataset("")), name: text(), kind: text(), bucket: text(), path: text(), daily: core.NewSignal(p.cx, true), key: text(), secret: text(), url: text(), header: text(), value: text(), fields: kit.NewTags(p.cx, nil, cleanFields)}
	f.known = core.NewResource(p.cx, func() (Dataset, bool) { d := f.dataset.Get(); return d, d != "" && f.shown.Get() }, func(ctx context.Context, d Dataset, _ core.ResourceInfo) ([]string, error) {
		return p.client.Fields(ctx, p.owner, d)
	})
	// What signs in to the destination is gone as soon as the dialog is.
	p.cx.Effect(func() {
		if !f.shown.Get() {
			for _, s := range []*core.Signal[string]{f.key, f.secret, f.value, f.url} {
				s.Set("")
			}
		}
	})
	return f
}

func cleanFields(tags, _ []string) []string {
	var list []string
	for _, tag := range tags {
		for _, word := range strings.FieldsFunc(input.Narrow(tag), func(r rune) bool { return r == ',' || r == '、' || r == ' ' || r == '\t' || r == '\n' }) {
			if !slices.Contains(list, word) {
				list = append(list, word)
			}
		}
	}
	return list
}

func (f *form) open() {
	f.dataset.Set(WorkersTraces)
	if f.ZoneID != "" {
		f.dataset.Set(HTTPRequests)
	}
	f.name.Set(f.ZoneName)
	f.kind.Set(toBucket)
	f.bucket.Set("")
	f.path.Set("")
	f.daily.Set(true)
	f.header.Set("")
	f.fields.Set(nil)
	f.shown.Set(true)
}

// badURL reports whether s is not an address that takes logs.
func badURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err != nil || strings.ContainsAny(strings.TrimSpace(s), " \t") || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.Fragment != ""
}

func badBucket(s string) bool {
	return len(s) < 3 || len(s) > 63 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || strings.HasPrefix(s, "-") || strings.HasSuffix(s, "-")
}

func badHeader(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`()<>@,;:\"/[]?={}`, r) })
}

// destination is where the fields say, and whether they say enough.
func (f *form) destination() (Destination, bool) {
	trim := func(s *core.Signal[string]) string { return strings.TrimSpace(s.Get()) }
	switch f.kind.Get() {
	case toBucket:
		b := Bucket{AccountID: f.AccountID, Name: trim(f.bucket), Path: trim(f.path), Daily: f.daily.Get(), AccessKey: trim(f.key), Secret: trim(f.secret)}
		return b, !badBucket(b.Name) && b.AccessKey != "" && b.Secret != ""
	case toEndpoint:
		e := Endpoint{URL: trim(f.url), Header: trim(f.header), Secret: trim(f.value)}
		return e, !badURL(e.URL) && !badHeader(e.Header) && (e.Header == "") == (e.Secret == "")
	}
	return nil, false
}

// unknown is the first of list that the dataset has not.
func (f *form) unknown(list []string) string {
	known, _ := f.known.Get()
	for _, name := range list {
		if !slices.Contains(known, name) {
			return name
		}
	}
	return ""
}

func (f *form) valid() bool {
	known, _ := f.known.Get()
	_, ok := f.destination()
	return ok && len(known) > 0 && !f.known.Loading() && f.unknown(f.fields.Get()) == ""
}

// Render implements core.Node.
func (f *form) Render(cx *core.Scope) core.Node {
	var made Job
	return kit.Form{Open: f.shown, Title: locales.Add(cx), Action: locales.Create(cx), TestID: "job-form", Reload: f.jobs.Refetch, Valid: f.valid,
		Fields: f.controls(cx),
		Unsaved: func() bool {
			return f.name.Get() != f.ZoneName || len(f.fields.Get()) > 0 || f.bucket.Get()+f.path.Get()+f.key.Get()+f.secret.Get()+f.url.Get()+f.header.Get()+f.value.Get() != ""
		},
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(cx, func() Destination { to, _ := f.destination(); return to })
			name, dataset := strings.TrimSpace(f.name.GetUntracked()), f.dataset.GetUntracked()
			fields := core.Untracked(cx, f.fields.Get)
			if len(fields) == 0 {
				fields = core.Untracked(cx, func() []string { known, _ := f.known.Get(); return known })
			}
			return func(ctx context.Context) (err error) {
				made, err = f.client.Create(ctx, f.owner, name, dataset, fields, to)
				return err
			}
		},
		Done: func() {
			f.jobs.Refetch()
			f.nav.Push(route{made})
		}}
}

func (f *form) controls(cx *core.Scope) []core.Node {
	full, caption := core.Style{Width: core.Pct(100)}, ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	var datasets []ui.Option[Dataset]
	for _, d := range f.owner.Datasets() {
		datasets = append(datasets, ui.Option[Dataset]{Value: d, Label: d.String(), TestID: "dataset-" + string(d)})
	}
	kinds := []ui.Option[string]{{Value: toBucket, Label: locales.Bucket(cx), TestID: "to-r2"}, {Value: toEndpoint, Label: "HTTPS", TestID: "to-https"}, {Value: toOther, Label: locales.Other(cx), TestID: "to-other"}}
	filled := func(s *core.Signal[string], bad func(string) bool) func() bool {
		return func() bool { v := strings.TrimSpace(s.Get()); return v != "" && bad(v) }
	}
	ruled := func(label string, s *core.Signal[string], bad func(string) bool, rule string, in ui.Input) core.Node {
		in.Invalid = filled(s, bad)
		field := kit.TextField(label, s, in)
		field.Rule = rule
		return field
	}
	hidden := func(label string, s *core.Signal[string], testID string) core.Node {
		return kit.TextField(label, s, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: testID})
	}
	return []core.Node{
		kit.Field{Label: locales.Destination(cx), Control: ui.Tabs[string]{Label: locales.Destination(cx), Variant: ui.TabsSegmented, Equal: true, Options: kinds, Value: f.kind.Get, OnChange: f.kind.Set, TestID: "job-to"}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.kind.Get() {
			case toBucket:
				return core.VStack(core.Style{Gap: 14},
					ruled(locales.BucketName(cx), f.bucket, badBucket, locales.BadBucket(cx), ui.Input{AutoFocus: true, TestID: "job-bucket"}),
					kit.TextField(locales.Path(cx), f.path, ui.Input{Placeholder: "logs/http", TestID: "job-path"}),
					ui.FormRow{Title: locales.Daily(cx), Control: ui.Switch{Label: locales.Daily(cx), Checked: f.daily.Get, OnChange: f.daily.Set, TestID: "job-daily"}},
					kit.TextField(locales.AccessKey(cx), f.key, ui.Input{AutoComplete: core.AutoCompleteOff, TestID: "job-key"}),
					hidden(locales.SecretKey(cx), f.secret, "job-secret"),
					core.Text{Content: locales.KeyNote(cx), Style: caption})
			case toEndpoint:
				return core.VStack(core.Style{Gap: 14},
					ruled(locales.Url(cx), f.url, badURL, locales.BadUrl(cx), ui.Input{AutoFocus: true, KeyboardType: core.KeyboardURL, Placeholder: "https://logs.example.com/cloudflare", TestID: "job-url"}),
					ruled(locales.Header(cx), f.header, badHeader, locales.BadHeader(cx), ui.Input{Placeholder: "Authorization", TestID: "job-header"}),
					hidden(locales.HeaderValue(cx), f.value, "job-value"))
			}
			return core.VStack(core.Style{Gap: 10, AlignItems: core.AlignStart}, core.Text{Content: locales.OtherText(cx), Style: ui.TypeBody}, kit.DashboardButton(cx, f.dashboard()))
		}),
		core.Show{When: func() bool { return f.kind.Get() != toOther }, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 14},
				kit.Field{Label: locales.Dataset(cx), Control: ui.Select[Dataset]{Options: datasets, Searchable: true, Value: f.dataset.Get, Label: locales.Dataset(cx), Style: full, TestID: "job-dataset", OnChange: func(d Dataset) {
					f.dataset.Set(d)
					f.fields.Set(nil)
				}}},
				kit.TextField(locales.Name(cx), f.name, ui.Input{TestID: "job-name"}),
				kit.Field{Label: locales.Fields(cx), Control: f.fields.Input(ui.TagInput{Label: locales.Fields(cx), Placeholder: locales.AllFields(cx), Style: full, TestID: "job-fields", RemoveLabel: func(name string) string { return locales.Remove(cx, name) }})},
				core.Show{When: func() bool { return !f.known.Loading() && f.known.Err() == nil && f.unknown(f.fields.Entered()) != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.NoField(cx, f.unknown(f.fields.Entered())) }, Style: caption.Merge(core.Style{Color: core.ColorDanger}), TestID: "no-field"}
				}},
				kit.Trouble(cx, f.known.Err, f.known.Refetch))
		}},
	}
}
