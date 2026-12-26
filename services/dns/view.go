package dns

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists a zone's records and edits them, and has pages for its DNSSEC and for the records it has at another provider. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName names an exported file, and shortens the records' names to what comes before it.
	ZoneName string
	// Scan opens the page that looks for the records the domain has at its present DNS provider, over the zone's, as right after the zone was added.
	Scan bool
	// AccountID is for the way to Cloudflare's dashboard, which asks for the account without it.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack.
type route uint8

const (
	routeRecords route = iota
	routeDNSSEC
	routeScan
)

// page is the view's state.
type page struct {
	View
	zoneASCII string
	zoneDot   string
	cx        *core.Scope
	client    *Client
	nav       *base.Nav[route]
	records   *core.Resource[[]Record]
	query     *core.Signal[string]
	kind      *core.Signal[string]
	task      *kit.Task
	// importing has a task of its own: one that is busy with something else would drop the picked file without a word.
	importing *kit.Task
	confirm   *kit.Confirm

	// The dialog edits a copy of editing, whose ID is empty for a new record.
	open                                       *core.Signal[bool]
	editing                                    *core.Signal[Record]
	typ, name, content, ttl, priority, comment *core.Signal[string]
	details                                    details
	proxied                                    *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	client, first := NewClient(v.Session), []route{routeRecords}
	if v.Scan {
		first = append(first, routeScan)
	}
	zoneASCII := input.ASCII(v.ZoneName)
	zoneDot := ""
	if zoneASCII != "" {
		zoneDot = "." + zoneASCII
	}
	p := &page{View: v, zoneASCII: zoneASCII, zoneDot: zoneDot, cx: cx, client: client, nav: base.NewNav(cx, first...), query: core.NewSignal(cx, ""), kind: core.NewSignal(cx, ""), task: kit.NewTask(cx), importing: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		open: core.NewSignal(cx, false), editing: core.NewSignal(cx, Record{}), typ: core.NewSignal(cx, "A"), name: core.NewSignal(cx, ""), content: core.NewSignal(cx, ""),
		ttl: core.NewSignal(cx, ""), priority: core.NewSignal(cx, ""), comment: core.NewSignal(cx, ""), details: newDetails(cx), proxied: core.NewSignal(cx, true)}
	p.records = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Record, error) {
		return client.List(ctx, v.ZoneID)
	})
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		back := func() { p.nav.Pop(1) }
		switch r {
		case routeDNSSEC:
			return p.dnssec(cx, back).Screen(cx)
		case routeScan:
			return p.scan(cx, back).Screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx).Screen(cx)
	})
}

// list is the first page.
func (p *page) list(cx *core.Scope) kit.Page {
	add := func() core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: func() { p.edit(Record{Type: "A", TTL: Automatic, Proxied: true}) }, TestID: "add"})
	}
	table := kit.Async[[]Record]{Resource: p.records, IsEmpty: func(l []Record) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Globe, Title: locales.None(cx), TestID: "empty", Action: ui.Button{Text: locales.Scan(cx), Variant: ui.ButtonSecondary, TestID: "scan-empty", OnPress: func() { p.nav.Push(routeScan) }}},
		Then:  func(cx *core.Scope, get func() []Record) core.Node { return p.table(cx, get) }}
	return kit.Page{Title: locales.Title(cx), TestID: "dns", Body: core.Group{table, p.form(cx), p.confirm},
		Actions: []core.Node{kit.Refresh(cx, p.records.Loading, p.records.Refetch), p.menu(cx), add()}}
}

// table is the records that match the filters.
func (p *page) table(cx *core.Scope, get func() []Record) core.Node {
	shown := func() []Record {
		q, kind := p.query.Get(), p.kind.Get()
		all := get()
		m := kit.NewMatcher(q)
		if m.Empty() && kind == "" {
			return all
		}
		// Cloudflare gives the names in Punycode.
		mASCII := kit.NewMatcher(input.ASCII(q))
		sameASCII := mASCII == m
		return kit.FilterFunc(all, func(r Record) bool {
			if kind != "" && r.Type != kind {
				return false
			}
			if m.Empty() {
				return true
			}
			return m.MatchOne(r.Name) || m.MatchOne(r.Content) || m.MatchOne(r.Comment) || (!sameASCII && (mASCII.MatchOne(r.Name) || mASCII.MatchOne(r.Content)))
		})
	}
	types := core.NewMemoFunc(cx, func() []ui.Option[string] {
		all := get()
		seen := make(map[string]struct{}, 8)
		var list []string
		for _, r := range all {
			if _, ok := seen[r.Type]; !ok {
				seen[r.Type] = struct{}{}
				list = append(list, r.Type)
			}
		}
		slices.Sort(list)
		options := make([]ui.Option[string], 0, len(list)+1)
		options = append(options, ui.Option[string]{Label: locales.AllTypes(cx)})
		for _, t := range list {
			options = append(options, ui.Option[string]{Value: t, Label: t})
		}
		return options
	}, nil).Get
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.Filter(cx)),
			ui.Select[string]{OptionsFunc: types, Value: p.kind.Get, OnChange: p.kind.Set, Label: locales.Type(cx), Style: core.Style{Width: core.Pt(120)}, TestID: "type-filter"}),
		kit.Table[Record]{TestID: "record", Label: locales.Title(cx), Rows: shown, Key: func(r Record) string { return r.ID }, OnOpen: p.edit,
			Name:    func(r Record) string { return r.Name },
			Empty:   kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: p.columns(cx)},
	)
}

// columns are what a table of records shows.
func (p *page) columns(cx *core.Scope) []kit.Column[Record] {
	return []kit.Column[Record]{
		{Title: locales.Name(cx), Flex: 2, Text: p.short},
		{Title: locales.Type(cx), Width: 64, Text: func(r Record) string { return r.Type }},
		{Title: locales.Content(cx), Flex: 3, Mono: true, Text: func(r Record) string { return r.Content }},
		{Title: locales.Ttl(cx), Width: 90, Wide: true, Text: func(r Record) string { return p.ttlText(r.TTL) }},
		{Title: locales.Status(cx), Width: 96, Trailing: true, Text: func(r Record) string { return proxyText(cx, r) }, Cell: func(cx *core.Scope, row func() Record) core.Node {
			return ui.Badge{TextFunc: func() string { return proxyText(cx, row()) }, VariantFunc: func() ui.BadgeVariant {
				if row().Proxied {
					return ui.BadgeWarn
				}
				return ui.BadgeNeutral
			}}
		}},
	}
}

// proxyText is whether requests to r's name pass through Cloudflare.
func proxyText(cx *core.Scope, r Record) string {
	if r.Proxied {
		return locales.Proxied(cx)
	}
	return locales.DnsOnly(cx)
}

// short is r's name without the zone's, "@" for the zone itself, as DNS files write it.
func (p *page) short(r Record) string {
	if p.zoneASCII == "" {
		return r.Name
	}
	if r.Name == p.zoneASCII {
		return "@"
	}
	return strings.TrimSuffix(r.Name, p.zoneDot)
}

func (p *page) ttlText(ttl int) string {
	if ttl <= Automatic {
		return locales.Automatic(p.cx)
	}
	return locales.Seconds(p.cx, ttl)
}

// edit opens the dialog on r, a new record when it has no ID.
func (p *page) edit(r Record) {
	p.editing.Set(r)
	p.typ.Set(r.Type)
	p.name.Set("")
	if r.ID != "" {
		p.name.Set(p.short(r))
	}
	p.content.Set(r.Content)
	p.ttl.Set(strconv.Itoa(max(r.TTL, Automatic)))
	// 0 is a priority like any other, so only a record without one gets a default.
	priority := 10
	if r.ID != "" && prioritized(r.Type) {
		priority = r.Priority
	}
	p.priority.Set(strconv.Itoa(priority))
	p.details.show(r)
	p.comment.Set(r.Comment)
	p.proxied.Set(r.Proxied)
	p.open.Set(true)
}

// ttls are the times the dialog offers, in seconds.
var ttls = []int{Automatic, 60, 300, 1800, 3600, 14400, 43200, 86400}

func (p *page) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		r := p.editing.Get()
		if r.ID != "" && (!Editable(r.Type) || structured(r.Type) && r.Data == nil) {
			return p.readOnly(cx, r)
		}
		title := locales.Add(cx)
		if r.ID != "" {
			title = locales.Edit(cx)
		}
		types := make([]ui.Option[string], len(Types))
		for i, t := range Types {
			types[i] = ui.Option[string]{Value: t, Label: t}
		}
		times := ttls
		if t := max(r.TTL, Automatic); !slices.Contains(times, t) {
			times = append(slices.Clone(times), t)
			slices.Sort(times)
		}
		ttlOptions := make([]ui.Option[string], len(times))
		for i, t := range times {
			ttlOptions[i] = ui.Option[string]{Value: strconv.Itoa(t), Label: p.ttlText(t)}
		}
		full := core.Style{Width: core.Pct(100)}
		f := kit.Form{Open: p.open, Title: title, TestID: "record-form",
			Reload: p.records.Refetch,
			Valid: func() bool {
				if _, ok := input.Number(p.priority.Get()); prioritized(p.typ.Get()) && !ok || strings.TrimSpace(p.name.Get()) == "" {
					return false
				}
				if t := p.typ.Get(); structured(t) {
					_, ok := p.details.data(t, r.Data)
					return ok
				}
				return strings.TrimSpace(p.content.Get()) != ""
			},
			Submit: p.submit,
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				p.records.Refetch()
			},
			// A dialog clips what is taller than the window, as the fields of a LOC record are, or any on a phone with its keyboard up. The padding leaves room for the ring around a focused field.
			Fields: []core.Node{core.Scroll{TestID: "record-fields", Style: core.Style{FlexShrink: core.Shrink(1), Margin: core.All(-2)}, Children: []core.Node{core.VStack(core.Style{Gap: 12, Padding: core.All(2)},
				kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: types, Value: p.typ.Get, OnChange: p.typ.Set, Label: locales.Type(cx), Style: full, TestID: "record-type"}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					t := p.typ.Get()
					name := kit.TextField(locales.Name(cx), p.name, ui.Input{Placeholder: cmp.Or(names[t], "@"), TestID: "record-name"})
					if structured(t) {
						return core.Group{name, p.details.fields(cx, t, r)}
					}
					return core.Group{name, kit.TextField(locales.Content(cx), p.content, ui.Input{TestID: "record-content"})}
				}),
				core.Show{When: func() bool { return prioritized(p.typ.Get()) }, Then: func(cx *core.Scope) core.Node {
					return kit.TextField(locales.Priority(cx), p.priority, ui.Input{KeyboardType: core.KeyboardNumber, TestID: "record-priority"})
				}},
				kit.Field{Label: locales.Ttl(cx), Control: ui.Select[string]{Options: ttlOptions, Value: p.ttl.Get, OnChange: p.ttl.Set, Label: locales.Ttl(cx), Style: full, TestID: "record-ttl",
					// A proxied record always has Cloudflare's own time.
					Disabled: func() bool { return CanProxy(p.typ.Get()) && p.proxied.Get() }}},
				core.Show{When: func() bool { return CanProxy(p.typ.Get()) }, Then: func(cx *core.Scope) core.Node {
					return core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween}, core.Text{Content: locales.Proxy(cx), Style: ui.TypeBody},
						ui.Switch{Label: locales.Proxy(cx), Checked: p.proxied.Get, OnChange: p.proxied.Set, TestID: "record-proxied"})
				}},
				kit.TextField(locales.Comment(cx), p.comment, ui.Input{TestID: "record-comment"}),
			)}}}}
		if r.ID != "" {
			f.Danger = p.deleteButton(cx, r)
		}
		return f
	})
}

// readOnly shows a record that the dialog has no fields for, which can still be deleted.
func (p *page) readOnly(cx *core.Scope, r Record) core.Node {
	return kit.Info{Open: p.open, Title: r.Type + " " + p.short(r), Text: locales.ReadOnly(cx, r.Type), TestID: "record-info", Danger: p.deleteButton(cx, r),
		Children: []core.Node{ui.FormSection{Children: []core.Node{
			kit.Value(cx, locales.Name(cx), func() string { return r.Name }),
			kit.Value(cx, locales.Content(cx), func() string { return r.Content }),
		}}, kit.DashboardButton(cx, p.dashboard())}}
}

func (p *page) deleteButton(cx *core.Scope, r Record) core.Node {
	return ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "record-delete", OnPress: func() {
		p.open.Set(false)
		p.confirm.Ask(locales.DeleteTitle(p.cx), locales.DeleteText(p.cx, r.Type, r.Name), kit.DeleteLabel(p.cx),
			func(ctx context.Context) error { return p.client.Delete(ctx, p.ZoneID, r.ID) },
			func() {
				kit.Notify(p.cx, locales.Deleted(p.cx))
				p.records.Refetch()
			})
	}}
}

// submit reads the dialog's fields into the request that saves them.
func (p *page) submit() func(ctx context.Context) error {
	old := p.editing.GetUntracked()
	r := old
	r.Type = p.typ.GetUntracked()
	r.Comment = typed(p.comment.GetUntracked(), old.Comment)
	if structured(r.Type) {
		p.cx.Untrack(func() { r.Data, _ = p.details.data(r.Type, old.Data) })
	} else {
		r.Content, r.Data = typed(p.content.GetUntracked(), old.Content), nil
		if r.Type == "OPENPGPKEY" && r.Content != old.Content {
			r.Content = solid(r.Content)
		}
	}
	// Left alone, the name stays as it is: what the dialog shows of "www.example.com.example.com" reads as another one.
	if name := strings.TrimSpace(p.name.GetUntracked()); r.ID == "" || name != p.short(old) {
		r.Name = p.full(name)
	}
	r.TTL, _ = strconv.Atoi(p.ttl.GetUntracked())
	if prioritized(r.Type) {
		r.Priority, _ = input.Number(p.priority.GetUntracked())
	}
	r.Proxied = CanProxy(r.Type) && p.proxied.GetUntracked()
	if r.Proxied {
		r.TTL = Automatic
	}
	changed := locales.Changed(p.cx)
	return func(ctx context.Context) error {
		if r.ID == "" {
			_, err := p.client.Create(ctx, p.ZoneID, r)
			return err
		}
		_, err := p.client.Update(ctx, p.ZoneID, r.ID, func(now *Record) error {
			if !merge(now, old, r) {
				return errors.New(changed)
			}
			return nil
		})
		return err
	}
}

// typed is a field's text without the spaces around it, unless it is the one the record has: a TXT record may begin or end with a space.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// merge puts into now what the dialog changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Record, old, next Record) bool {
	// The type says what the rest means.
	return now.Type == old.Type && set(&now.Type, old.Type, next.Type) && set(&now.Name, old.Name, next.Name) && set(&now.Content, old.Content, next.Content) && set(&now.Data, old.Data, next.Data) && set(&now.TTL, old.TTL, next.TTL) &&
		set(&now.Priority, old.Priority, next.Priority) && set(&now.Proxied, old.Proxied, next.Proxied) && set(&now.Comment, old.Comment, next.Comment)
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// full is the whole name of what the dialog calls name.
func (p *page) full(name string) string {
	// DNS knows no case, and a dot at the end is the root's.
	name = strings.TrimSuffix(input.ASCII(input.Narrow(name)), ".")
	switch lower, zone := strings.ToLower(name), strings.ToLower(input.ASCII(p.ZoneName)); {
	case zone == "" || lower == zone || strings.HasSuffix(lower, "."+zone):
		return name
	case name == "@":
		return p.ZoneName
	}
	return name + "." + p.ZoneName
}

// maxZoneFile is the longest file Cloudflare imports.
const maxZoneFile = 32 << 20

func (p *page) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Scan(cx), Icon: lucide.ScanSearch, TestID: "open-scan", OnSelect: func() { p.nav.Push(routeScan) }},
		ui.MenuItem{Text: "DNSSEC", Icon: lucide.ShieldCheck, TestID: "open-dnssec", OnSelect: func() { p.nav.Push(routeDNSSEC) }},
		ui.MenuItem{Text: locales.Import(cx), Icon: lucide.Upload, Disabled: p.importing.Busy, TestID: "import", OnSelect: func() {
			p.cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
				if err != nil {
					kit.Fail(p.cx, err)
				}
				if len(files) == 0 {
					return
				}
				added, long := 0, errors.New(locales.ImportLong(p.cx))
				p.importing.Run(func(ctx context.Context) error {
					if files[0].Temporary {
						defer os.Remove(files[0].Path)
					}
					f, err := files[0].Open()
					if err != nil {
						return err
					}
					defer f.Close()
					text, err := io.ReadAll(io.LimitReader(f, maxZoneFile+1))
					if err != nil {
						return err
					}
					if len(text) > maxZoneFile {
						return long
					}
					if added, err = p.client.Import(ctx, p.ZoneID, string(text), false); err != nil {
						// The records may be there although the answer is not.
						p.cx.Post(p.records.Refetch)
					}
					return err
				}, func() {
					kit.Notify(p.cx, locales.Imported(p.cx, added))
					p.records.Refetch()
				})
			})
		}},
		ui.MenuItem{Text: locales.Export(cx), Icon: lucide.Download, TestID: "export", OnSelect: func() {
			text := ""
			p.task.Run(func(ctx context.Context) (err error) {
				text, err = p.client.Export(ctx, p.ZoneID)
				return err
			}, func() {
				p.cx.SaveFile(core.SaveOptions{Name: cmp.Or(p.ZoneName, p.ZoneID) + ".txt", Data: []byte(text)}, func(_ bool, _ string, err error) { kit.Fail(p.cx, err) })
			})
		}},
		kit.InDashboard(cx, p.dashboard()),
	)
}

// dashboard is the address of the zone's records in Cloudflare's dashboard.
func (p *page) dashboard() string { return kit.DashDNS.In(p.AccountID, p.ZoneName) }
