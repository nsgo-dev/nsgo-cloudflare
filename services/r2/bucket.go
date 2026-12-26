package r2

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	editorbase "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// settings is the state of a bucket's settings page.
type settings struct {
	*view
	bucket  Bucket
	about   *core.Resource[Bucket]
	dev     *core.Resource[DevDomain]
	domains *core.Resource[[]Domain]
	task    *kit.Task
	confirm *kit.Confirm
}

// resource loads something of the page's bucket.
func resource[T any](cx *core.Scope, load func(ctx context.Context) (T, error)) *core.Resource[T] {
	return core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) { return load(ctx) })
}

func (v *view) settingsPage(cx *core.Scope, b Bucket) base.NavPage {
	p := &settings{view: v, bucket: b, task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	usage := resource(cx, func(ctx context.Context) (Usage, error) { return v.client.Usage(ctx, v.AccountID, b.Ref) })
	p.about = resource(cx, func(ctx context.Context) (Bucket, error) { return v.client.Bucket(ctx, v.AccountID, b.Ref) })
	p.dev = resource(cx, func(ctx context.Context) (DevDomain, error) { return v.client.DevDomain(ctx, v.AccountID, b.Ref) })
	p.domains = resource(cx, func(ctx context.Context) ([]Domain, error) { return v.client.Domains(ctx, v.AccountID, b.Ref) })
	version := func() (int, bool) { return v.rules.Get(), true }
	cors := core.NewResource(cx, version, func(ctx context.Context, _ int, _ core.ResourceInfo) (Rules[CORSRule], error) {
		return v.client.CORS(ctx, v.AccountID, b.Ref)
	})
	lifecycle := core.NewResource(cx, version, func(ctx context.Context, _ int, _ core.ResourceInfo) (Rules[LifecycleRule], error) {
		return v.client.Lifecycle(ctx, v.AccountID, b.Ref)
	})
	locks := core.NewResource(cx, version, func(ctx context.Context, _ int, _ core.ResourceInfo) (Rules[LockRule], error) {
		return v.client.Locks(ctx, v.AccountID, b.Ref)
	})
	catalog := core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, b.Jurisdiction == "" }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Catalog, error) {
		return v.client.Catalog(ctx, v.AccountID, b.Name)
	})
	sippy, fetching := resource(cx, func(ctx context.Context) (Sippy, error) { return v.client.Sippy(ctx, v.AccountID, b.Ref) }), core.NewSignal(cx, false)
	locking := core.NewSignal(cx, false)
	told := p.newNotices(cx)
	adding := core.NewSignal(cx, false)
	accent := func(text, id string, press func()) core.Node {
		return ui.FormRow{Title: text, Variant: ui.FormRowAccent, OnPress: press, TestID: id}
	}
	edit := func(what, page string) core.Node {
		return ui.FormRow{Title: locales.EditJson(cx), Label: what + ": " + locales.EditJson(cx), Variant: ui.FormRowAccent, OnPress: func() { v.nav.Push(route{Page: page, Bucket: b}) }, TestID: "edit-" + page}
	}
	body := kit.Scroll(
		p.general(cx, usage),
		ui.FormSection{Title: locales.PublicAccess(cx), TestID: "access", Children: []core.Node{
			rows(cx, p.dev, p.devRow),
			rows(cx, p.domains, func(cx *core.Scope, get func() []Domain) core.Node {
				return core.Each(get, func(d Domain) string { return d.Name }, func(cx *core.Scope, d func() Domain, _ func() int) core.Node { return p.domainRow(cx, d) })
			}),
			accent(locales.AddDomain(cx), "add-domain", func() { adding.Set(true) }),
		}},
		ui.FormSection{Title: locales.S3Api(cx), TestID: "s3", Children: []core.Node{
			longRow(cx, locales.Endpoint(cx), Endpoint(v.AccountID, b.Jurisdiction), "endpoint"),
			accent(locales.AccessKeys(cx), "bucket-keys", func() { v.nav.Push(route{Page: pageKeys, Bucket: b}) }),
		}},
		ui.FormSection{Title: locales.Cors(cx), TestID: "cors", Children: []core.Node{
			rows(cx, cors, func(cx *core.Scope, get func() Rules[CORSRule]) core.Node {
				return ruleRows(cx, locales.NoCors(cx), func() []CORSRule { return get().Rules }, func(r CORSRule) core.Node {
					return ui.FormRow{Title: strings.Join(r.Allowed.Origins, ", "), Detail: corsText(cx, r)}
				})
			}),
			edit(locales.Cors(cx), pageCORS),
		}},
		ui.FormSection{Title: locales.Lifecycle(cx), TestID: "lifecycle", Children: []core.Node{
			rows(cx, lifecycle, func(cx *core.Scope, get func() Rules[LifecycleRule]) core.Node {
				return ruleRows(cx, locales.NoLifecycle(cx), func() []LifecycleRule { return get().Rules }, func(r LifecycleRule) core.Node {
					row := ui.FormRow{Title: r.ID, Detail: lifecycleText(cx, r)}
					if !r.Enabled {
						row.Control = ui.Badge{Text: locales.Off(cx)}
					}
					return row
				})
			}),
			edit(locales.Lifecycle(cx), pageLifecycle),
		}},
		p.lockSection(cx, locks, locking, edit(locales.Locks(cx), pageLocks)),
		told.section(cx),
		p.sippySection(cx, sippy, func() { fetching.Set(true) }),
		p.catalogSection(cx, catalog),
		ui.FormSection{TestID: "danger", Children: []core.Node{
			ui.FormRow{Title: locales.EmptyBucket(cx), Variant: ui.FormRowDanger, OnPress: p.empty, TestID: "empty-bucket"},
			ui.FormRow{Title: locales.DeleteBucket(cx), Variant: ui.FormRowDanger, OnPress: p.delete, TestID: "delete-bucket"},
		}},
	)
	loading := func() bool {
		return usage.Loading() || p.about.Loading() || p.dev.Loading() || p.domains.Loading() || cors.Loading() || lifecycle.Loading() || locks.Loading() || told.list.Loading() || sippy.Loading() || catalog.Loading()
	}
	return kit.Page{Title: locales.SettingsOf(cx, b.Name), Back: v.back, TestID: "settings-page", Body: core.Group{body, p.domainForm(cx, adding), p.lockForm(cx, locking, locks.Refetch), told.form(cx), p.sippyForm(cx, fetching, sippy), p.confirm},
		Actions: []core.Node{kit.Refresh(cx, loading, func() {
			usage.Refetch()
			p.about.Refetch()
			p.dev.Refetch()
			p.domains.Refetch()
			cors.Refetch()
			lifecycle.Refetch()
			locks.Refetch()
			told.list.Refetch()
			sippy.Refetch()
			catalog.Refetch()
		}), kit.DashboardMenu(cx, kit.DashBucketSettings.In(v.AccountID, cmp.Or(b.Jurisdiction, "default"), b.Name))}}.Screen(cx)
}

// rows is a part of a section that loads: a line of placeholder, a line with what went wrong, or what then builds.
func rows[T any](cx *core.Scope, r *core.Resource[T], then func(cx *core.Scope, get func() T) core.Node) core.Node {
	const (
		loading = iota
		failed
		ready
	)
	state := core.NewMemo(cx, func() int {
		if r.State() == core.ResourceErrored {
			return failed
		}
		if _, ok := r.Get(); ok {
			return ready
		}
		return loading
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch state.Get() {
		case failed:
			return ui.FormRow{TitleFunc: func() string {
				// A retry clears it before the row goes.
				if err := r.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}, TitleStyle: core.Style{Color: core.ColorDanger}, TestID: "row-failure",
				Control: ui.Button{Text: locales.TryAgain(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: r.Refetch, TestID: "row-retry"}}
		case ready:
			return then(cx, func() T { v, _ := r.Get(); return v })
		}
		return ui.FormRow{Leading: ui.Skeleton{Lines: 1, Style: core.Style{Width: core.Pt(180)}}, LeadingWidth: 180}
	})
}

// ruleRows is a row per rule, or one saying there are none.
func ruleRows[R any](cx *core.Scope, none string, get func() []R, row func(R) core.Node) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		var list core.Group
		for _, r := range get() {
			list = append(list, row(r))
		}
		if list == nil {
			return ui.FormRow{Title: none, TitleStyle: core.Style{Color: core.ColorTextMuted}}
		}
		return list
	})
}

func (p *settings) general(cx *core.Scope, usage *core.Resource[Usage]) core.Node {
	b := p.bucket
	return ui.FormSection{TestID: "general", Children: []core.Node{
		rows(cx, usage, func(cx *core.Scope, get func() Usage) core.Node {
			measured := func(text func(Usage) string) func() string {
				return func() string {
					if u := get(); !u.Measured.IsZero() {
						return text(u)
					}
					return locales.NotMeasured(cx)
				}
			}
			return core.Group{
				ui.FormRow{Title: locales.Objects(cx), Value: measured(func(u Usage) string { return kit.Count(cx, float64(u.Objects)) }), TestID: "usage-objects"},
				ui.FormRow{Title: locales.Size(cx), Value: measured(func(u Usage) string { return kit.Bytes(cx, float64(u.Size)) }), TestID: "usage-size"},
			}
		}),
		ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, b.Created) }},
		rows(cx, p.about, func(cx *core.Scope, about func() Bucket) core.Node {
			return core.Group{
				// The jurisdiction is a promise, the location a hint.
				ui.FormRow{Title: locales.Location(cx), TestID: "location", Value: func() string {
					place := locationName(cx, about().Location)
					if b.Jurisdiction == "" {
						return place
					}
					only := locales.OnlyIn(cx, jurisdictionName(cx, b.Jurisdiction))
					if place == "" {
						return only
					}
					return only + " · " + place
				}},
				ui.FormRow{Title: locales.StorageClass(cx), Detail: locales.StorageClassNote(cx), Control: ui.Select[string]{Options: classOptions(cx), Value: func() string { return about().StorageClass }, Disabled: p.task.Busy, Label: locales.StorageClass(cx), Style: core.Style{Width: core.Pt(160)}, TestID: "class",
					OnChange: func(to string) {
						if to == core.Untracked(cx, about).StorageClass {
							return
						}
						p.task.Run(func(ctx context.Context) error { return p.client.SetStorageClass(ctx, p.AccountID, b.Ref, to) }, func() {
							kit.Notify(p.cx, locales.Saved(p.cx))
							p.about.Refetch()
						})
					}}},
			}
		}),
	}}
}

func (p *settings) devRow(cx *core.Scope, get func() DevDomain) core.Node {
	set := func(on bool) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.client.SetDevDomain(ctx, p.AccountID, p.bucket.Ref, on)
			return err
		}
	}
	return ui.FormRow{Title: locales.DevAddress(cx), DetailFunc: func() string {
		if d := get(); d.Enabled {
			return "https://" + d.Domain
		}
		return ""
	}, Control: core.HStack(core.Style{Gap: 8, FlexShrink: core.NoShrink},
		core.Show{When: func() bool { return get().Enabled }, Then: func(cx *core.Scope) core.Node {
			return kit.Shared(cx, locales.DevAddress(cx), func() string { return "https://" + get().Domain })
		}},
		ui.Switch{Label: locales.DevAddress(cx), Checked: func() bool { return get().Enabled }, Disabled: p.task.Busy, TestID: "dev-switch", OnChange: func(on bool) {
			if !on {
				p.task.Run(set(false), p.dev.Refetch)
				return
			}
			p.confirm.Ask(locales.MakePublicTitle(p.cx, p.bucket.Name), locales.MakePublicText(p.cx), locales.MakePublic(p.cx), set(true), p.dev.Refetch)
		}},
	), TestID: "dev"}
}

func (p *settings) domainRow(cx *core.Scope, d func() Domain) core.Node {
	name := core.Untracked(cx, d).Name
	status := func() (string, ui.BadgeVariant) {
		d := d()
		both := []string{d.Ownership, d.SSL}
		switch {
		case slices.Contains(both, "blocked"):
			return locales.Blocked(cx), ui.BadgeDanger
		case slices.Contains(both, "error"), slices.Contains(both, "deactivated"):
			return locales.Problem(cx), ui.BadgeDanger
		case d.Ownership == "active" && d.SSL == "active":
			return locales.Active(cx), ui.BadgeSuccess
		}
		return locales.Pending(cx), ui.BadgeWarn
	}
	open, editing, more := core.NewSignal(cx, false), core.NewSignal(cx, false), locales.MoreFor(cx, name)
	menu := ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: more, TestID: "domain-menu",
		Trigger: ui.Button{Icon: lucide.Ellipsis, Label: more, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: []core.Node{
			ui.MenuItem{Text: locales.MinTls(cx), Icon: lucide.LockKeyhole, TestID: "domain-tls", OnSelect: func() { editing.Set(true) }},
			ui.MenuItem{Text: locales.Remove(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "domain-remove", OnSelect: func() {
				p.confirm.Ask(locales.RemoveDomainTitle(p.cx, name), locales.RemoveDomainText(p.cx), locales.Remove(p.cx),
					func(ctx context.Context) error { return p.client.RemoveDomain(ctx, p.AccountID, p.bucket.Ref, name) }, p.domains.Refetch)
			}},
		}}
	least := func() string {
		if v := d().MinTLS; v != "" {
			return locales.TlsFrom(cx, v)
		}
		return ""
	}
	return ui.FormRow{Title: name, DetailFunc: least, TestID: "domain-" + name, Control: core.HStack(core.Style{Gap: 8, FlexShrink: core.NoShrink},
		ui.Badge{Style: core.Style{AlignSelf: core.AlignCenter}, TextFunc: func() string { text, _ := status(); return text }, VariantFunc: func() ui.BadgeVariant { _, variant := status(); return variant }},
		menu,
		ui.Switch{Label: name, Checked: func() bool { return d().Enabled }, Disabled: p.task.Busy, TestID: "domain-switch", OnChange: func(on bool) {
			p.task.Run(func(ctx context.Context) error {
				return p.client.SetDomainEnabled(ctx, p.AccountID, p.bucket.Ref, name, on)
			}, p.domains.Refetch)
		}},
		p.tlsForm(cx, editing, d),
	)}
}

// tlsForm chooses the oldest version of TLS a domain is read with.
func (p *settings) tlsForm(cx *core.Scope, open *core.Signal[bool], d func() Domain) core.Node {
	least := core.NewSignal(cx, "")
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			least.Set(core.Untracked(cx, d).MinTLS)
		}
	})
	options := make([]ui.Option[string], len(TLSVersions))
	for i, v := range TLSVersions {
		options[i] = ui.Option[string]{Value: v, Label: "TLS " + v, TestID: "tls-" + v}
	}
	return kit.Form{Open: open, Title: core.Untracked(cx, d).Name, TestID: "tls-form", Reload: p.domains.Refetch, Done: p.domains.Refetch,
		Valid: func() bool { return least.Get() != "" && least.Get() != d().MinTLS },
		Submit: func() func(ctx context.Context) error {
			name, version := core.Untracked(cx, d).Name, least.GetUntracked()
			return func(ctx context.Context) error {
				return p.client.SetDomainTLS(ctx, p.AccountID, p.bucket.Ref, name, version)
			}
		},
		Fields: []core.Node{kit.Field{Label: locales.MinTls(cx), Control: ui.Select[string]{Options: options, Value: least.Get, OnChange: least.Set, Label: locales.MinTls(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "tls-version"}}}}
}

func (p *settings) domainForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	domain := core.NewSignal(cx, "")
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			domain.Set("")
		}
	})
	return kit.Form{Open: open, Title: locales.AddDomain(cx), Action: locales.Add(cx), TestID: "domain-form",
		Reload: p.domains.Refetch,
		Valid: func() bool {
			d := input.Host(domain.Get())
			return strings.Contains(strings.Trim(d, "."), ".") && !strings.ContainsAny(d, " :")
		},
		Submit: func() func(ctx context.Context) error {
			name, noZone := domain.GetUntracked(), locales.NoZone(cx)
			return func(ctx context.Context) error {
				err := p.client.AddDomain(ctx, p.AccountID, p.bucket.Ref, name, "")
				if errors.Is(err, ErrNoZone) {
					return errors.New(noZone)
				}
				return err
			}
		},
		Done:   p.domains.Refetch,
		Fields: []core.Node{kit.TextField(locales.Domain(cx), domain, ui.Input{Placeholder: "files.example.com", KeyboardType: core.KeyboardURL, AutoFocus: true, TestID: "domain-name"})}}
}

// empty has Cloudflare delete everything in the bucket.
func (p *settings) empty() {
	cx, b := p.cx, p.bucket
	work, done := p.deletion(p.confirm, b.Ref, locales.Emptying(cx, b.Name), func(ctx context.Context, c *Client) (Job, error) { return c.EmptyBucket(ctx, p.AccountID, b.Ref) }, nil)
	p.confirm.AskTyped(b.Name, locales.EmptyTitle(cx, b.Name), locales.EmptyText(cx), locales.Empty(cx), work, done)
}

func (p *settings) delete() {
	cx, b := p.cx, p.bucket
	p.confirm.AskTyped(b.Name, locales.DeleteBucketTitle(cx, b.Name), locales.DeleteBucketText(cx), kit.DeleteLabel(cx),
		func(ctx context.Context) error { return p.client.DeleteBucket(ctx, p.AccountID, b.Ref) }, func() {
			kit.Notify(cx, locales.BucketDeleted(cx, b.Name))
			p.buckets.Refetch()
			p.nav.PopToRoot()
		})
}

func corsText(cx *core.Scope, r CORSRule) string {
	parts := []string{strings.Join(r.Allowed.Methods, ", ")}
	if len(r.Allowed.Headers) > 0 {
		parts = append(parts, locales.CorsHeaders(cx, strings.Join(r.Allowed.Headers, ", ")))
	}
	if len(r.ExposeHeaders) > 0 {
		parts = append(parts, locales.CorsExposes(cx, strings.Join(r.ExposeHeaders, ", ")))
	}
	if r.MaxAgeSeconds > 0 {
		parts = append(parts, locales.CorsCached(cx, span(cx, time.Duration(r.MaxAgeSeconds)*time.Second)))
	}
	return strings.Join(parts, " · ")
}

func lifecycleText(cx *core.Scope, r LifecycleRule) string {
	var parts []string
	if r.Conditions.Prefix != "" {
		parts = append(parts, r.Conditions.Prefix)
	}
	if r.Delete != nil {
		parts = append(parts, locales.DeleteWhen(cx, when(cx, r.Delete.Condition)))
	}
	for _, t := range r.StorageClass {
		parts = append(parts, locales.MoveWhen(cx, className(cx, t.StorageClass), when(cx, t.Condition)))
	}
	if r.AbortUploads != nil {
		parts = append(parts, locales.AbortWhen(cx, when(cx, r.AbortUploads.Condition)))
	}
	return strings.Join(parts, " · ")
}

func when(cx *core.Scope, c Condition) string {
	if c.Type == "Date" {
		day, _, _ := strings.Cut(c.Date, "T")
		if t, err := time.Parse(time.DateOnly, day); err == nil {
			day = kit.Date(cx, t, "yMMMd")
		}
		return locales.OnDay(cx, day)
	}
	return locales.After(cx, span(cx, c.Age()))
}

// span writes a duration in the largest unit that keeps it whole.
func span(cx *core.Scope, d time.Duration) string {
	unit, size := "second", time.Second
	switch {
	case d%(24*time.Hour) == 0 && d > 0:
		unit, size = "day", 24*time.Hour
	case d%time.Hour == 0 && d > 0:
		unit, size = "hour", time.Hour
	case d%time.Minute == 0 && d > 0:
		unit, size = "minute", time.Minute
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(d/size), unit, i18n.LongWidth)
}

// New rules start from these: valid ones, the lifecycle's switched off since it deletes, and the lock's since it stops others from it.
const (
	corsTemplate      = `{"allowed": {"origins": ["https://example.com"], "methods": ["GET"]}}`
	lifecycleTemplate = `{"id": "New rule", "enabled": false, "conditions": {"prefix": "tmp/"}, "deleteObjectsTransition": {"condition": {"type": "Age", "maxAge": 2592000}}}`
	lockTemplate      = `{"id": "New rule", "enabled": false, "prefix": "legal/", "condition": {"type": "Age", "maxAgeSeconds": 2592000}}`
)

// templateID is what the templates call their rule.
const templateID = "New rule"

// fresh is a new rule from template. The id a template has must be the rule's own, so a number follows it when one of list has it already.
func fresh(template string, list []json.RawMessage) json.RawMessage {
	taken := map[string]bool{}
	for _, rule := range list {
		var r struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rule, &r)
		taken[r.ID] = true
	}
	id := templateID
	for n := 2; taken[id]; n++ {
		id = templateID + " " + strconv.Itoa(n)
	}
	return json.RawMessage(strings.Replace(template, strconv.Quote(templateID), strconv.Quote(id), 1))
}

// rulesPage edits a bucket's CORS, lifecycle or lock rules as JSON.
func (v *view) rulesPage(cx *core.Scope, r route) base.NavPage {
	b := r.Bucket.Ref
	title, template := locales.Cors(cx), corsTemplate
	load := func(ctx context.Context) (string, error) {
		rules, err := v.client.CORS(ctx, v.AccountID, b)
		return rules.JSON, err
	}
	save := (*Client).SetCORS
	switch r.Page {
	case pageLocks:
		title, template, save = locales.Locks(cx), lockTemplate, (*Client).SetLocks
		load = func(ctx context.Context) (string, error) {
			rules, err := v.client.Locks(ctx, v.AccountID, b)
			return rules.JSON, err
		}
	case pageLifecycle:
		title, template, save = locales.Lifecycle(cx), lifecycleTemplate, (*Client).SetLifecycle
		load = func(ctx context.Context) (string, error) {
			rules, err := v.client.Lifecycle(ctx, v.AccountID, b)
			return rules.JSON, err
		}
	}
	saved, task, confirm := resource(cx, load), kit.NewTask(cx), kit.NewConfirm(cx)
	original := func() string { s, _ := saved.Get(); return s }
	text := core.NewLinkedSignal(cx, original)
	type flaw struct {
		text string
		// at is where the JSON breaks off, when it does.
		at     editorbase.Position
		syntax bool
	}
	problem := core.NewMemo(cx, func() flaw {
		if _, ok := saved.Get(); !ok {
			return flaw{}
		}
		body := text.Get()
		_, _, err := rulesBody(body)
		if e, ok := errors.AsType[*json.SyntaxError](err); ok {
			before := body[:min(max(int(e.Offset)-1, 0), len(body))]
			line := strings.Count(before, "\n")
			column := utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:])
			return flaw{text: locales.BadJson(cx, line+1, e.Error()), at: editorbase.Position{Line: line, Column: column}, syntax: true}
		}
		if err != nil {
			return flaw{text: locales.NotRules(cx)}
		}
		return flaw{}
	})
	dirty := func() bool { return text.Get() != original() }
	put := func() {
		body, before, changed := text.GetUntracked(), core.Untracked(cx, original), false
		write, written := v.pastCatalog(confirm, b, func(ctx context.Context, c *Client) error { return save(c, ctx, v.AccountID, b, body) }, func() {
			kit.Notify(v.cx, locales.Saved(v.cx))
			bump(v.rules)
			v.back()
		})
		// A write replaces every rule, so those another program saved since the page opened are asked about.
		send := func(ctx context.Context) error {
			now, err := load(ctx)
			if err != nil {
				return err
			}
			if changed = !sameJSON(now, before); changed {
				return nil
			}
			return write(ctx)
		}
		done := func() {
			if !changed {
				written()
				return
			}
			confirm.Ask(locales.RulesChangedTitle(cx), locales.RulesChangedText(cx), locales.Replace(cx), write, written)
		}
		if r.Page == pageLifecycle && deletesMore(before, body) {
			confirm.Ask(locales.RulesDeleteTitle(cx), locales.RulesDeleteText(cx), kit.SaveLabel(cx), send, done)
			return
		}
		task.RunQuiet(send, done)
	}
	add := func() {
		var list []json.RawMessage
		if json.Unmarshal([]byte(text.GetUntracked()), &list) != nil {
			return
		}
		out, err := json.MarshalIndent(append(list, fresh(template, list)), "", "  ")
		if err == nil {
			text.Set(string(out))
		}
	}
	isList := core.NewMemo(cx, func() bool { return problem.Get().text == "" && strings.HasPrefix(strings.TrimSpace(text.Get()), "[") })
	out := func() {
		unsure := task.Unsure()
		v.back()
		if unsure {
			// Cloudflare may have saved them all the same.
			bump(v.rules)
		}
	}
	back := func() {
		if !core.Untracked(cx, dirty) {
			out()
			return
		}
		confirm.Ask(locales.DiscardTitle(cx), locales.CannotUndo(cx), locales.Discard(cx), func(context.Context) error { return nil }, out)
	}
	body := kit.Async[string]{Resource: saved, Then: func(cx *core.Scope, _ func() string) core.Node {
		return core.VStack(ui.FillRest,
			editor.Editor{Value: text.Get, OnChange: text.Set, Language: "json", Label: title, SoftWrap: true, TestID: "rules-json", Style: ui.FillRest, Diagnostics: func() []editorbase.Diagnostic {
				p := problem.Get()
				if !p.syntax {
					return nil
				}
				end := p.at
				end.Column++
				return []editorbase.Diagnostic{{Range: editorbase.Range{Start: p.at, End: end}, Severity: editorbase.SeverityError, Message: p.text}}
			}},
			core.Show{When: func() bool { return problem.Get().text != "" || task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Padding: core.Symmetric(8, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
					core.Text{Role: core.RoleAlert, TestID: "rules-error", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), ContentFunc: func() string {
						if p := problem.Get(); p.text != "" {
							return p.text
						}
						if err := task.Err(); err != nil {
							return kit.Explain(cx, err)
						}
						return ""
					}}}}
			}})
	}}
	return kit.Page{Title: title, Back: back, Unsaved: dirty, TestID: "rules-page", Body: core.Group{body, confirm}, Actions: []core.Node{
		ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, OnPress: add, Disabled: func() bool { return !isList.Get() }, TestID: "add-rule"},
		ui.Button{Text: kit.SaveLabel(cx), OnPress: put, Busy: task.Busy, Disabled: func() bool { return problem.Get().text != "" || !dirty() }, TestID: "save-rules"},
	}}.Screen(cx)
}

// sameJSON reports whether a and b hold the same, however they are written.
func sameJSON(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

// deletesMore reports whether after has a rule that deletes objects and is on, and before had not.
func deletesMore(before, after string) bool {
	deleting := func(text string) []string {
		body, _, err := rulesBody(text)
		if err != nil {
			return nil
		}
		var rules struct{ Rules []LifecycleRule }
		_ = json.Unmarshal(body, &rules)
		var out []string
		for _, r := range rules.Rules {
			if r.Enabled && r.Delete != nil {
				c := r.Delete.Condition
				key, _ := json.Marshal([]any{r.Conditions.Prefix, c.Type, c.MaxAge, c.Date})
				out = append(out, string(key))
			}
		}
		return out
	}
	old := deleting(before)
	return slices.ContainsFunc(deleting(after), func(rule string) bool { return !slices.Contains(old, rule) })
}
