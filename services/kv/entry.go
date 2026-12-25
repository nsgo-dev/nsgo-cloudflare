package kv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The choices of when a key expires, beside a number of seconds from the write.
const (
	expiryKeep  = "keep"
	expiryNever = "never"
	expiryDate  = "date"
)

// ttls are the lengths offered.
var ttls = []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour}

// entryPage is the state of the page of a key, which exists once saved has its name.
type entryPage struct {
	*keysPage
	cx *core.Scope
	// saved is the key as Cloudflare has it, and value what text started as: saved's, or a file's when replaced.
	saved    *core.Signal[Entry]
	value    *core.Signal[value]
	replaced *core.Signal[bool]
	// shown counts the values put in the editor from outside, each of which it starts again with.
	shown                *core.Signal[int]
	name, text, metadata *core.Signal[string]
	expiry               *core.Signal[string]
	date                 *core.Signal[base.DateValue]
	task                 *kit.Task
	dirty                func() bool
	// known are the states of the key that this page has read or written.
	known []state
	// confirm is the page's own, so that what it asks goes with it.
	confirm *kit.Confirm
}

// state is what a key was at some time.
type state struct {
	Entry
	// absent is no key at all. about is an Expires reckoned here from a TTL, which Cloudflare's clock puts a little elsewhere.
	absent, about bool
}

// is reports whether both are the same state.
func (s state) is(o state) bool {
	if s.absent || o.absent {
		return s.absent == o.absent
	}
	return bytes.Equal(s.Value, o.Value) && sameJSON(s.Metadata, o.Metadata) && s.Expires.IsZero() == o.Expires.IsZero() && (s.about || o.about || s.Expires.Equal(o.Expires))
}

// sameJSON reports whether a and b hold the same, however they are written. None is the same as none.
func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	x, okA := exactJSON(a)
	y, okB := exactJSON(b)
	return okA && okB && reflect.DeepEqual(x, y)
}

// exactJSON is what raw holds, whole numbers with every digit, which float64 has only up to 2^53.
func exactJSON(raw json.RawMessage) (any, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	var exact func(v any) any
	exact = func(v any) any {
		switch v := v.(type) {
		case json.Number:
			if n, err := v.Int64(); err == nil {
				return wholeOrFloat(n)
			}
			f, _ := v.Float64()
			return f
		case []any:
			for i := range v {
				v[i] = exact(v[i])
			}
		case map[string]any:
			for k := range v {
				v[k] = exact(v[k])
			}
		}
		return v
	}
	return exact(v), true
}

// wholeOrFloat is n as a float64 where that is exact, as numbers written with a point are, so that 1 and 1.0 are the same.
func wholeOrFloat(n int64) any {
	if n > 1<<53 || n < -1<<53 {
		return n
	}
	return float64(n)
}

func (k *keysPage) entry(cx *core.Scope, name string) base.NavPage {
	e := &entryPage{keysPage: k, cx: cx, name: core.NewSignal(cx, name), text: core.NewSignal(cx, ""), metadata: core.NewSignal(cx, ""), expiry: core.NewSignal(cx, expiryNever),
		date: core.NewSignal(cx, base.DateValue{}), replaced: core.NewSignal(cx, false), shown: core.NewSignal(cx, 0), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		saved: core.NewSignalFunc(cx, Entry{}, nil), value: core.NewSignalFunc(cx, value{}, nil)}
	e.dirty = core.NewMemo(cx, func() bool {
		saved := e.saved.Get()
		if saved.Name == "" && e.name.Get() != name {
			return true
		}
		return e.replaced.Get() || e.text.Get() != e.value.Get().text || e.metadata.Get() != string(saved.Metadata) || e.expiry.Get() != unchanged(saved)
	}).Get

	var body core.Node
	if name == "" {
		body = e.body(cx)
	} else {
		load := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Entry, error) {
			return k.client.Get(ctx, k.AccountID, k.ns.ID, name)
		})
		body = kit.Async[Entry]{Resource: load, Then: func(cx *core.Scope, get func() Entry) core.Node {
			cx.Untrack(func() {
				saved := get()
				e.show(valueOf(saved.Value))
				e.keep(saved)
				e.known = []state{{Entry: saved}}
			})
			return e.body(cx)
		}}
	}
	exists := func() bool { return e.saved.Get().Name != "" }
	menu := core.NewSignal(cx, false)
	return kit.Page{Back: e.leave, Unsaved: e.dirty, TestID: "entry", Body: core.Group{body, e.confirm},
		TitleFunc: func() string {
			if exists() {
				return e.saved.Get().Name
			}
			if name != "" {
				return name
			}
			return locales.AddKey(cx)
		},
		Actions: []core.Node{
			kit.More(menu, locales.More(cx),
				core.Show{When: exists, Then: func(cx *core.Scope) core.Node {
					return ui.MenuItem{Text: locales.Download(cx), Icon: lucide.Download, TestID: "download", OnSelect: e.download}
				}},
				ui.MenuItem{Icon: lucide.Upload, TestID: "upload", OnSelect: e.upload, Disabled: func() bool { return name != "" && !exists() }, TextFunc: func() string {
					if exists() {
						return locales.ReplaceFile(cx)
					}
					return locales.OpenFile(cx)
				}},
				core.Show{When: exists, Then: func(cx *core.Scope) core.Node {
					return ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-key", OnSelect: e.remove}
				}},
			),
			ui.Button{Text: kit.SaveLabel(cx), Busy: e.task.Busy, Disabled: func() bool { return !e.valid() }, OnPress: e.save, TestID: "save"},
		}}.Screen(cx)
}

// unchanged is the expiry's choice that leaves saved's.
func unchanged(saved Entry) string {
	if saved.Expires.IsZero() {
		return expiryNever
	}
	return expiryKeep
}

// show starts the editor again with v.
func (e *entryPage) show(v value) {
	e.cx.Batch(func() {
		e.value.Set(v)
		e.text.Set(v.text)
		e.shown.Set(e.shown.GetUntracked() + 1)
	})
}

// keep takes saved as what Cloudflare has, which the fields around the value then show.
func (e *entryPage) keep(saved Entry) {
	e.cx.Batch(func() {
		e.saved.Set(saved)
		e.replaced.Set(false)
		e.metadata.Set(string(saved.Metadata))
		e.expiry.Set(unchanged(saved))
	})
}

// leave goes back, asking first when that loses changes.
func (e *entryPage) leave() {
	out := func() {
		unsure := e.task.Unsure()
		e.back()
		if unsure {
			// Cloudflare may have saved it all the same.
			e.first.Refetch()
		}
	}
	if !core.Untracked(e.cx, e.dirty) {
		out()
		return
	}
	name := e.name.GetUntracked()
	if name == "" {
		name = locales.AddKey(e.page.cx)
	}
	e.confirm.Ask(locales.DiscardTitle(e.page.cx), locales.DiscardText(e.page.cx, name), locales.Discard(e.page.cx),
		func(context.Context) error { return nil }, out)
}

func (e *entryPage) valid() bool {
	return e.dirty() && CheckKey(e.name.Get()) == nil && e.metadataProblem() == "" && e.expiryProblem() == ""
}

func (e *entryPage) metadataProblem() string {
	text := strings.TrimSpace(e.metadata.Get())
	if text == "" {
		return ""
	}
	small := compact([]byte(text))
	switch {
	case small == nil:
		return locales.BadMetadata(e.cx)
	case len(small) > MaxMetadata:
		return locales.LongMetadata(e.cx)
	}
	return ""
}

// chosen is the date in the field, which the calendar gives in UTC and the user means in their own zone.
func (e *entryPage) chosen() time.Time {
	d := e.date.Get().Start
	if d.IsZero() {
		return d
	}
	return time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), d.Minute(), 0, 0, time.Local)
}

// expire takes the choice of when the key expires. A date starts at the one it has, or a day from now.
func (e *entryPage) expire(choice string) {
	if choice == expiryDate && e.date.GetUntracked().Start.IsZero() {
		at := e.saved.GetUntracked().Expires
		if at.IsZero() {
			at = time.Now().Add(24 * time.Hour)
		}
		at = at.Local()
		e.date.Set(base.DateValue{Start: time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)})
	}
	e.expiry.Set(choice)
}

func (e *entryPage) expiryProblem() string {
	if e.expiry.Get() == expiryDate && time.Until(e.chosen()) < MinTTL {
		return locales.ExpirySoon(e.cx)
	}
	return ""
}

// save writes the page's fields as one entry: the value alone would drop the metadata and the expiry. It asks first when the key is no longer what this page knows, since the write replaces all of that too.
func (e *entryPage) save() {
	if !core.Untracked(e.cx, e.valid) {
		return
	}
	old, v, text := e.saved.GetUntracked(), e.value.GetUntracked(), e.text.GetUntracked()
	next := Entry{Key: Key{Name: e.name.GetUntracked(), Metadata: old.Metadata}, Value: v.bytes(text)}
	if m := e.metadata.GetUntracked(); m != string(old.Metadata) {
		next.Metadata = metadataOf(compact([]byte(m)))
	}
	switch choice := e.expiry.GetUntracked(); choice {
	case expiryKeep:
		next.Expires = old.Expires
	case expiryDate:
		next.Expires = core.Untracked(e.cx, e.chosen)
	case expiryNever:
	default:
		seconds, _ := strconv.Atoi(choice)
		next.TTL = time.Duration(seconds) * time.Second
	}
	exists := errors.New(locales.Exists(e.cx))
	// KV may go on answering what a key was for about a minute after a write, so an earlier state of this page's own is no news.
	known, now, changed, about := slices.Clone(e.known), state{}, false, next.TTL > 0
	// Nor is what this write leaves when its answer is lost, once it is tried again.
	tried := state{Entry: next, about: about}
	if about {
		tried.Expires = time.Now().Add(next.TTL)
	}
	e.known = append(e.known, tried)
	write := func(ctx context.Context) error {
		if err := e.client.Put(ctx, e.AccountID, e.ns.ID, next); err != nil {
			return err
		}
		if next.TTL > 0 {
			next.Expires, next.TTL = time.Now().Add(next.TTL).Truncate(time.Second), 0
		}
		return nil
	}
	written := func() {
		// Reading it back could give the old value for a while, so what was written shows. What was typed meanwhile stays, unsaved.
		v.raw, v.text = next.Value, text
		e.value.Set(v)
		e.keep(next)
		e.known = append(e.known, now, state{Entry: next, about: about})
		e.put(next.Key)
		kit.Notify(e.page.cx, locales.Saved(e.page.cx))
	}
	e.task.Run(func(ctx context.Context) error {
		if old.Name == "" {
			// A write replaces whatever has the name, so a new key makes sure that nothing does.
			if _, err := e.client.Stat(ctx, e.AccountID, e.ns.ID, next.Name); err == nil {
				return exists
			} else if session.KindOf(err) != session.KindNotFound {
				return err
			}
			now.absent = true
			return write(ctx)
		}
		got, err := e.client.Get(ctx, e.AccountID, e.ns.ID, old.Name)
		if now = (state{Entry: got, absent: session.KindOf(err) == session.KindNotFound}); err != nil && !now.absent {
			return err
		}
		if changed = !slices.ContainsFunc(known, now.is); changed {
			return nil
		}
		return write(ctx)
	}, func() {
		if !changed {
			written()
			return
		}
		e.confirm.Ask(locales.ChangedTitle(e.page.cx), locales.ChangedText(e.page.cx, old.Name), locales.Overwrite(e.page.cx), write, written)
	})
}

func (e *entryPage) remove() {
	name := e.saved.GetUntracked().Name
	e.confirm.Ask(locales.DeleteKeyTitle(e.page.cx), name, kit.DeleteLabel(e.page.cx),
		func(ctx context.Context) error { return e.client.Delete(ctx, e.AccountID, e.ns.ID, name) },
		func() {
			kit.Notify(e.page.cx, locales.KeyDeleted(e.page.cx))
			e.gone(name)
			e.back()
		})
}

func (e *entryPage) download() {
	saved := e.saved.GetUntracked()
	e.page.cx.SaveFile(core.SaveOptions{Name: fileName(saved.Name), Data: saved.Value}, func(_ bool, _ string, err error) { kit.Fail(e.page.cx, err) })
}

// upload puts a file in the value's place, for Save to send.
func (e *entryPage) upload() {
	e.cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
		kit.Fail(e.page.cx, err)
		if len(files) == 0 {
			return
		}
		var data []byte
		large := errors.New(locales.TooLarge(e.cx))
		e.task.Run(func(context.Context) error {
			if files[0].Temporary {
				defer os.Remove(files[0].Path)
			}
			f, err := files[0].Open()
			if err != nil {
				return err
			}
			defer f.Close()
			if data, err = io.ReadAll(io.LimitReader(f, MaxValue+1)); err == nil && len(data) > MaxValue {
				err = large
			}
			return err
		}, func() {
			e.show(valueOf(data))
			e.replaced.Set(true)
			if e.name.GetUntracked() == "" {
				e.name.Set(files[0].Name)
			}
		})
	})
}

// labelWidth is the column of the fields' names.
const labelWidth core.Points = 68

func field(label string, control ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
		core.Text{Content: label, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, Width: core.Pt(labelWidth), FlexShrink: core.NoShrink, Margin: core.Edges{Top: 5}})},
		core.VStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter, Gap: 4}, control...),
	}}
}

// problem shows what is wrong with a field, and nothing while text is empty.
func problem(text func() string, id string) core.Node {
	return core.Show{When: func() bool { return text() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: id}
	}}
}

// body is the key's fields over its value.
func (e *entryPage) body(cx *core.Scope) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12}
	name := core.Show{When: func() bool { return e.saved.Get().Name != "" },
		Then: func(cx *core.Scope) core.Node {
			get := func() string { return e.saved.Get().Name }
			return core.HStack(core.Style{Gap: 4}, core.Text{ContentFunc: get, Selectable: core.SelectableOn, TestID: "entry-key",
				Style: ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, kit.CopyButton(cx, locales.Key(cx), get))
		},
		Else: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 4},
				ui.Input{Label: locales.Key(cx), Value: e.name.Get, OnChange: e.name.Set, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: mono, TestID: "entry-name"},
				problem(func() string {
					if n := e.name.Get(); n != "" && CheckKey(n) != nil {
						return locales.BadKey(cx)
					}
					return ""
				}, "name-problem"),
			)
		}}
	expiry := core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8}, Children: []core.Node{
		ui.Select[string]{Label: locales.Expires(cx), Value: e.expiry.Get, OnChange: e.expire, Style: core.Style{Width: core.Pt(240)}, TestID: "expiry", OptionsFunc: func() []ui.Option[string] {
			options := []ui.Option[string]{}
			if at := e.saved.Get().Expires; !at.IsZero() {
				options = append(options, ui.Option[string]{Value: expiryKeep, Label: kit.Time(cx, at)})
			}
			options = append(options, ui.Option[string]{Value: expiryNever, Label: locales.Never(cx), TestID: "expiry-never"})
			for _, d := range ttls {
				seconds := strconv.Itoa(int(d / time.Second))
				options = append(options, ui.Option[string]{Value: seconds, Label: locales.After(cx, kit.Length(cx, d)), TestID: "expiry-" + seconds})
			}
			return append(options, ui.Option[string]{Value: expiryDate, Label: locales.OnDate(cx), TestID: "expiry-date"})
		}},
		core.Show{When: func() bool { return e.expiry.Get() == expiryDate }, Then: func(cx *core.Scope) core.Node {
			return ui.DatePicker{Label: locales.ExpiryDate(cx), Value: e.date.Get, OnChange: e.date.Set, TimePrecision: base.TimeMinute, TestID: "date"}
		}},
	}}
	return core.VStack(ui.FillRest,
		core.VStack(core.Style{Gap: 8, Padding: core.All(kit.Gutter)},
			field(locales.Key(cx), name),
			field(locales.Expires(cx), expiry, problem(e.expiryProblem, "expiry-problem")),
			field(locales.Metadata(cx),
				ui.Input{Label: locales.Metadata(cx), Placeholder: "{}", Value: e.metadata.Get, OnChange: e.metadata.Set, Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone,
					Invalid: func() bool { return e.metadataProblem() != "" }, Style: mono.Merge(core.Style{MinHeight: core.Pt(28), MaxHeight: core.Pt(96)}), TestID: "entry-metadata"},
				problem(e.metadataProblem, "metadata-problem"))),
		core.Dynamic(e.content),
	)
}

// content is the value: the editor, or what it is when the editor cannot take it.
func (e *entryPage) content(cx *core.Scope) core.Node {
	e.shown.Get()
	v := e.value.GetUntracked()
	if v.binary || v.large {
		title, icon := locales.Large(cx), lucide.FileText
		if v.binary {
			title, icon = locales.Binary(cx), lucide.Binary
		}
		return core.VStack(ui.FillRest.Merge(core.Style{Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}),
			kit.Blank{Icon: icon, Title: title + " · " + kit.Bytes(cx, float64(len(v.raw))), TestID: "not-text"})
	}
	kind := core.NewMemo(cx, func() ui.BadgeVariant {
		switch text := e.text.Get(); {
		case !looksJSON(text):
			return ui.BadgeNeutral
		case json.Valid([]byte(text)):
			return ui.BadgeAccent
		}
		return ui.BadgeWarn
	})
	return core.VStack(ui.FillRest,
		core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(36), Padding: core.Symmetric(0, kit.Gutter), Borders: core.Edges{Top: 1, Bottom: 1}, BorderColor: ui.ColorLine},
			core.Text{Content: locales.Value(cx), Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1})},
			core.Text{ContentFunc: func() string { return kit.Bytes(cx, float64(len(e.value.Get().bytes(e.text.Get())))) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "size"},
			core.VStack(core.Style{}, ui.Badge{TestID: "kind", VariantFunc: kind.Get, TextFunc: func() string {
				switch kind.Get() {
				case ui.BadgeAccent:
					return locales.Json(cx)
				case ui.BadgeWarn:
					return locales.BadJson(cx)
				}
				return locales.Text(cx)
			}})),
		editor.Editor{Label: locales.Value(cx), DefaultValue: v.text, OnChange: e.text.Set, SoftWrap: true, ScrollBeyondLastLine: -1, Style: ui.FillRest, TestID: "value",
			LanguageFunc: func() string {
				if kind.Get() == ui.BadgeNeutral {
					return ""
				}
				return "json"
			}},
	)
}
