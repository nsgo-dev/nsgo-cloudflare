package kit

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Item is one of what a service has, such as a bucket or a website.
type Item struct {
	// ID is what the Item of the service's View takes, and Name what the user calls it.
	ID, Name string
	// Page is the one open in it, where its pages are places of their own, as a website's are.
	Page string
}

// Visit is how what shows a service's view, such as the console, has it start at an item, and hears where the user goes from there.
type Visit struct {
	Item, Page string
	// Quiet leaves it unsaid that Item is not there, for one that may well not be.
	Quiet bool
	// Shows hears the item that is open, as its page or one over that comes to the front, and none for the list.
	Shows func(Item)
	// Gone hears that Item is not there any more.
	Gone func()
	// Lists hears all the items there are, whenever the view has read them.
	Lists func([]Item)

	last *last
}

// last is where the view is that a Root shows. Building it again, as for another language, leads back there and not to where it started.
type last struct {
	known bool
	item  Item
}

var lastKey = core.NewKey[*last]("nsgo-cloudflare last", nil)

// VisitKey is provided by what shows a view.
var VisitKey = core.NewKey[*Visit]("nsgo-cloudflare visit", nil)

// Arrive is where a view starts: at item and its page, which are its own Item and Page, unless what shows it leads elsewhere. The views inside it are no part of the visit.
func Arrive(cx *core.Scope, item string, page ...string) Visit {
	at := Visit{Item: item, Page: strings.Join(page, ""), last: lastKey.Use(cx)}
	if v := VisitKey.Use(cx); v != nil {
		VisitKey.Provide(cx, nil)
		if at.Quiet, at.Shows, at.Lists, at.Gone = v.Quiet, v.Shows, v.Lists, v.Gone; v.Item != "" {
			at.Item, at.Page = v.Item, v.Page
		}
	}
	if at.last != nil && at.last.known {
		at.Item, at.Page = at.last.item.ID, at.last.item.Page
	}
	return at
}

// Follow opens the item of at over the list, the first page of nav, and tells at of what is open from then on. routes are the pages of the items there are, once they are known, or why the item cannot be looked for where the list does not show that. of is the item a page is of, which at may name by its name too, none for the list and for what stands over an item's page. A nav that has the item's page from the start loses it again when the item turns out to be gone. push, nav's own when left out, opens the item's page.
func Follow[R any](cx *core.Scope, at Visit, nav *base.Nav[R], routes func() (all []R, known bool, err error), of func(R) Item, push ...func(R)) {
	if push == nil {
		push = []func(R){nav.Push}
	}
	open := func() Item {
		for _, r := range slices.Backward(nav.Routes()) {
			if i := of(r); i.ID != "" {
				return i
			}
		}
		return Item{}
	}
	if at.Lists != nil {
		cx.Effect(func() {
			if all, known, err := routes(); known && err == nil {
				items := make([]Item, len(all))
				for i, r := range all {
					items[i] = of(r)
				}
				at.Lists(items)
			}
		})
	}
	follow(cx, at, nav.Depth, nav.PopToRoot, open, func() (func(), bool, error) {
		all, known, err := routes()
		i := slices.IndexFunc(all, func(r R) bool { return of(r).ID == at.Item })
		if i < 0 {
			i = slices.IndexFunc(all, func(r R) bool { return of(r).Name == at.Item })
		}
		if i < 0 {
			return nil, known, err
		}
		return func() { push[0](all[i]) }, true, nil
	})
}

// follow is Follow without the type of the routes, so that a program has it once. find gives what opens the item, nil when there is no such one.
func follow(cx *core.Scope, at Visit, depth func() int, leave func(), open func() Item, find func() (show func(), known bool, err error)) {
	arriving := core.NewSignal(cx, at.Item != "")
	if arriving.GetUntracked() {
		there := core.Untracked(cx, open).ID == at.Item
		cx.Effect(func() {
			if !arriving.Get() {
				return
			}
			if (open().ID == at.Item) != there || !there && depth() > 0 {
				// The user went elsewhere meanwhile.
				arriving.Set(false)
				return
			}
			show, known, err := find()
			if !known {
				return
			}
			cx.Batch(func() {
				arriving.Set(false)
				switch {
				case show == nil:
					leave()
					if !at.Quiet && missing(cx, err) && at.Gone != nil {
						at.Gone()
					}
				case !there:
					show()
				}
			})
		})
	}
	cx.Effect(func() {
		i := open()
		if i.ID == "" && arriving.Get() {
			return
		}
		if at.last != nil {
			at.last.known, at.last.item = true, i
		}
		if at.Shows != nil {
			at.Shows(i)
		}
	})
}

// missing says that the item a view was to open is not there, which it reports, or why that is not known.
func missing(cx *core.Scope, err error) bool {
	if err != nil && session.KindOf(err) != session.KindNotFound {
		Fail(cx, err)
		return false
	}
	if t := toasterKey.Use(cx); t != nil {
		t.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.NotFound(cx), Description: locales.NotFoundText(cx)})
	}
	return true
}

// Listed are the routes of all that list has. While it loads or fails, the page of the list shows so.
func Listed[T, R any](list *core.Resource[[]T], route func(T) R) func() ([]R, bool, error) {
	return func() ([]R, bool, error) {
		all, _ := list.Get()
		if list.State() != core.ResourceReady {
			return nil, false, nil
		}
		routes := make([]R, len(all))
		for i, item := range all {
			routes[i] = route(item)
		}
		return routes, true, nil
	}
}
