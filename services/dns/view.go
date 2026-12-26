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
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists a zone's records and edits them, and has pages for the queries it got, its DNSSEC, its DNS settings and the records it has at another provider. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName names an exported file, and shortens the records' names to what comes before it.
	ZoneName string
	// Scan opens the page that looks for the records the domain has at its present DNS provider, over the zone's, as right after the zone was added.
	Scan bool
	// Free leaves out what a zone on the free plan does not have: tags, and flattening single records.
	Free bool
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
	routeQueries
	routeSettings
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
	// picked are the IDs of the records to change or delete together, and bulk the form that changes them.
	picked *core.Signal[map[string]bool]
	bulk   *bulkForm
	// The dialog that imports a file has what is in it.
	importOpen, importProxied *core.Signal[bool]
	file                      *core.Signal[zoneFile]

	// The dialog edits a copy of editing, whose ID is empty for a new record.
	open                                       *core.Signal[bool]
	editing                                    *core.Signal[Record]
	typ, name, content, ttl, priority, comment *core.Signal[string]
	details                                    details
	proxied, flatten                           *core.Signal[bool]
	// family is which addresses a proxied record answers with, one of the families.
	family *core.Signal[string]
	tags   *kit.Tags
}

// zoneFile is a picked file.
type zoneFile struct{ name, text string }

const (
	bothFamilies = ""
	onlyIPv4     = "4"
	onlyIPv6     = "6"
)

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
		open: core.NewSignal(cx, false), editing: core.NewSignalFunc(cx, Record{}, nil), typ: core.NewSignal(cx, "A"), name: core.NewSignal(cx, ""), content: core.NewSignal(cx, ""),
		ttl: core.NewSignal(cx, ""), priority: core.NewSignal(cx, ""), comment: core.NewSignal(cx, ""), details: newDetails(cx), proxied: core.NewSignal(cx, true), flatten: core.NewSignal(cx, false), family: core.NewSignal(cx, bothFamilies), tags: kit.NewTags(cx, nil, cleanTags),
		picked: core.NewSignalFunc(cx, map[string]bool{}, nil), bulk: newBulkForm(cx), importOpen: core.NewSignal(cx, false), importProxied: core.NewSignal(cx, false), file: core.NewSignal(cx, zoneFile{})}
	p.records = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Record, error) {
		return client.List(ctx, v.ZoneID)
	})
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		back := func() { p.nav.Pop(1) }
		switch r {
		case routeDNSSEC:
			return p.dnssec(cx, back).Screen(cx)
		case routeScan:
			return p.scan(cx, back).Screen(cx)
		case routeQueries:
			return p.queries(cx, back).Screen(cx)
		case routeSettings:
			return p.settings(cx, back).Screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx).Screen(cx)
	})
}

// list is the first page.
func (p *page) list(cx *core.Scope) kit.Page {
	kit.Steady(cx, func() bool { return len(p.chosen()) > 0 })
	add := func() core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: func() { p.edit(Record{Type: "A", TTL: Automatic, Proxied: true}) }, TestID: "add"})
	}
	table := kit.Async[[]Record]{Resource: p.records, IsEmpty: func(l []Record) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Globe, Title: locales.None(cx), TestID: "empty", Action: ui.Button{Text: locales.Scan(cx), Variant: ui.ButtonSecondary, TestID: "scan-empty", OnPress: func() { p.nav.Push(routeScan) }}},
		Then:  func(cx *core.Scope, get func() []Record) core.Node { return p.table(cx, get) }}
	return kit.Page{Title: locales.Title(cx), TestID: "dns", Body: core.Group{table, p.form(cx), p.bulkEdit(cx), p.importForm(cx), p.confirm},
		Actions: []core.Node{kit.Refresh(cx, p.records.Loading, p.records.Refetch), p.menu(cx), add()}}
}

// shown are the records that match the filters.
func (p *page) shown() []Record {
	q, kind := p.query.Get(), p.kind.Get()
	records, _ := p.records.Get()
	m := kit.NewMatcher(q)
	if m.Empty() && kind == "" {
		return records
	}
	// Cloudflare gives the names in Punycode.
	mASCII := kit.NewMatcher(input.ASCII(q))
	sameASCII := mASCII == m
	return kit.FilterFunc(records, func(r Record) bool {
		if kind != "" && r.Type != kind {
			return false
		}
		if m.Empty() {
			return true
		}
		return m.MatchOne(r.Name) || m.MatchOne(r.Content) || m.MatchOne(r.Comment) || m.MatchSlice(r.Tags) || (!sameASCII && (mASCII.MatchOne(r.Name) || mASCII.MatchOne(r.Content)))
	})
}

// table is a list of them.
func (p *page) table(cx *core.Scope, get func() []Record) core.Node {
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
	filters := func(cx *core.Scope) core.Node {
		return kit.Bar(kit.Search(cx, p.query, locales.Filter(cx)),
			ui.Select[string]{OptionsFunc: types, Value: p.kind.Get, OnChange: p.kind.Set, Label: locales.Type(cx), Style: core.Style{Width: core.Pt(120)}, TestID: "type-filter"})
	}
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return len(p.chosen()) > 0 }, Then: func(cx *core.Scope) core.Node { return p.selection(cx, p.shown) }, Else: filters},
		checked{table: kit.Table[Record]{TestID: "record", Label: locales.Title(cx), Rows: p.shown, Key: func(r Record) string { return r.ID }, OnOpen: p.edit,
			Name: func(r Record) string { return r.Name },
			Acts: func(r Record) []kit.Act {
				return []kit.Act{kit.Picking(cx, p.picked.Get()[r.ID], func(on bool) { p.pick(on, r) })}
			},
			Empty:   kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: p.columns(cx)}, on: func(r Record) bool { return p.picked.Get()[r.ID] }, change: func(on bool, r Record) { p.pick(on, r) }},
	)
}

// columns are what a table of records shows.
func (p *page) columns(cx *core.Scope) []kit.Column[Record] {
	return []kit.Column[Record]{
		{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(p.short), Text: p.short},
		{Title: locales.Type(cx), Width: 64, Compare: kit.ByText(func(r Record) string { return r.Type }), Text: func(r Record) string { return r.Type }},
		{Title: locales.Content(cx), Flex: 3, Mono: true, Compare: kit.ByText(func(r Record) string { return r.Content }), Text: func(r Record) string { return r.Content }},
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
	p.flatten.Set(r.Flatten)
	switch {
	case r.IPv4Only:
		p.family.Set(onlyIPv4)
	case r.IPv6Only:
		p.family.Set(onlyIPv6)
	default:
		p.family.Set(bothFamilies)
	}
	p.tags.Set(r.Tags)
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
		var saved Record
		f := kit.Form{Open: p.open, Title: title, TestID: "record-form",
			Reload: p.records.Refetch,
			Valid: func() bool {
				if tags := p.tags.Get(); len(tags) > maxTags || slices.ContainsFunc(tags, badTag) {
					return false
				}
				if _, ok := input.Number(p.priority.Get()); prioritized(p.typ.Get()) && !ok || strings.TrimSpace(p.name.Get()) == "" {
					return false
				}
				if t := p.typ.Get(); structured(t) {
					_, ok := p.details.data(t, r.Data)
					return ok
				}
				return strings.TrimSpace(p.content.Get()) != ""
			},
			Submit: func() func(ctx context.Context) error {
				send := p.submit()
				return func(ctx context.Context) (err error) { saved, err = send(ctx); return err }
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				kit.Put(p.cx, p.records, saved, func(r Record) string { return r.ID })
				p.records.Refetch()
			},
			Fields: []core.Node{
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
				core.Show{When: func() bool { return p.canFlatten(r) }, Then: func(cx *core.Scope) core.Node {
					return core.HStack(core.Style{JustifyContent: core.JustifySpaceBetween, Gap: 12}, core.Text{Content: locales.Flatten(cx), Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1)})},
						ui.Switch{Label: locales.Flatten(cx), Checked: p.flatten.Get, OnChange: p.flatten.Set, TestID: "record-flatten"})
				}},
				core.Show{When: func() bool { return CanProxy(p.typ.Get()) && p.proxied.Get() }, Then: func(cx *core.Scope) core.Node {
					families := []ui.Option[string]{{Value: bothFamilies, Label: locales.BothFamilies(cx)}, {Value: onlyIPv4, Label: locales.OnlyIpv4(cx)}, {Value: onlyIPv6, Label: locales.OnlyIpv6(cx)}}
					return kit.Field{Label: locales.Answers(cx), Control: ui.Select[string]{Options: families, Value: p.family.Get, OnChange: p.family.Set, Label: locales.Answers(cx), Style: full, TestID: "record-family"}}
				}},
				kit.TextField(locales.Comment(cx), p.comment, ui.Input{TestID: "record-comment"}),
				p.tagField(cx, r),
			}}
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
func (p *page) submit() func(ctx context.Context) (Record, error) {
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
	// What the dialog does not offer now stays as it is, but for a setting of another type of record.
	if core.Untracked(p.cx, func() bool { return p.canFlatten(old) }) {
		r.Flatten = p.flatten.GetUntracked()
	} else if r.Type != "CNAME" {
		r.Flatten = false
	}
	if r.Proxied {
		r.IPv4Only, r.IPv6Only = p.family.GetUntracked() == onlyIPv4, p.family.GetUntracked() == onlyIPv6
	}
	r.Tags = core.Untracked(p.cx, p.tags.Get)
	changed := locales.Changed(p.cx)
	return func(ctx context.Context) (Record, error) {
		if r.ID == "" {
			return p.client.Create(ctx, p.ZoneID, r)
		}
		return p.client.Update(ctx, p.ZoneID, r.ID, func(now *Record) error {
			if !merge(now, old, r) {
				return errors.New(changed)
			}
			return nil
		})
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
		set(&now.Priority, old.Priority, next.Priority) && set(&now.Proxied, old.Proxied, next.Proxied) && set(&now.Comment, old.Comment, next.Comment) &&
		set(&now.Flatten, old.Flatten, next.Flatten) && set(&now.IPv4Only, old.IPv4Only, next.IPv4Only) && set(&now.IPv6Only, old.IPv6Only, next.IPv6Only) && setTags(&now.Tags, old.Tags, next.Tags)
}

// setTags is set for tags, which are compared whole: two people who tag the same record see each other's.
func setTags(now *[]string, old, next []string) bool {
	if sameTags(next, old) || sameTags(next, *now) {
		return true
	}
	if !sameTags(*now, old) {
		return false
	}
	*now = next
	return true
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
const maxZoneFile = 256 << 10

func (p *page) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Scan(cx), Icon: lucide.ScanSearch, TestID: "open-scan", OnSelect: func() { p.nav.Push(routeScan) }},
		ui.MenuItem{Text: "DNSSEC", Icon: lucide.ShieldCheck, TestID: "open-dnssec", OnSelect: func() { p.nav.Push(routeDNSSEC) }},
		ui.MenuItem{Text: locales.Queries(cx), Icon: lucide.ChartColumn, TestID: "open-queries", OnSelect: func() { p.nav.Push(routeQueries) }},
		ui.MenuItem{Text: locales.Settings(cx), Icon: lucide.Settings, TestID: "open-settings", OnSelect: func() { p.nav.Push(routeSettings) }},
		ui.MenuItem{Text: locales.Import(cx), Icon: lucide.Upload, Disabled: p.importing.Busy, TestID: "import", OnSelect: func() {
			p.cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
				if err != nil {
					kit.Fail(p.cx, err)
				}
				if len(files) == 0 {
					return
				}
				text, long := "", errors.New(locales.ImportLong(p.cx))
				p.importing.Run(func(context.Context) error {
					if files[0].Temporary {
						defer os.Remove(files[0].Path)
					}
					f, err := files[0].Open()
					if err != nil {
						return err
					}
					defer f.Close()
					read, err := io.ReadAll(io.LimitReader(f, maxZoneFile+1))
					if err != nil {
						return err
					}
					if len(read) > maxZoneFile {
						return long
					}
					text = string(read)
					return nil
				}, func() {
					p.file.Set(zoneFile{files[0].Name, text})
					p.importProxied.Set(false)
					p.importOpen.Set(true)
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
		kit.ExportItem(cx, "dns-"+cmp.Or(p.ZoneName, p.ZoneID), p.records, []string{"name", "type", "content", "priority", "ttl", "proxied", "comment", "tags", "modified", "id"}, p.shown, func(r Record) []string {
			ttl, priority := "auto", ""
			if r.TTL != Automatic {
				ttl = strconv.Itoa(r.TTL)
			}
			if prioritized(r.Type) {
				priority = strconv.Itoa(r.Priority)
			}
			return []string{r.Name, r.Type, r.Content, priority, ttl, strconv.FormatBool(r.Proxied), r.Comment, strings.Join(r.Tags, " "), sheet.Time(r.Modified), r.ID}
		}),
		kit.InDashboard(cx, p.dashboard()),
	)
}

// importForm sends the picked file, once it is said whether the records in it are proxied.
func (p *page) importForm(cx *core.Scope) core.Node {
	added := 0
	cx.Effect(func() {
		if !p.importOpen.Get() {
			// The dialog still names it as it goes.
			p.file.Set(zoneFile{name: p.file.GetUntracked().name})
		}
	})
	return kit.Form{Open: p.importOpen, Title: locales.ImportTitle(cx), Action: locales.ImportShort(cx), TestID: "import-form", Reload: p.records.Refetch,
		Submit: func() func(ctx context.Context) error {
			text, proxied := p.file.GetUntracked().text, p.importProxied.GetUntracked()
			return func(ctx context.Context) (err error) {
				added, err = p.client.Import(ctx, p.ZoneID, text, proxied)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.Imported(p.cx, added))
			p.records.Refetch()
		},
		Fields: []core.Node{ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.File(cx), Value: func() string { return p.file.Get().name }},
			ui.FormRow{Title: locales.ImportProxy(cx), Detail: locales.ImportProxyDetail(cx), Control: ui.Switch{Label: locales.ImportProxy(cx), Checked: p.importProxied.Get, OnChange: p.importProxied.Set, TestID: "import-proxied"}},
		}}}}
}

// dashboard is the address of the zone's records in Cloudflare's dashboard.
func (p *page) dashboard() string { return kit.DashDNS.In(p.AccountID, p.ZoneName) }
