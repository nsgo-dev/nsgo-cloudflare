package r2

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's buckets, browses and changes the objects in them, edits their settings, and makes keys for the S3 API. It fills what holds it. Uploads and downloads go on while it shows other pages, and stop when it goes.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the bucket of this name, which "eu/" or another jurisdiction and a slash go before for a bucket held to it, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The kinds of pages a route leads to.
const (
	pageBuckets    = ""
	pageObjects    = "objects"
	pageSettings   = "settings"
	pageCORS       = "cors"
	pageLifecycle  = "lifecycle"
	pageLocks      = "locks"
	pageKeys       = "keys"
	pageCatalog    = "catalog"
	pageMigrations = "migrations"
	pageMigration  = "migration"
)

type route struct {
	Page string
	// Bucket is what the page is about. The page of keys may come without one.
	Bucket Bucket
	// Prefix is the folder an objects page shows.
	Prefix string
	// Namespace is what a page of the bucket's catalog shows, as joinNamespace writes it.
	Namespace string
	// Migration is what its own page shows until that is loaded.
	Migration Migration
}

func (r route) same(o route) bool {
	return r.Page == o.Page && r.Bucket.Ref == o.Bucket.Ref && r.Prefix == o.Prefix && r.Namespace == o.Namespace && r.Migration.ID == o.Migration.ID
}

// view is what the pages share.
type view struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	buckets *core.Resource[[]Bucket]
	files   *transfers
	// objects, rules and migrations count the app's own changes, for the pages that show them to load again.
	objects, rules, migrations *core.Signal[int]
	// s3 is the key the last link was signed with, for the next one. It is kept nowhere else.
	s3 S3Key
	// made is a new key while the dialog with its secret shows, which revealing says.
	made      *core.Signal[issued]
	revealing *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &view{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), objects: core.NewSignal(cx, 0), rules: core.NewSignal(cx, 0), migrations: core.NewSignal(cx, 0),
		made: core.NewSignalFunc(cx, issued{}, nil), revealing: core.NewSignal(cx, false)}
	p.buckets = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Bucket, error) {
		return p.client.Buckets(ctx, v.AccountID)
	})
	p.files = newTransfers(cx, p.client, func() { bump(p.objects) })
	kit.Hold(cx, p.revealing.Get)
	p.takeDrops()
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.buckets, func(b Bucket) route { return route{Page: pageObjects, Bucket: b} }), func(r route) kit.Item { return kit.Item{ID: r.Bucket.key(), Name: r.Bucket.Name} })
	pages := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, depth func() int) base.NavPage {
		switch r.Page {
		case pageObjects:
			return p.objectsPage(cx, r)
		case pageSettings:
			return p.settingsPage(cx, r.Bucket)
		case pageCORS, pageLifecycle, pageLocks:
			return p.rulesPage(cx, r)
		case pageKeys:
			return p.keysPage(cx, r.Bucket.Ref)
		case pageCatalog:
			return p.catalogPage(cx, r)
		case pageMigrations:
			return p.migrationsPage(cx)
		case pageMigration:
			return p.migrationPage(cx, r.Migration, func() bool { return depth() == p.nav.Depth() })
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.bucketsPage(cx)
	})
	return core.VStack(ui.FillRest, pages, p.files, p.issuedDialog(cx))
}

// key tells the bucket from the others of its account, as View.Item takes it.
func (r Ref) key() string { return strings.TrimPrefix(r.Jurisdiction+"/"+r.Name, "/") }

func bump(s *core.Signal[int]) { s.Update(func(n int) int { return n + 1 }) }

// back pops the page on top.
func (v *view) back() { v.nav.Pop(1) }

// open shows a folder of a bucket over the folders it is in, so that going back walks up.
func (v *view) open(b Bucket, prefix string) {
	routes := []route{{}, {Page: pageObjects, Bucket: b}}
	for i, c := range prefix {
		if string(c) == Delimiter {
			routes = append(routes, route{Page: pageObjects, Bucket: b, Prefix: prefix[:i+1]})
		}
	}
	v.nav.SetRoutesKeeping(route.same, routes...)
}

func (v *view) bucketsPage(cx *core.Scope) base.NavPage {
	open, more := core.NewSignal(cx, false), core.NewSignal(cx, false)
	add := func() core.Node {
		return kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, OnPress: func() { open.Set(true) }, TestID: "add"})
	}
	query := core.NewSignal(cx, "")
	shown := func() []Bucket {
		buckets, _ := v.buckets.Get()
		return kit.Filter(buckets, query.Get(), func(m kit.Matcher, b Bucket) bool {
			return m.Match(b.Name, jurisdictionName(cx, b.Jurisdiction))
		})
	}
	export := kit.ExportItem(cx, "r2-buckets", v.buckets, []string{"name", "jurisdiction", "created"}, shown, func(b Bucket) []string {
		return []string{b.Name, cmp.Or(b.Jurisdiction, "default"), sheet.Time(b.Created)}
	})
	list := kit.Async[[]Bucket]{Resource: v.buckets, IsEmpty: func(l []Bucket) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Cylinder, Title: locales.NoBuckets(cx), TestID: "empty"},
		Then:  func(cx *core.Scope, _ func() []Bucket) core.Node { return v.bucketsTable(cx, query, shown) }}
	return kit.Page{Title: locales.Title(cx), TestID: "r2", Body: core.Group{list, v.createForm(cx, open)},
		Actions: []core.Node{kit.Refresh(cx, v.buckets.Loading, v.buckets.Refetch), kit.More(more, locales.More(cx), ui.MenuItem{Text: locales.AccessKeys(cx), Icon: lucide.KeyRound, TestID: "access-keys", OnSelect: func() { v.nav.Push(route{Page: pageKeys}) }},
			ui.MenuItem{Text: locales.Migrations(cx), Icon: lucide.FolderInput, TestID: "migrations", OnSelect: func() { v.nav.Push(route{Page: pageMigrations}) }}, export, kit.InDashboard(cx, kit.DashR2.In(v.AccountID))), add()}}.Screen(cx)
}

func (v *view) bucketsTable(cx *core.Scope, query *core.Signal[string], shown func() []Bucket) core.Node {
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, query, locales.SearchBuckets(cx))),
		kit.Table[Bucket]{TestID: "bucket", Label: locales.Title(cx), Rows: shown,
			Key:    func(b Bucket) string { return b.key() },
			OnOpen: func(b Bucket) { v.open(b, "") },
			Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoBucketMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Bucket]{
				{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(b Bucket) string { return b.Name }), Text: func(b Bucket) string { return b.Name }},
				{Title: locales.Jurisdiction(cx), Flex: 2, Text: func(b Bucket) string { return jurisdictionName(cx, b.Jurisdiction) }},
				{Title: locales.Created(cx), Width: 110, Trailing: true, Compare: kit.ByTime(func(b Bucket) time.Time { return b.Created }), Text: func(b Bucket) string { return kit.Ago(cx, b.Created) }},
			}},
	)
}

func locationName(cx *core.Scope, code string) string {
	switch code {
	case "wnam":
		return locales.Wnam(cx)
	case "enam":
		return locales.Enam(cx)
	case "weur":
		return locales.Weur(cx)
	case "eeur":
		return locales.Eeur(cx)
	case "apac":
		return locales.Apac(cx)
	case "oc":
		return locales.Oc(cx)
	}
	return code
}

func jurisdictionName(cx *core.Scope, code string) string {
	switch code {
	case "eu":
		return locales.Eu(cx)
	case "us":
		return locales.Us(cx)
	case "fedramp":
		return "FedRAMP"
	case "fedramp-high":
		return "FedRAMP High"
	}
	return code
}

func className(cx *core.Scope, class string) string {
	switch class {
	case Standard:
		return locales.Standard(cx)
	case InfrequentAccess:
		return locales.InfrequentAccess(cx)
	}
	return class
}

func classOptions(cx *core.Scope) []ui.Option[string] {
	return []ui.Option[string]{{Value: Standard, Label: className(cx, Standard)}, {Value: InfrequentAccess, Label: className(cx, InfrequentAccess)}}
}

func (v *view) createForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, location, jurisdiction, class := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, Standard)
	core.Watch(cx, open.Get, func(o bool) {
		if o {
			name.Set("")
			location.Set("")
			jurisdiction.Set("")
			class.Set(Standard)
		}
	})
	locations, jurisdictions := []ui.Option[string]{{Label: locales.Automatic(cx)}}, []ui.Option[string]{{Label: locales.NoJurisdiction(cx)}}
	for _, l := range Locations {
		locations = append(locations, ui.Option[string]{Value: l, Label: locationName(cx, l)})
	}
	for _, j := range Jurisdictions {
		jurisdictions = append(jurisdictions, ui.Option[string]{Value: j, Label: jurisdictionName(cx, j)})
	}
	pick := func(label, id string, value *core.Signal[string], options []ui.Option[string], disabled func() bool) core.Node {
		return kit.Field{Label: label, Control: ui.Select[string]{Options: options, Value: value.Get, OnChange: value.Set, Disabled: disabled, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: id}}
	}
	var made Bucket
	return kit.Form{Open: open, Title: locales.CreateTitle(cx), Action: locales.Create(cx), TestID: "bucket-form",
		Valid: func() bool { return ValidBucketName(strings.TrimSpace(name.Get())) },
		Submit: func() func(ctx context.Context) error {
			b := NewBucket{Ref: Ref{Name: strings.TrimSpace(name.GetUntracked()), Jurisdiction: jurisdiction.GetUntracked()}, Location: location.GetUntracked(), StorageClass: class.GetUntracked()}
			if b.Jurisdiction != "" {
				b.Location = ""
			}
			return func(ctx context.Context) (err error) {
				if made, err = v.client.CreateBucket(ctx, v.AccountID, b); err != nil {
					// The bucket may be there all the same, when only the answer was lost.
					v.cx.Post(v.buckets.Refetch)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(v.cx, locales.CreatedBucket(v.cx, made.Name))
			v.buckets.Refetch()
			v.open(made, "")
		},
		Fields: []core.Node{
			core.VStack(core.Style{Gap: 6}, kit.TextField(locales.Name(cx), name, ui.Input{Placeholder: "my-bucket", AutoFocus: true, TestID: "bucket-name"}),
				core.Text{Content: locales.NameRule(cx), TestID: "bucket-name-rule", StyleFunc: func() core.Style {
					color := core.ColorTextMuted
					if n := strings.TrimSpace(name.Get()); n != "" && !ValidBucketName(n) {
						color = core.ColorDanger
					}
					return ui.TypeCaption.Merge(core.Style{Color: color})
				}}),
			pick(locales.Jurisdiction(cx), "bucket-jurisdiction", jurisdiction, jurisdictions, nil),
			// A jurisdiction already says where.
			pick(locales.Location(cx), "bucket-location", location, locations, func() bool { return jurisdiction.Get() != "" }),
			pick(locales.StorageClass(cx), "bucket-class", class, classOptions(cx), nil),
		}}
}

// explain is kit.Explain with this package's own refusals in the user's language.
func explain(cx *core.Scope, err error) string {
	if left, ok := errors.AsType[*FolderError](err); ok {
		first := left.Failed[0]
		return kit.Sentences(locales.NotUploaded(cx, len(left.Failed)-1, first.Path), explain(cx, first.Err))
	}
	switch {
	case errors.Is(err, ErrTooLarge):
		return locales.TooLarge(cx, kit.Bytes(cx, float64(MaxUpload)))
	case errors.Is(err, ErrKey):
		return locales.BadKey(cx)
	case errors.Is(err, ErrCatalog):
		return locales.CatalogOn(cx)
	case errors.Is(err, ErrJobEnded):
		return locales.JobEnded(cx)
	}
	return kit.Explain(cx, err)
}

// displayName is Name for a row or a title, where a folder between two slashes has none.
func displayName(key string) string { return cmp.Or(Name(key), Delimiter) }
