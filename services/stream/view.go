package stream

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows an account's videos, with a page for each, and its live inputs. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the video or live input with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const (
	tabVideos = "videos"
	tabLive   = "live"
)

// typing is how long the search waits for another key before it asks Cloudflare.
const typing = 300 * time.Millisecond

// route is a page over the first one; the zero route is that one. key tells the pages apart, and video and input are what one shows, as the list had it.
type route struct {
	key   int
	video *Video
	input *Input
}

// inputList is what Client.Inputs returns.
type inputList struct {
	Inputs []Input
	Total  int
}

// page is what the view's pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	keys   int
	tab    *core.Signal[string]

	// search is what stands in the search field, which asked follows once the typing stops.
	search, asked *core.Signal[string]
	videos        *core.Resource[Page]
	more          *kit.Task
	// lists counts the times the list began anew.
	lists   int
	storage *core.Resource[Storage]

	// query is what the search looks for among the inputs, which are all here.
	query  *core.Signal[string]
	inputs *core.Resource[inputList]

	upload  *uploading
	form    *inputForm
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabVideos), search: core.NewSignal(cx, ""), asked: core.NewSignal(cx, ""), query: core.NewSignal(cx, ""), more: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.videos = kit.NewResource(cx, v.Session, v.AccountID, func() (string, bool) { return p.asked.Get(), true }, func(ctx context.Context, search string, _ core.ResourceInfo) (Page, error) {
		return p.client.List(ctx, v.AccountID, Query{Search: search}, nil)
	})
	cx.Effect(func() {
		if p.videos.Loading() {
			p.lists++
			p.more.Stop()
			p.more.Reset()
		}
	})
	p.storage = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Storage, error) {
		return p.client.Storage(ctx, v.AccountID)
	})
	wanted := core.NewSignal(cx, false)
	p.inputs = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (inputList, error) {
		list, total, err := p.client.Inputs(ctx, v.AccountID)
		for i := range list {
			// Cloudflare leaves the keys out of a list. Were it to send them, they would have no place in what is remembered.
			list[i].RTMPS, list[i].SRT, list[i].WebRTC = RTMPS{}, SRT{}, ""
		}
		return inputList{list, total}, err
	})
	cx.Effect(func() {
		if p.tab.Get() == tabLive {
			wanted.Set(true)
		}
	})
	stop := func() bool { return false }
	cx.Effect(func() {
		q := strings.TrimSpace(p.search.Get())
		stop()
		stop = cx.AfterFunc(typing, func() { p.asked.Set(q) })
	})
	p.upload, p.form = newUploading(p), newInputForm(p)
	at := kit.Arrive(cx, v.Item)
	// The videos come in pages: what the list has is not all there is, nor need the item be among it.
	at.Lists = nil
	sought := core.NewResource(cx, func() (string, bool) { return at.Item, at.Item != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (route, error) {
		return p.find(ctx, id)
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		r, _ := sought.Get()
		return []route{r}, !sought.Loading(), sought.Err()
	}, itemOf, func(r route) {
		if r.input != nil {
			p.tab.Set(tabLive)
		}
		p.push(r)
	})
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.video != nil:
			return newDetail(p, cx, r.key, *r.video).screen(cx)
		case r.input != nil:
			return newInputPage(p, cx, r.key, *r.input).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.screen(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.upload.render(cx), p.form.render(cx), p.confirm}}
}

// find is the page of the video with id, or of the live input: nothing in an ID says which it is of.
func (p *page) find(ctx context.Context, id string) (route, error) {
	v, err := p.client.Get(ctx, p.AccountID, id)
	if err == nil {
		return route{video: &v}, nil
	} else if session.KindOf(err) != session.KindNotFound {
		return route{}, err
	}
	i, err := p.client.Input(ctx, p.AccountID, id)
	if err != nil {
		return route{}, err
	}
	// Its page reads the keys for itself.
	return route{input: &Input{ID: i.ID, Name: i.Name}}, nil
}

func itemOf(r route) kit.Item {
	switch {
	case r.video != nil:
		return kit.Item{ID: r.video.ID, Name: name(*r.video)}
	case r.input != nil:
		return kit.Item{ID: r.input.ID, Name: inputName(*r.input)}
	}
	return kit.Item{}
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

// reload loads again what a change to the videos shows in.
func (p *page) reload() {
	p.videos.Refetch()
	p.storage.Refetch()
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	live := func() bool { return p.tab.Get() == tabLive }
	tabs := kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabVideos, Label: locales.Videos(cx), TestID: "tab-videos"}, {Value: tabLive, Label: locales.LiveInputs(cx), TestID: "tab-live"}}})
	loading := func() bool {
		if live() {
			return p.inputs.Loading()
		}
		return p.videos.Loading() || p.storage.Loading()
	}
	refresh := func() {
		if core.Untracked(cx, live) {
			p.inputs.Refetch()
		} else {
			p.reload()
		}
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		if live() {
			return kit.New(ui.Button{Text: locales.AddInput(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.form.show(Input{Enabled: true, Record: true}) }})
		}
		return kit.New(ui.Button{Text: locales.Upload(cx), Icon: lucide.Upload, TestID: "add", OnPress: func() { p.upload.show(nil) }})
	})
	return kit.Page{Title: locales.Title(cx), TestID: "stream-page", Body: core.VStack(ui.FillRest, tabs, core.Show{When: live, Then: p.inputList, Else: p.videoList}),
		Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashStream.In(p.AccountID)), add}}.Screen(cx)
}

func (p *page) videoList(cx *core.Scope) core.Node {
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.asked.Get() != "" {
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		}
		return kit.Blank{Icon: lucide.Clapperboard, Title: locales.None(cx), TestID: "empty"}
	})
	return p.dropZone(cx, core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.search, locales.Search(cx))),
		kit.Async[Page]{Resource: p.videos, IsEmpty: func(l Page) bool { return len(l.Videos) == 0 }, Empty: empty, Then: func(cx *core.Scope, get func() Page) core.Node {
			return p.videoTable(cx, func() []Video { return get().Videos }, p.loadMore)
		}},
		kit.Trouble(cx, p.more.Err, p.loadMore),
		p.foot(cx),
	))
}

// name is what a video is called, by its ID where it has no name.
func name(v Video) string {
	if v.Name != "" {
		return v.Name
	}
	return v.ID
}

func (p *page) videoTable(cx *core.Scope, rows func() []Video, more func()) core.Node {
	return kit.Table[Video]{TestID: "video", Label: locales.Videos(cx), Rows: rows, Key: func(v Video) string { return v.ID }, OnOpen: func(v Video) { p.push(route{video: &v}) }, OnLoadMore: more,
		Columns: []kit.Column[Video]{
			{Title: locales.Name(cx), Flex: 3, Text: name, Cell: func(cx *core.Scope, row func() Video) core.Node {
				// The cell goes on to other videos, whose picture is another.
				of := core.NewMemo(cx, func() string { v := row(); return v.ID + v.Thumbnail })
				return core.HStack(core.Style{Gap: 10, MinWidth: core.Pt(0)},
					core.Dynamic(func(cx *core.Scope) core.Node {
						of.Get()
						return p.picture(cx, core.Untracked(cx, row), core.Style{Width: core.Pt(64), Height: core.Pt(36), FlexShrink: core.NoShrink}, core.Cover)
					}),
					core.Text{ContentFunc: func() string { return name(row()) }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
			}},
			{Title: locales.Length(cx), Width: 72, End: true, Text: func(v Video) string { return clock(v.Length) }},
			{Title: locales.Created(cx), Width: 120, Text: func(v Video) string { return kit.Ago(cx, v.Created) }},
			{Title: locales.State(cx), Width: 110, Trailing: true, Text: func(v Video) string { text, _ := stateText(cx, v); return text }, Cell: stateBadge},
		}}
}

func stateBadge(cx *core.Scope, video func() Video) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := stateText(cx, video()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := stateText(cx, video()); return v }, TestID: "state"}
}

func stateText(cx *core.Scope, v Video) (string, ui.BadgeVariant) {
	switch v.State {
	case Awaited:
		return locales.Awaited(cx), ui.BadgeNeutral
	case Fetching:
		return locales.Fetching(cx), ui.BadgeAccent
	case Queued:
		return locales.Queued(cx), ui.BadgeNeutral
	case Encoding:
		if v.Percent > 0 {
			return locales.EncodingAt(cx, int(v.Percent)), ui.BadgeAccent
		}
		return locales.Encoding(cx), ui.BadgeAccent
	case Ready:
		return locales.Ready(cx), ui.BadgeSuccess
	case Failed:
		return locales.Failed(cx), ui.BadgeDanger
	case Live:
		return locales.Live(cx), ui.BadgeDanger
	}
	return string(v.State), ui.BadgeNeutral
}

// clock is d as players write it: "1:02:03", or "" while it is not known.
func clock(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	s := int(max(d.Round(time.Second), time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// picture draws the video's thumbnail, which nobody has without a token when only signed addresses show the video.
func (p *page) picture(cx *core.Scope, v Video, style core.Style, mode core.ResizeMode) core.Node {
	data := core.NewResource(cx, func() (string, bool) { return v.Thumbnail, v.Thumbnail != "" && !v.Signed }, func(ctx context.Context, address string, _ core.ResourceInfo) ([]byte, error) {
		return p.client.Picture(ctx, address)
	})
	style.CornerRadius, style.Background, style.Overflow = ui.RadiusCard, ui.ColorInset, core.Hidden
	return core.Dynamic(func(*core.Scope) core.Node {
		if got, ok := data.Get(); ok && data.Err() == nil {
			return ui.Image{Source: core.ImageSource{Data: got}, ResizeMode: mode, Style: style}
		}
		icon := lucide.Clapperboard
		if v.Signed {
			icon = lucide.Lock
		}
		well := style
		well.AlignItems, well.JustifyContent = core.AlignCenter, core.JustifyCenter
		return core.View{Style: well, Children: []core.Node{core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorTextMuted}}}}
	})
}

// foot says how much of the account's storage is used.
func (p *page) foot(cx *core.Scope) core.Node {
	return core.Group{
		kit.Trouble(cx, p.storage.Err, p.storage.Refetch),
		core.Show{When: func() bool { _, ok := p.storage.Get(); return ok && p.storage.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{MinHeight: core.Pt(36), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
				core.Text{TestID: "storage", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
					u, _ := p.storage.Get()
					return locales.Storage(cx, kit.Count(cx, float64(u.Minutes)), kit.Count(cx, float64(u.Limit)))
				}})
		}},
	}
}

// loadMore adds the videos after the last ones.
func (p *page) loadMore() {
	now := core.Untracked(p.cx, func() Page { l, _ := p.videos.Get(); return l })
	if !now.More || core.Untracked(p.cx, p.videos.Loading) {
		return
	}
	search, list := p.asked.GetUntracked(), p.lists
	var next Page
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.List(ctx, p.AccountID, Query{Search: search}, now.Videos)
		return err
	}, func() {
		// A refresh or another search has begun a new list meanwhile.
		if p.lists == list {
			p.videos.Mutate(Page{Videos: slices.Concat(now.Videos, next.Videos), More: next.More})
		}
	})
}

// long is a row of something to copy that has its room under its title.
func long(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Below: core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, title, text)}
}

// watching is where a video or live input is watched, whose token takes the place of id. embed makes the HTML around the player's address.
type watching struct {
	id, player, hls, dash string
	signed                bool
	embed                 func(address string) string
}

// token opens the addresses of something signed until then, and its downloads if it says so.
type token struct {
	text      string
	until     time.Time
	downloads bool
}

// lives are for how long a token may work. Cloudflare takes a day at most.
var lives = []time.Duration{time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// addresses shows where something is watched. Where that takes a signature, a dialog makes one first. file is the address of a download with it, "" while it opens none.
func (p *page) addresses(cx *core.Scope, of func() watching) (section, dialog core.Node, file func(address string) string) {
	open, life, downloads := core.NewSignal(cx, false), core.NewSignal(cx, time.Hour), core.NewSignal(cx, false)
	made := core.NewSignal(cx, token{})
	at := func(address string) string {
		if w := of(); w.signed {
			return Sign(address, w.id, made.Get().text)
		}
		return address
	}
	file = func(address string) string {
		if of().signed && !made.Get().downloads {
			return ""
		}
		return at(address)
	}
	shown := func() bool { return !of().signed || made.Get().text != "" }
	section = core.Show{When: func() bool { return of().player != "" }, Then: func(cx *core.Scope) core.Node {
		return ui.FormSection{Title: locales.Addresses(cx), TestID: "addresses", Children: []core.Node{
			core.Show{When: func() bool { return of().signed }, Then: func(cx *core.Scope) core.Node {
				return core.Group{
					ui.FormRow{TestID: "needs-signature", TitleStyle: core.Style{Color: core.ColorTextMuted}, TitleFunc: func() string {
						if m := made.Get(); m.text != "" {
							return locales.SignedUntil(cx, kit.Time(cx, m.until))
						}
						return locales.NeedsSignature(cx)
					}},
					ui.FormRow{Title: locales.Sign(cx), Variant: ui.FormRowAccent, OnPress: func() { open.Set(true) }, TestID: "sign"},
				}
			}},
			core.Show{When: shown, Then: func(cx *core.Scope) core.Node {
				return core.Group{
					long(cx, locales.Player(cx), func() string { return at(of().player) }),
					long(cx, locales.Embed(cx), func() string { w := of(); return w.embed(at(w.player)) }),
					long(cx, "HLS", func() string { return at(of().hls) }),
					long(cx, "DASH", func() string { return at(of().dash) }),
				}
			}},
		}}
	}}
	options := make([]ui.Option[time.Duration], len(lives))
	for i, l := range lives {
		options[i] = ui.Option[time.Duration]{Value: l, Label: kit.Length(cx, l)}
	}
	var next token
	dialog = kit.Form{Open: open, Title: locales.Sign(cx), Action: locales.Create(cx), TestID: "sign-form",
		Fields: []core.Node{
			kit.Field{Label: locales.WorksFor(cx), Control: ui.Select[time.Duration]{Options: options, Value: life.Get, OnChange: life.Set, Label: locales.WorksFor(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "sign-life"}},
			ui.FormRow{Title: locales.OpensDownloads(cx), Control: ui.Switch{Label: locales.OpensDownloads(cx), Checked: downloads.Get, OnChange: downloads.Set, TestID: "sign-downloads"}},
		},
		Submit: func() func(ctx context.Context) error {
			id, until, too := core.Untracked(cx, of).id, time.Now().Add(min(life.GetUntracked(), 24*time.Hour-time.Minute)), downloads.GetUntracked()
			return func(ctx context.Context) error {
				text, err := p.client.Token(ctx, p.AccountID, id, until, too)
				next = token{text, until, too}
				return err
			}
		},
		Done: func() { made.Set(next) }}
	return section, dialog, file
}
