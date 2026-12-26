package images

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows the images an account stores, with a page for each, and their variants. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the image with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const (
	tabImages   = "images"
	tabVariants = "variants"
)

// route is a page of the stack: the first one without a key, else an image's. key tells two pages apart, as id, the image's, may change.
type route struct {
	key   int
	id    *core.Signal[string]
	image Image
}

// page is what the view's pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	keys   int
	tab    *core.Signal[string]

	// asked is what Cloudflare filters by, and query what the search looks for in the images that are loaded.
	asked *core.Signal[Query]
	query *core.Signal[string]
	// images are the pages loaded so far, as one, and lists counts the times the list began anew.
	images *core.Resource[Page]
	lists  int
	more   *kit.Task
	usage  *core.Resource[Usage]

	variants *core.Resource[[]Variant]
	form     *variantForm
	upload   *uploading
	confirm  *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabImages), asked: core.NewSignal(cx, Query{}), query: core.NewSignal(cx, ""), more: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.images = kit.NewResource(cx, v.Session, v.AccountID, func() (Query, bool) { return p.asked.Get(), true }, func(ctx context.Context, q Query, _ core.ResourceInfo) (Page, error) {
		return p.client.List(ctx, v.AccountID, q, "")
	})
	cx.Effect(func() {
		if p.images.Loading() {
			p.lists++
			p.more.Stop()
			p.more.Reset()
		}
	})
	p.usage = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Usage, error) {
		return p.client.Usage(ctx, v.AccountID)
	})
	p.variants = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Variant, error) {
		return p.client.Variants(ctx, v.AccountID)
	})
	p.form, p.upload = newVariantForm(p), newUploading(p)
	at := kit.Arrive(cx, v.Item)
	// The list comes in pages: what it has is not all there is, nor need the image be among it.
	at.Lists = nil
	wanted := core.NewResource(cx, func() (string, bool) { return at.Item, at.Item != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (Image, error) {
		return p.client.Get(ctx, v.AccountID, id)
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		i, _ := wanted.Get()
		return []route{{image: i}}, !wanted.Loading(), wanted.Err()
	}, func(r route) kit.Item {
		id := r.image.ID
		if r.id != nil {
			id = r.id.Get()
		}
		return kit.Item{ID: id, Name: name(r.image)}
	}, func(r route) { p.show(r.image) })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.key == 0 {
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}
		return newDetail(p, cx, r).screen(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form.render(cx), p.upload.render(cx), p.confirm}}
}

// none reports whether the account's plan stores no images at all.
func (p *page) none() bool {
	u, ok := p.usage.Get()
	return ok && p.usage.Err() == nil && u == Usage{}
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	variants := func() bool { return p.tab.Get() == tabVariants }
	filtering := core.NewSignal(cx, false)
	tabs := kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabImages, Label: locales.Images(cx), TestID: "tab-images"}, {Value: tabVariants, Label: locales.Variants(cx), TestID: "tab-variants"}}})
	// The page stays as it is when the numbers alone change, with its place in the list and its pictures.
	none := core.NewMemo(cx, p.none)
	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if none.Get() {
			return kit.Blank{Icon: lucide.Images, Title: locales.NoStorage(cx), TestID: "no-storage", Action: kit.DashboardButton(cx, kit.DashImages.In(p.AccountID))}
		}
		return core.VStack(ui.FillRest, tabs, core.Show{When: variants, Then: p.variantList, Else: func(cx *core.Scope) core.Node { return p.imageList(cx, filtering) }})
	})
	loading := func() bool {
		if variants() {
			return p.variants.Loading()
		}
		return p.images.Loading() || p.usage.Loading()
	}
	refresh := func() {
		p.variants.Refetch()
		if !core.Untracked(cx, variants) {
			p.reload()
		}
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case none.Get():
			return nil
		case variants():
			return kit.New(ui.Button{Text: locales.AddVariant(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.form.show(Variant{Fit: ScaleDown, Keep: KeepNone, Width: 800, Height: 800}) }})
		}
		return kit.New(ui.Button{Text: locales.Upload(cx), Icon: lucide.Upload, TestID: "add", OnPress: func() { p.upload.show(nil) }})
	})
	return kit.Page{Title: locales.Title(cx), TestID: "images-page", Body: core.Group{body, p.filterForm(cx, filtering)}, Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashImages.In(p.AccountID)), add}}.Screen(cx)
}

// reload loads again what a change to the images shows in.
func (p *page) reload() {
	p.images.Refetch()
	p.usage.Refetch()
}

func (p *page) imageList(cx *core.Scope, filtering *core.Signal[bool]) core.Node {
	filtered := func() bool { return p.asked.Get() != Query{} }
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if filtered() {
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		}
		return kit.Blank{Icon: lucide.Images, Title: locales.None(cx), TestID: "empty"}
	})
	filter := ui.IconButton{Icon: lucide.ListFilter, Label: locales.Filter(cx), Selected: filtered, TestID: "filter", OnPress: func() { filtering.Set(true) }}
	return p.dropZone(cx, core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.Search(cx)), filter),
		kit.Async[Page]{Resource: p.images, IsEmpty: func(l Page) bool { return len(l.Images) == 0 }, Empty: empty, Then: p.grid},
		p.foot(cx),
	))
}

const (
	// tileWidth is the narrowest an image of the grid gets.
	tileWidth core.Points = 150
	tileGap   core.Points = 12
)

func (p *page) grid(cx *core.Scope, get func() Page) core.Node {
	shown := core.NewMemoFunc(cx, func() []Image {
		q := p.query.Get()
		return slices.DeleteFunc(slices.Clone(get().Images), func(i Image) bool { return !kit.Matches(q, i.Filename, i.ID, i.Creator) })
	}, nil)
	width := core.NewSignal(cx, core.Points(0))
	columns := core.NewMemo(cx, func() int {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return max(2, int((w-2*kit.Gutter+tileGap)/(tileWidth+tileGap)))
	})
	at := func(i int) Image {
		if all := shown.Get(); i < len(all) {
			return all[i]
		}
		return Image{}
	}
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			return core.List{TestID: "grid", Style: ui.FillRest.Merge(core.Style{Padding: core.All(kit.Gutter)}), NumColumns: columns.Get(), Gap: tileGap, ColumnGap: tileGap, EstimatedSize: 150, RetainNearbyRows: true,
				Count: func() int { return len(shown.Get()) }, Key: func(i int) any { return at(i).ID },
				Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
				OnLoadMore: func() {
					// A search would go through the whole account, page after page: it asks first, and after a failure the line below does.
					if p.query.GetUntracked() == "" && core.Untracked(cx, p.more.Err) == nil {
						p.loadMore()
					}
				},
				Row: func(cx *core.Scope, r core.ListRow) core.Node {
					return p.tile(cx, func() Image { return at(r.Index()) })
				}}
		}),
	}}
}

func (p *page) tile(cx *core.Scope, image func() Image) core.Node {
	// The cell goes on to other images, which must not show in the picture of this one.
	id := core.NewMemo(cx, func() string { return image().ID })
	return core.View{TestIDFunc: func() string { return "image-" + image().ID }, Role: core.RoleButton,
		LabelFunc: func() string {
			i := image()
			parts := []string{name(i), kit.Ago(cx, i.Uploaded)}
			if i.Private {
				parts = append(parts, locales.Private(cx))
			}
			return strings.Join(parts, ", ")
		},
		OnPress: func(core.PressEvent) { p.show(core.Untracked(cx, image)) },
		Style: core.Style{Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0), CornerRadius: ui.RadiusCard, Active: &core.Style{Opacity: core.Alpha(0.7)},
			FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: 2}},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if id.Get() == "" {
					return nil
				}
				return p.picture(cx, core.Untracked(cx, image), core.Style{Width: core.Pct(100), Height: core.Pt(110)}, core.Cover)
			}),
			core.HStack(core.Style{Gap: 4, MinWidth: core.Pt(0)},
				core.Text{ContentFunc: func() string { return name(image()) }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCaption.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
				core.Show{When: func() bool { return image().Private }, Then: func(*core.Scope) core.Node {
					return core.Icon{SVG: lucide.Lock(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: core.ColorTextMuted, FlexShrink: core.NoShrink}}
				}}),
		}}
}

// name is what an image is called: by its file, or by its ID where that had no name.
func name(i Image) string {
	if i.Filename != "" {
		return i.Filename
	}
	return i.ID
}

func (p *page) show(i Image) {
	p.keys++
	p.nav.Push(route{p.keys, core.NewSignal(p.cx, i.ID), i})
}

// enough is how wide a variant is that looks sharp in the view.
const enough = 300

// delivered is the address of the smallest variant of i that will do, or "" when nobody sees i without a signature.
func delivered(i Image, variants []Variant) string {
	best, width := "", 0
	for _, address := range i.Addresses {
		var v Variant
		if at := slices.IndexFunc(variants, func(v Variant) bool { return v.ID == VariantOf(address) }); at >= 0 {
			v = variants[at]
		}
		if i.Private && !v.Public {
			continue
		}
		if better := width < enough && v.Width > width || v.Width >= enough && v.Width < width; best == "" || better {
			best, width = address, v.Width
		}
	}
	return best
}

// picture draws i as a variant delivers it, or its original when that takes a signature.
func (p *page) picture(cx *core.Scope, i Image, style core.Style, mode core.ResizeMode) core.Node {
	type source struct {
		address string
		known   bool
	}
	// Variants that are loaded again and lead to the same address are no reason to load the picture again.
	from := core.NewMemo(cx, func() source {
		variants, ok := p.variants.Get()
		return source{delivered(i, variants), ok || p.variants.Err() != nil}
	})
	data := core.NewResource(cx, func() (string, bool) { s := from.Get(); return s.address, s.known }, func(ctx context.Context, address string, _ core.ResourceInfo) ([]byte, error) {
		if address != "" {
			return p.client.Picture(ctx, address)
		}
		original, err := p.client.Original(ctx, p.AccountID, i.ID)
		if err != nil {
			return nil, err
		}
		defer original.Close()
		return io.ReadAll(io.LimitReader(original, maxPicture))
	})
	style.CornerRadius, style.Background, style.Overflow = ui.RadiusCard, ui.ColorInset, core.Hidden
	return core.Dynamic(func(*core.Scope) core.Node {
		well := style
		well.AlignItems, well.JustifyContent = core.AlignCenter, core.JustifyCenter
		if data.Err() != nil {
			return core.View{Style: well, Children: []core.Node{core.Icon{SVG: lucide.ImageOff(), Style: core.Style{Width: core.Pt(20), Height: core.Pt(20), Color: core.ColorTextMuted}}}}
		}
		got, ok := data.Get()
		if !ok {
			return core.View{Style: well}
		}
		return ui.Image{Source: core.ImageSource{Data: got}, ResizeMode: mode, Style: style}
	})
}

// foot says how much of the account's storage is used, and leads on where a search has not seen every image.
func (p *page) foot(cx *core.Scope) core.Node {
	line := core.Style{MinHeight: core.Pt(36), Gap: 12, Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine}
	caption := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	loaded := func() Page { l, _ := p.images.Get(); return l }
	return core.Group{
		kit.Trouble(cx, p.more.Err, p.loadMore),
		kit.Trouble(cx, p.usage.Err, p.usage.Refetch),
		core.Show{When: func() bool { return p.query.Get() != "" && loaded().Next != "" }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(line, core.Text{TestID: "searched", Style: caption, ContentFunc: func() string { return locales.Searched(cx, len(loaded().Images)) }},
				ui.Button{Text: locales.SearchMore(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Busy: p.more.Busy, OnPress: p.loadMore, TestID: "search-more"})
		}},
		core.Show{When: func() bool { u, _ := p.usage.Get(); return u.Allowed > 0 && p.usage.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(line, core.Text{TestID: "usage", Style: caption, ContentFunc: func() string {
				u, _ := p.usage.Get()
				return locales.Usage(cx, kit.Count(cx, float64(u.Stored)), kit.Count(cx, float64(u.Allowed)))
			}})
		}},
	}
}

// loadMore adds the images after the last ones.
func (p *page) loadMore() {
	now := core.Untracked(p.cx, func() Page { l, _ := p.images.Get(); return l })
	if now.Next == "" || core.Untracked(p.cx, p.images.Loading) {
		return
	}
	q, list := p.asked.GetUntracked(), p.lists
	var next Page
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.List(ctx, p.AccountID, q, now.Next)
		return err
	}, func() {
		// A refresh or another filter has begun a new list meanwhile.
		if p.lists != list {
			return
		}
		now := core.Untracked(p.cx, func() Page { l, _ := p.images.Get(); return l })
		p.images.Mutate(Page{Images: slices.Concat(now.Images, next.Images), Next: next.Next})
	})
}

// filterForm asks Cloudflare for the images of a creator, or with something in their metadata.
func (p *page) filterForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	creator, field, value := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	oldest := core.NewSignal(cx, "")
	const last = "oldest"
	core.Watch(cx, open.Get, func(open bool) {
		if q := p.asked.GetUntracked(); open {
			creator.Set(q.Creator)
			field.Set(q.Field)
			value.Set(q.Value)
			oldest.Set("")
			if q.Oldest {
				oldest.Set(last)
			}
		}
	})
	half := func(f kit.Field) core.Node {
		return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{f}}
	}
	var asked Query
	return kit.Form{Open: open, Title: locales.Filter(cx), Action: locales.Show(cx), Reads: true, TestID: "filter-form",
		Fields: []core.Node{
			kit.TextField(locales.Creator(cx), creator, ui.Input{AutoFocus: true, TestID: "filter-creator"}),
			core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart},
				half(kit.TextField(locales.MetadataField(cx), field, ui.Input{TestID: "filter-field"})), half(kit.TextField(locales.MetadataValue(cx), value, ui.Input{TestID: "filter-value"}))),
			kit.Field{Label: locales.Order(cx), Control: ui.Tabs[string]{Variant: ui.TabsSegmented, Equal: true, Label: locales.Order(cx), Value: oldest.Get, OnChange: oldest.Set, TestID: "filter-order", Options: []ui.Option[string]{
				{Value: "", Label: locales.NewestFirst(cx), TestID: "newest"}, {Value: last, Label: locales.OldestFirst(cx), TestID: "oldest"}}}},
		},
		Valid: func() bool { return strings.TrimSpace(value.Get()) == "" || strings.TrimSpace(field.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			asked = Query{Creator: strings.TrimSpace(creator.GetUntracked()), Field: strings.TrimSpace(field.GetUntracked()), Value: strings.TrimSpace(value.GetUntracked()), Oldest: oldest.GetUntracked() == last}
			return func(context.Context) error { return nil }
		},
		Done: func() { p.asked.Set(asked) }}
}
