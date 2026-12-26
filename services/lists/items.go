package lists

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists/locales"
)

// adding is the dialog that puts several items on the list, from lines of text or a CSV file.
type adding struct {
	l    *listPage
	open *core.Signal[bool]
	text *core.Signal[string]
	// file takes the text's place, and found is what it holds once read has read it.
	file  *core.Signal[core.File]
	found *core.Signal[[]Item]
	read  *kit.Task
}

func newAdding(l *listPage) *adding {
	cx := l.cx
	a := &adding{l: l, open: core.NewSignal(cx, false), text: core.NewSignal(cx, ""), file: core.NewSignalFunc(cx, core.File{}, nil), found: core.NewSignalFunc[[]Item](cx, nil, nil), read: kit.NewTask(cx)}
	core.Watch(cx, a.open.Get, func(open bool) {
		if !open {
			a.drop()
		}
	})
	cx.Cleanup(a.discard)
	return a
}

func (a *adding) start() {
	a.text.Set("")
	a.open.Set(true)
}

// discard deletes the copy that some systems give of a chosen file.
func (a *adding) discard() {
	if f := a.file.GetUntracked(); f.Temporary {
		_ = os.Remove(f.Path)
	}
}

// drop goes back from the file to the text.
func (a *adding) drop() {
	a.read.Stop()
	a.discard()
	a.file.Set(core.File{})
	a.found.Set(nil)
}

// maxFile holds the most items Cloudflare allows a list, with their descriptions.
const maxFile = 32 << 20

func (a *adding) pick() {
	cx, kind := a.l.cx, a.l.list.Kind
	cx.PickFiles(core.PickFilesOptions{Types: []string{".csv", ".txt"}, TypesName: locales.Csv(cx)}, func(files []core.File, err error) {
		kit.Fail(a.l.page.cx, err)
		if len(files) == 0 {
			return
		}
		a.drop()
		a.file.Set(files[0])
		if !a.open.GetUntracked() {
			a.drop()
			return
		}
		large := locales.LargeFile(cx)
		var found []Item
		a.read.RunQuiet(func(context.Context) error {
			f, err := files[0].Open()
			if err != nil {
				return err
			}
			defer f.Close()
			b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
			if err != nil {
				return err
			}
			if len(b) > maxFile {
				return errors.New(large)
			}
			found, err = Parse(kind, string(b))
			return err
		}, func() {
			if a.file.GetUntracked().Path == files[0].Path {
				a.found.Set(found)
			}
		})
	})
}

// explain says why a line is no item, in the user's language.
func (a *adding) explain(cx *core.Scope, err error) string {
	bad, ok := errors.AsType[*LineError](err)
	if !ok {
		return kit.Explain(cx, err)
	}
	line, text := kit.Count(cx, float64(bad.Line)), bad.Text
	if r := []rune(text); len(r) > 60 {
		text = string(r[:60]) + "…"
	}
	switch bad.Problem {
	case BadTarget:
		return locales.BadTarget(cx, line, text)
	case BadStatus:
		return locales.BadStatus(cx, line, text)
	case BadFlag:
		return locales.BadFlag(cx, line, text)
	case LongComment:
		return locales.LongDescription(cx, line)
	case BadQuotes:
		return locales.BadQuotes(cx, line)
	case NotText:
		return locales.NotText(cx)
	}
	switch a.l.list.Kind {
	case Hostnames:
		return locales.BadHostname(cx, line, text)
	case ASNs:
		return locales.BadAsn(cx, line, text)
	case Redirects:
		return locales.BadSource(cx, line, text)
	}
	return locales.BadAddress(cx, line, text)
}

func (a *adding) dialog(cx *core.Scope) core.Node {
	l, kind := a.l, a.l.list.Kind
	title, label := locales.AddItems(cx), locales.Lines(cx)
	if kind == Redirects {
		title, label = locales.Import(cx), locales.RedirectLines(cx)
	}
	example := map[Kind]string{IPs: "203.0.113.7\n198.51.100.0/24, Lisbon", Hostnames: "www.example.com\n*.example.net, Partners", ASNs: "64496\n64511, Test network", Redirects: "example.com/old,https://example.com/new\nexample.com/a,https://example.com/b,302"}[kind]
	picked := func() bool { return a.file.Get().Path != "" }
	type parsed struct {
		items []Item
		err   error
	}
	typed := core.NewMemoFunc(cx, func() parsed { items, err := Parse(kind, a.text.Get()); return parsed{items, err} }, nil)
	// ready are the items to add, and why there are none.
	ready := func() ([]Item, error) {
		if picked() {
			return a.found.Get(), a.read.Err()
		}
		return typed.Get().items, typed.Get().err
	}
	caption := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	state := core.Text{TestID: "adding-state", Role: core.RoleStatus, StyleFunc: func() core.Style {
		if _, err := ready(); err != nil && picked() {
			return caption.Merge(core.Style{Color: core.ColorDanger})
		}
		return caption
	}, ContentFunc: func() string {
		items, err := ready()
		switch {
		case err != nil:
			return a.explain(cx, err)
		case picked() && a.read.Busy():
			return locales.Reading(cx)
		case len(items) > 0:
			return countText(cx, kind, len(items))
		case picked():
			return locales.EmptyFile(cx)
		case kind == Redirects:
			return locales.RedirectFields(cx)
		}
		return ""
	}}
	return kit.Form{Open: a.open, Title: title, Action: title, TestID: "adding-form", Reload: l.reload, Ends: kit.TellEnd(cx, kit.Importing, func() string { return cmp.Or(a.file.Get().Name, l.list.Name) }),
		Valid: func() bool {
			items, err := ready()
			return err == nil && len(items) > 0 && !(picked() && a.read.Busy())
		},
		Unsaved: func() bool { return picked() || strings.TrimSpace(a.text.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			items := core.Untracked(cx, func() []Item { items, _ := ready(); return items })
			return l.told(func(ctx context.Context) error { return l.client.Add(ctx, l.AccountID, l.list.ID, kind, items) })
		},
		Done: func() {
			kit.Notify(l.page.cx, locales.Saved(l.page.cx))
			l.reload()
		},
		Fields: []core.Node{
			core.Show{When: picked, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{Gap: 8},
					core.Text{ContentFunc: func() string { return a.file.Get().Name }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "adding-file"},
					ui.IconButton{Icon: lucide.X, Label: locales.RemoveFile(cx), OnPress: a.drop, TestID: "remove-file"})
			}, Else: func(cx *core.Scope) core.Node {
				return kit.TextField(label, a.text, ui.Input{AutoFocus: true, Multiline: true, Placeholder: example, Style: core.Style{Height: core.Pt(132), FontFamily: ui.Mono, FontSize: 12}, TestID: "adding-text"})
			}},
			core.Show{When: func() bool {
				items, err := ready()
				return err != nil || len(items) > 0 || picked() || kind == Redirects
			}, Then: func(*core.Scope) core.Node { return state }},
			core.Text{Content: locales.Replaces(cx), Style: caption},
			core.Show{When: func() bool { return !picked() }, Then: func(cx *core.Scope) core.Node {
				return core.HStack(core.Style{}, ui.Button{Text: locales.ChooseFile(cx), Icon: lucide.FileUp, Variant: ui.ButtonSecondary, OnPress: a.pick, TestID: "choose-file"})
			}},
		}}
}

// itemForm is the dialog of one item: what may change of it, and all of a redirect that is new.
type itemForm struct {
	l                                               *listPage
	open                                            *core.Signal[bool]
	editing                                         *core.Signal[Item]
	source, target, comment                         *core.Signal[string]
	status                                          *core.Signal[int]
	apex, keepQuery, subdomains, subpaths, keepPath *core.Signal[bool]
}

func newItemForm(l *listPage) *itemForm {
	text := func() *core.Signal[string] { return core.NewSignal(l.cx, "") }
	flag := func() *core.Signal[bool] { return core.NewSignal(l.cx, false) }
	return &itemForm{l: l, open: flag(), editing: core.NewSignalFunc(l.cx, Item{}, nil), source: text(), target: text(), comment: text(), status: core.NewSignal(l.cx, Statuses[0]), apex: flag(), keepQuery: flag(), subdomains: flag(), subpaths: flag(), keepPath: flag()}
}

// edit opens the dialog on i, a new redirect when it has no ID.
func (f *itemForm) edit(i Item) {
	f.editing.Set(i)
	f.source.Set(i.Value)
	f.comment.Set(i.Comment)
	f.apex.Set(i.Apex)
	r := i.Redirect
	f.target.Set(r.Target)
	f.status.Set(r.Status)
	f.keepQuery.Set(r.KeepQuery)
	f.subdomains.Set(r.Subdomains)
	f.subpaths.Set(r.Subpaths)
	f.keepPath.Set(r.KeepPath)
	f.open.Set(true)
}

// next is what the fields make of the item.
func (f *itemForm) next() Item {
	i := f.editing.Get()
	if i.Comment != f.comment.Get() {
		i.Comment = strings.TrimSpace(f.comment.Get())
	}
	i.Apex = f.apex.Get()
	if f.l.list.Kind == Redirects {
		if i.ID == "" {
			i.Value, _ = Value(Redirects, f.source.Get())
		}
		i.Redirect = Redirect{Target: strings.TrimSpace(f.target.Get()), Status: f.status.Get(), KeepQuery: f.keepQuery.Get(), Subdomains: f.subdomains.Get(), Subpaths: f.subpaths.Get(), KeepPath: f.keepPath.Get()}
	}
	return i
}

// merge puts into now what the dialog changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Item, old, next Item) bool {
	return set(&now.Comment, old.Comment, next.Comment) && set(&now.Apex, old.Apex, next.Apex) && set(&now.Redirect, old.Redirect, next.Redirect)
}

func (f *itemForm) dialog(*core.Scope) core.Node {
	l, kind := f.l, f.l.list.Kind
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.editing.Get()
		redirects := kind == Redirects
		var saved Item
		form := kit.Form{Open: f.open, Title: locales.EditItem(cx), TestID: "item-form", Reload: l.reload,
			Submit: func() func(ctx context.Context) error {
				next := core.Untracked(cx, f.next)
				changed := locales.Changed(l.page.cx)
				return l.told(func(ctx context.Context) error {
					if old.ID == "" {
						return l.client.Add(ctx, l.AccountID, l.list.ID, kind, []Item{next})
					}
					return l.client.Update(ctx, l.AccountID, l.list.ID, kind, old.ID, func(now *Item) error {
						if !merge(now, old, next) {
							return errors.New(changed)
						}
						saved = *now
						return nil
					})
				})
			},
			Done: func() {
				kit.Notify(l.page.cx, locales.Saved(l.page.cx))
				l.put(saved)
				l.reload()
			}}
		toggle := func(title string, value *core.Signal[bool], testID string) core.Node {
			return ui.FormRow{Title: title, Control: ui.Switch{Label: title, Checked: value.Get, OnChange: value.Set, TestID: testID}}
		}
		if old.ID == "" {
			bad := func() bool {
				_, ok := Value(kind, f.source.Get())
				return !ok && strings.TrimSpace(f.source.Get()) != ""
			}
			field := kit.TextField(locales.SourceUrl(cx), f.source, ui.Input{AutoFocus: true, Placeholder: "example.com/old", Invalid: bad, KeyboardType: core.KeyboardURL, TestID: "item-source"})
			field.Rule = locales.SourceRule(cx)
			form.Title, form.Fields = locales.AddRedirect(cx), []core.Node{field}
		} else {
			what := map[Kind]string{IPs: locales.Address(cx), Hostnames: locales.Hostname(cx), ASNs: locales.Asn(cx), Redirects: locales.SourceUrl(cx)}[kind]
			form.Fields = []core.Node{ui.FormSection{Children: []core.Node{kit.Value(cx, what, func() string { return old.Value })}}}
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "item-delete", OnPress: func() {
				f.open.Set(false)
				l.remove(map[string]string{old.ID: old.Value})
			}}
		}
		if redirects {
			if old.ID != "" {
				form.Title = locales.EditRedirect(cx)
			}
			statuses := make([]ui.Option[int], len(Statuses))
			for i, code := range Statuses {
				label := locales.Temporary(cx, strconv.Itoa(code))
				if code == 301 || code == 308 {
					label = locales.Permanent(cx, strconv.Itoa(code))
				}
				statuses[i] = ui.Option[int]{Value: code, Label: label}
			}
			bad := func() bool {
				t := strings.TrimSpace(f.target.Get())
				return t != "" && t != old.Redirect.Target && !validTarget(t)
			}
			field := kit.TextField(locales.TargetUrl(cx), f.target, ui.Input{Placeholder: "https://example.com/new", Invalid: bad, KeyboardType: core.KeyboardURL, TestID: "item-target"})
			field.Rule = locales.TargetRule(cx)
			form.Fields = append(form.Fields, field,
				kit.Field{Label: locales.Status(cx), Control: ui.Select[int]{Options: statuses, Value: f.status.Get, OnChange: f.status.Set, Label: locales.Status(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "item-status"}},
				ui.FormSection{Children: []core.Node{toggle(locales.KeepQuery(cx), f.keepQuery, "keep-query"), toggle(locales.Subdomains(cx), f.subdomains, "subdomains"), toggle(locales.Subpaths(cx), f.subpaths, "subpaths"),
					core.Show{When: f.subpaths.Get, Then: func(cx *core.Scope) core.Node { return toggle(locales.KeepPath(cx), f.keepPath, "keep-path") }}}})
			form.Valid = func() bool {
				_, ok := Value(kind, f.source.Get())
				return (ok || old.ID != "") && strings.TrimSpace(f.target.Get()) != "" && !bad()
			}
		}
		if strings.HasPrefix(old.Value, "*.") {
			form.Fields = append(form.Fields, ui.FormSection{Children: []core.Node{toggle(locales.Apex(cx, strings.TrimPrefix(old.Value, "*.")), f.apex, "apex")}})
		}
		form.Fields = append(form.Fields, kit.TextField(locales.Description(cx), f.comment, ui.Input{AutoFocus: old.ID != "" && !redirects, MaxLength: MaxText, TestID: "item-comment"}))
		if old.ID == "" {
			form.Fields = append(form.Fields, core.Text{Content: locales.Replaces(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
		}
		return form
	})
}
