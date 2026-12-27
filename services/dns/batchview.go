package dns

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// bulkForm is the dialog that changes the selected records together. A field is empty for what stays as it is.
type bulkForm struct {
	open *core.Signal[bool]
	// proxy is proxyOn or proxyOff, ttl a number of seconds.
	proxy, ttl, content *core.Signal[string]
}

const (
	proxyOn  = "on"
	proxyOff = "off"
)

func newBulkForm(cx *core.Scope) *bulkForm {
	return &bulkForm{open: core.NewSignal(cx, false), proxy: core.NewSignal(cx, ""), ttl: core.NewSignal(cx, ""), content: core.NewSignal(cx, "")}
}

// checked is a table of records with a checkbox in each row, which leads in a wide table and ends the row where its columns stack.
type checked struct {
	table  kit.Table[Record]
	on     func(Record) bool
	change func(on bool, r Record)
}

// Render implements core.Node.
func (c checked) Render(cx *core.Scope) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	check := kit.Column[Record]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() Record) core.Node {
		return ui.Checkbox{LabelFunc: func() string { r := row(); return locales.Select(cx, r.Type+" "+r.Name, r.Content) }, Checked: func() bool { return c.on(row()) }, TestID: "select",
			OnChange: func(on bool) { c.change(on, core.Untracked(cx, row)) }}
	}}
	columns := c.table.Columns
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
		t := c.table
		if narrow.Get() {
			t.Columns = append(slices.Clone(columns), check)
			return t
		}
		// The table mutes every column after the first, which the checkboxes are here.
		first := columns[0]
		first.Cell = func(_ *core.Scope, row func() Record) core.Node {
			return core.Text{ContentFunc: func() string { return first.Text(row()) }, MaxLines: 1, Style: ui.TypeLabel}
		}
		t.Columns = append([]kit.Column[Record]{check, first}, columns[1:]...)
		return t
	})}}
}

// chosen are the selected records, in the list's order.
func (p *page) chosen() []Record {
	list, _ := p.records.Get()
	picked := p.picked.Get()
	return slices.DeleteFunc(slices.Clone(list), func(r Record) bool { return !picked[r.ID] })
}

func (p *page) pick(on bool, list ...Record) {
	picked := maps.Clone(p.picked.GetUntracked())
	for _, r := range list {
		if on {
			picked[r.ID] = true
		} else {
			delete(picked, r.ID)
		}
	}
	p.picked.Set(picked)
}

func (p *page) unpick() { p.picked.Set(map[string]bool{}) }

// most is how many records Cloudflare changes at once.
func (p *page) most() int {
	if p.Free {
		return MaxBatchFree
	}
	return MaxBatch
}

// selection takes the filters' place while records are selected.
func (p *page) selection(cx *core.Scope, shown func() []Record) core.Node {
	count := core.NewMemo(cx, func() int { return len(p.chosen()) }).Get
	all := core.NewMemo(cx, func() bool {
		picked := p.picked.Get()
		return !slices.ContainsFunc(shown(), func(r Record) bool { return !picked[r.ID] })
	}).Get
	tooMany := func() bool { return count() > p.most() }
	return core.Group{
		kit.Bar(
			ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
				if !on {
					p.unpick()
					return
				}
				p.pick(true, core.Untracked(cx, shown)...)
			}},
			core.Text{ContentFunc: func() string { return locales.Selected(cx, count()) }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1)}), TestID: "selected"},
			core.Spacer(),
			ui.IconButton{Icon: lucide.X, Label: locales.ClearSelection(cx), TestID: "clear-selection", OnPress: p.unpick},
			ui.Button{Text: locales.EditSelected(cx), Variant: ui.ButtonSecondary, Disabled: tooMany, TestID: "edit-selected", OnPress: p.editMany},
			ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, Disabled: tooMany, TestID: "delete-selected", OnPress: p.deleteMany},
		),
		core.Show{When: tooMany, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.TooMany(cx, p.most()), Role: core.RoleAlert, TestID: "too-many",
				Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}})}
		}},
	}
}

// named is how many of the records a question names; it counts the others.
const named = 8

// deleteMany asks, and then deletes the selected records.
func (p *page) deleteMany() {
	list := core.Untracked(p.cx, p.chosen)
	lines, zone := []string{locales.DeleteManyText(p.cx)}, p.ZoneName
	if len(list) == 1 {
		// One is deleted as easily as from its own dialog.
		zone = ""
	}
	for _, r := range list[:min(named, len(list))] {
		lines = append(lines, r.Type+" "+r.Name)
	}
	if more := len(list) - named; more > 0 {
		lines = append(lines, locales.AndMore(p.cx, more))
	}
	p.confirm.AskTyped(zone, locales.DeleteManyTitle(p.cx, len(list)), strings.Join(lines, "\n"), kit.DeleteLabel(p.cx),
		func(ctx context.Context) error {
			// One that somebody else deleted would have Cloudflare refuse them all.
			now, err := p.client.List(ctx, p.ZoneID)
			if err != nil {
				return err
			}
			var ids []string
			for _, r := range list {
				if slices.ContainsFunc(now, func(n Record) bool { return n.ID == r.ID }) {
					ids = append(ids, r.ID)
				}
			}
			if len(ids) == 0 {
				return nil
			}
			err = p.client.Batch(ctx, p.ZoneID, ids, nil)
			if err != nil {
				// The records may be gone although the answer is lost.
				p.cx.Post(p.records.Refetch)
			}
			return err
		},
		func() {
			kit.Notify(p.cx, locales.DeletedMany(p.cx, len(list)))
			p.pick(false, list...)
			p.records.Refetch()
		})
}

// editMany opens the dialog on the selected records.
func (p *page) editMany() {
	p.bulk.proxy.Set("")
	p.bulk.ttl.Set("")
	p.bulk.content.Set("")
	p.bulk.open.Set(true)
}

// revision is a record that changes, before and after.
type revision struct{ was, is Record }

// oneContent reports whether list can have one content: records of one type, whose content is a text.
func oneContent(list []Record) bool {
	return len(list) > 0 && Editable(list[0].Type) && !structured(list[0].Type) && !slices.ContainsFunc(list, func(r Record) bool { return r.Type != list[0].Type })
}

// revise is what the dialog's fields make of list, without the records that stay as they are.
func (f *bulkForm) revise(list []Record) []revision {
	proxy, content := f.proxy.Get(), strings.TrimSpace(f.content.Get())
	ttl, _ := strconv.Atoi(f.ttl.Get())
	if !oneContent(list) {
		content = ""
	}
	var changed []revision
	for _, was := range list {
		is := was
		if proxy != "" && was.Proxiable {
			is.Proxied = proxy == proxyOn
		}
		switch {
		case is.Proxied && !was.Proxied:
			// A proxied record always has Cloudflare's own time.
			is.TTL = Automatic
		case ttl != 0 && !is.Proxied:
			is.TTL = ttl
		}
		if content != "" {
			is.Content = content
			if is.Type == "OPENPGPKEY" {
				is.Content = solid(content)
			}
		}
		if is.Proxied != was.Proxied || is.TTL != was.TTL || is.Content != was.Content {
			changed = append(changed, revision{was, is})
		}
	}
	return changed
}

// change is r as what Batch takes.
func (r revision) change() Change {
	c := Change{ID: r.was.ID}
	if r.is.Proxied != r.was.Proxied {
		c.Proxied = &r.is.Proxied
	}
	if r.is.TTL != r.was.TTL {
		c.TTL = &r.is.TTL
	}
	if r.is.Content != r.was.Content {
		c.Content = &r.is.Content
	}
	return c
}

// bulkEdit is the dialog, with what it changes of each record under its fields.
func (p *page) bulkEdit(cx *core.Scope) core.Node {
	f := p.bulk
	changed := core.NewMemoFunc(cx, func() []revision { return f.revise(p.chosen()) }, nil).Get
	proxiable := func() bool { return slices.ContainsFunc(p.chosen(), func(r Record) bool { return r.Proxiable }) }
	timed := func() bool {
		return slices.ContainsFunc(p.chosen(), func(r Record) bool {
			return f.proxy.Get() == proxyOff || !r.Proxied && (f.proxy.Get() == "" || !r.Proxiable)
		})
	}
	times := []ui.Option[string]{{Label: locales.Unchanged(cx)}}
	for _, t := range ttls {
		times = append(times, ui.Option[string]{Value: strconv.Itoa(t), Label: p.ttlText(t)})
	}
	full := core.Style{Width: core.Pct(100)}
	var saved []Record
	return kit.Form{Open: f.open, Title: locales.EditMany(cx), TestID: "bulk-form", Reload: p.records.Refetch,
		Valid: func() bool { return len(changed()) > 0 },
		Submit: func() func(ctx context.Context) error {
			list, stale := core.Untracked(cx, changed), errors.New(locales.ChangedMany(cx))
			return func(ctx context.Context) error {
				now, err := p.client.List(ctx, p.ZoneID)
				if err != nil {
					return err
				}
				at := make(map[string]Record, len(now))
				for _, r := range now {
					at[r.ID] = r
				}
				changes := make([]Change, len(list))
				for i, r := range list {
					// Another record than the one shown is nothing the user agreed to change.
					if n := at[r.was.ID]; n.Type != r.was.Type || n.Name != r.was.Name || n.Content != r.was.Content || n.TTL != r.was.TTL || n.Proxied != r.was.Proxied {
						p.cx.Post(p.records.Refetch)
						return stale
					}
					changes[i] = r.change()
				}
				saved, err = p.client.batch(ctx, p.ZoneID, nil, changes)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.SavedMany(p.cx))
			p.unpick()
			for _, r := range saved {
				kit.Put(p.cx, p.records, r, func(r Record) string { return r.ID })
			}
			p.records.Refetch()
		},
		// As the form of one record, for a phone with its keyboard up.
		Fields: []core.Node{core.Scroll{TestID: "bulk-fields", Style: core.Style{FlexShrink: core.Shrink(1), Margin: core.All(-2)}, Children: []core.Node{core.VStack(core.Style{Gap: 12, Padding: core.All(2)},
			core.Show{When: proxiable, Then: func(cx *core.Scope) core.Node {
				options := []ui.Option[string]{{Label: locales.Unchanged(cx)}, {Value: proxyOn, Label: locales.Proxied(cx)}, {Value: proxyOff, Label: locales.DnsOnly(cx)}}
				return kit.Field{Label: locales.Status(cx), Control: ui.Select[string]{Options: options, Value: f.proxy.Get, OnChange: f.proxy.Set, Label: locales.Status(cx), Style: full, TestID: "bulk-proxy"}}
			}},
			kit.Field{Label: locales.Ttl(cx), Control: ui.Select[string]{Options: times, Value: f.ttl.Get, OnChange: f.ttl.Set, Label: locales.Ttl(cx), Style: full, Disabled: func() bool { return !timed() }, TestID: "bulk-ttl"}},
			core.Show{When: func() bool { return oneContent(p.chosen()) }, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.Content(cx), f.content, ui.Input{Placeholder: locales.Unchanged(cx), TestID: "bulk-content"})
			}},
			core.Text{ContentFunc: func() string { return locales.WillChange(cx, len(changed())) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium}), TestID: "bulk-count"},
			core.Show{When: func() bool { return len(changed()) > 0 }, Then: func(cx *core.Scope) core.Node { return p.preview(cx, changed) }},
		)}}}}
}

// preview is what becomes of each record.
func (p *page) preview(cx *core.Scope, changed func() []revision) core.Node {
	arrow := func(show bool, was, is string) string {
		if !show {
			return ""
		}
		return was + " → " + is
	}
	return ui.List{TestID: "bulk-preview", Label: locales.Changes(cx), EstimatedSize: 44, Count: func() int { return len(changed()) }, Key: func(i int) any { return changed()[i].was.ID },
		Style:     core.Style{Height: core.Pt(200), FlexShrink: core.NoShrink, BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusControl, Overflow: core.Hidden},
		ListStyle: core.Style{Padding: core.All(core.Zero)}, RowStyle: core.Style{Padding: core.All(core.Zero), CornerRadius: core.Zero},
		Row: func(cx *core.Scope, row core.ListRow) core.Node {
			// The list may ask for a row that the fields just took away, before it drops the cell.
			one := func() (r revision) {
				if list := changed(); row.Index() < len(list) {
					r = list[row.Index()]
				}
				return r
			}
			line := func(text func(revision) string) core.Node {
				return core.Show{When: func() bool { return text(one()) != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return text(one()) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
				}}
			}
			return core.VStack(core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Padding: core.Symmetric(6, 10)},
				core.Text{ContentFunc: func() string { r := one().was; return r.Type + " " + p.short(r) }, MaxLines: 1, Style: ui.TypeLabel},
				line(func(r revision) string {
					return arrow(r.is.Proxied != r.was.Proxied, proxyText(cx, r.was), proxyText(cx, r.is))
				}),
				line(func(r revision) string {
					return arrow(r.is.TTL != r.was.TTL, locales.Ttl(cx)+" "+p.ttlText(r.was.TTL), p.ttlText(r.is.TTL))
				}),
				line(func(r revision) string { return arrow(r.is.Content != r.was.Content, r.was.Content, r.is.Content) }))
		}}
}
