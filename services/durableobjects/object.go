package durableobjects

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects/locales"
)

// objectPage is the state of an object's page.
type objectPage struct {
	*page
	cx      *core.Scope
	ns      Namespace
	object  Target
	stored  *bool
	tab     *core.Signal[string]
	metrics *metrics
	console *console
	confirm *kit.Confirm

	// saving writes the database to a file, as of at when that is set.
	saving *kit.Task
	at     *core.Signal[base.DateValue]
	// incomplete shows that the saved archive holds an older state than was asked for.
	incomplete *core.Signal[bool]
}

func (p *page) object(cx *core.Scope, r route) base.NavPage {
	o := &objectPage{page: p, cx: cx, ns: *r.ns, object: *r.object, stored: r.stored, tab: core.NewSignal(cx, tabOverview), metrics: newMetrics(cx, p, *r.ns, *r.object), confirm: kit.NewConfirm(cx),
		saving: kit.NewTask(cx), at: core.NewSignal(cx, base.DateValue{}), incomplete: core.NewSignal(cx, false)}
	title := o.object.Name
	if o.object.ID != "" {
		title = o.object.ID[:min(12, len(o.object.ID))] + "…"
	}
	kit.Hold(cx, o.saving.Busy)
	refresh := func(cx *core.Scope) core.Node { return kit.Refresh(cx, o.metrics.loading, o.metrics.refetch) }
	if !o.ns.SQLite {
		return kit.Page{Title: title, Back: p.back, TestID: "object-page", Body: o.overview(cx), Actions: []core.Node{refresh(cx)}}.Screen(cx)
	}
	o.console = newConsole(cx, o)
	body := core.Group{
		tabs(cx, title, o.tab, ui.Option[string]{Value: tabOverview, Label: locales.Overview(cx), TestID: "tab-overview"}, ui.Option[string]{Value: tabSQL, Label: "SQL", TestID: "tab-sql"}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if o.tab.Get() == tabSQL {
				return o.console.render(cx)
			}
			return o.overview(cx)
		}),
		o.confirm,
		kit.Info{Open: o.incomplete, Title: locales.IncompleteTitle(cx), Text: locales.IncompleteText(cx), TestID: "incomplete"},
	}
	return kit.Page{Title: title, Back: p.back, TestID: "object-page", Body: body, Actions: []core.Node{
		core.Show{When: func() bool { return o.tab.Get() == tabOverview }, Then: refresh},
	}}.Screen(cx)
}

func (o *objectPage) overview(cx *core.Scope) core.Node {
	// An ID is longer than a row's value.
	long := func(title, text string) core.Node {
		return ui.FormRow{Title: title, Control: kit.CopyButton(cx, func() string { return text }), Below: core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "object-target"}}
	}
	rows := []core.Node{}
	if o.object.ID != "" {
		rows = append(rows, long(locales.Id(cx), o.object.ID))
	} else {
		rows = append(rows, long(locales.Name(cx), o.object.Name), ui.FormRow{Title: locales.Jurisdiction(cx), Value: func() string { return jurisdiction(cx, o.object.Jurisdiction) }})
	}
	if o.stored != nil {
		rows = append(rows, ui.FormRow{Title: locales.Data(cx), Value: func() string { return storedText(cx, *o.stored) }})
	}
	rows = append(rows, ui.FormRow{Title: locales.Namespace(cx), Value: func() string { return title(o.ns) }})
	sections := []core.Node{o.metrics.section(cx), ui.FormSection{Title: locales.Details(cx), TestID: "details", Children: rows}}
	if o.ns.SQLite {
		sections = append(sections, o.export(cx))
	}
	return kit.Scroll(sections...)
}

// export saves the object's database, which it need not be woken for.
func (o *objectPage) export(cx *core.Scope) core.Node {
	return ui.FormSection{Title: locales.Database(cx), Footer: locales.ExportNote(cx), TestID: "database", Children: []core.Node{
		ui.FormRow{Title: locales.AsOf(cx), Below: core.HStack(core.Style{Padding: core.Edges{Top: 4, Bottom: 2}},
			ui.DatePicker{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(320)}, Value: o.at.Get, OnChange: o.at.Set, TimePrecision: base.TimeMinute, TimeLabel: locales.Time(cx), Label: locales.AsOf(cx), Placeholder: locales.Latest(cx), Cleanable: true, Disabled: o.saving.Busy, TestID: "export-at",
				DisabledMatcher: func(day time.Time) bool {
					day, now := localTime(day), cx.Now()
					return day.After(now) || day.Before(now.Add(-ExportKept-24*time.Hour))
				}}),
			Control: ui.Button{Text: locales.Save(cx), Variant: ui.ButtonSecondary, Busy: o.saving.Busy, OnPress: o.save, TestID: "export"}},
	}}
}

// localTime is the moment that a date picker's value names: it holds the user's clock as if it were UTC's.
func localTime(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
}

// save fetches the archive and asks where to put it. It goes on while the other tab shows.
func (o *objectPage) save() {
	at := time.Time{}
	if picked := o.at.GetUntracked().Start; !picked.IsZero() {
		at = localTime(picked)
	}
	file := core.SaveOptions{Name: fileName(o.object) + ".zip", MIME: "application/zip"}
	dir := o.cx.CacheDir()
	complete := true
	broken := errors.New(locales.ExportBroken(o.cx))
	o.saving.Run(func(ctx context.Context) error {
		fetch := func(w io.Writer) error { return o.client.Export(ctx, o.AccountID, o.ns.ID, o.object, at, w) }
		if dir == "" {
			// The web keeps no files.
			var b bytes.Buffer
			if err := fetch(&b); err != nil {
				return err
			}
			var err error
			if complete, err = Complete(bytes.NewReader(b.Bytes()), int64(b.Len())); err != nil {
				return broken
			}
			file.Data = b.Bytes()
			return nil
		}
		path, whole, err := exportTo(dir, fetch, broken)
		if err == nil && ctx.Err() != nil {
			// The page is gone, and nothing after this would take the file away.
			_ = os.Remove(path)
			return ctx.Err()
		}
		file.Path, complete = path, whole
		return err
	}, func() {
		o.cx.SaveFile(file, func(saved bool, _ string, err error) {
			if file.Path != "" {
				_ = os.Remove(file.Path)
			}
			switch {
			case err != nil:
				kit.Fail(o.cx, err)
			case saved && !complete:
				o.incomplete.Set(true)
			}
		})
	})
}

// exportTo writes an archive to a new file in dir, which it leaves nothing of when that fails, with broken for one that cannot be read.
func exportTo(dir string, fetch func(io.Writer) error, broken error) (path string, complete bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	f, err := os.CreateTemp(dir, "durable-object-*.zip")
	if err != nil {
		return "", false, err
	}
	if err = fetch(f); err == nil {
		var size int64
		if size, err = f.Seek(0, io.SeekEnd); err == nil {
			if complete, err = Complete(f, size); err != nil {
				err = broken
			}
		}
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", false, err
	}
	return f.Name(), complete, nil
}

// fileName is the object's ID, or its name as every file system takes it.
func fileName(object Target) string {
	if object.ID != "" {
		return object.ID
	}
	name := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`\/:*?"<>|`, r) {
			return '_'
		}
		return r
	}, object.Name)
	if name = strings.Trim(name, ". "); name == "" {
		return "object"
	}
	for len(name) > 100 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}
