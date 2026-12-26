package workers

import (
	"cmp"
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// feed is a list the API gives page by page: the first as a resource, the others added to it as they are asked for.
type feed[T any] struct {
	first *core.Resource[chunk[T]]
	fetch func(ctx context.Context, account, script string, page int) ([]T, bool, error)
	key   func(T) string
	s     *scriptPage
	next  *kit.Task
}

// chunk is the pages of a feed so far.
type chunk[T any] struct {
	items []T
	pages int
	more  bool
}

func newFeed[T any](s *scriptPage, fetch func(ctx context.Context, account, script string, page int) ([]T, bool, error), key func(T) string, on ...tab) *feed[T] {
	f := &feed[T]{fetch: fetch, key: key, s: s, next: kit.NewTask(s.cx)}
	f.first = load(s, func(ctx context.Context, account, script string) (chunk[T], error) {
		items, more, err := fetch(ctx, account, script, 1)
		return chunk[T]{items, 1, more}, err
	}, on...)
	// A refresh starts the list over, and the failure of a further page with it. The list asks for a page once per number of rows, so one that failed, or was on its way as the refresh began or ended, is asked for again here.
	missing := false
	core.Watch(s.cx, f.first.Loading, func(loading bool) {
		if f.next.Stop() || f.next.Err() != nil {
			missing = true
		}
		f.next.Reset()
		if missing && !loading && f.first.Err() == nil {
			missing = false
			f.more()
		}
	})
	return f
}

// items are the pages loaded so far.
func (f *feed[T]) items() []T {
	c, _ := f.first.Get()
	return c.items
}

// more loads the next page, if there is one.
func (f *feed[T]) more() {
	loaded := func() chunk[T] { return core.Untracked(f.s.cx, func() chunk[T] { c, _ := f.first.Get(); return c }) }
	c := loaded()
	if !c.more || len(c.items) == 0 {
		return
	}
	var items []T
	var more bool
	f.next.RunQuiet(func(ctx context.Context) (err error) {
		items, more, err = f.fetch(ctx, f.s.AccountID, f.s.name, c.pages+1)
		return err
	}, func() {
		// A refresh meanwhile started the list over.
		if now := loaded(); now.pages != c.pages || len(now.items) != len(c.items) || f.key(now.items[0]) != f.key(c.items[0]) {
			return
		}
		f.first.Mutate(c.with(items, more, f.key))
	})
}

// with is c with another page, without what moved to it from the last one as new items came in at the front.
func (c chunk[T]) with(items []T, more bool, key func(T) string) chunk[T] {
	all := slices.Clone(c.items)
	for _, item := range items {
		if !slices.ContainsFunc(c.items, func(old T) bool { return key(old) == key(item) }) {
			all = append(all, item)
		}
	}
	return chunk[T]{all, c.pages + 1, more}
}

// renewed is c with items, some of its newest or of those it has, as they are now: each in its place, and what is new at the front.
func (c chunk[T]) renewed(items []T, key func(T) string) chunk[T] {
	all, fresh := slices.Clone(c.items), []T{}
	for _, item := range items {
		if i := slices.IndexFunc(all, func(old T) bool { return key(old) == key(item) }); i >= 0 {
			all[i] = item
		} else {
			fresh = append(fresh, item)
		}
	}
	return chunk[T]{append(fresh, all...), max(c.pages, 1), c.more}
}

func (f *feed[T]) busy() bool { return f.next.Busy() }

// failure is why the feed or a further page of it did not load.
func (f *feed[T]) failure() error { return cmp.Or(f.first.Err(), f.next.Err()) }

// again loads what failed.
func (f *feed[T]) again() {
	switch {
	case f.first.Err() != nil:
		f.first.Refetch()
	case f.next.Err() != nil:
		f.more()
	}
}

// rest is a feed whose first page has a kit.Async of its own to say that it did not load.
type rest[T any] struct{ *feed[T] }

func (r rest[T]) failure() error { return r.next.Err() }

// pager is a feed of whatever.
type pager interface {
	busy() bool
	failure() error
	again()
}

// foot is what shows under a list while a further page of the feeds it is made of loads or after one failed.
func foot(cx *core.Scope, feeds ...pager) core.Node {
	return core.Group{
		core.Show{When: func() bool { return slices.ContainsFunc(feeds, pager.busy) }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{JustifyContent: core.JustifyCenter, Padding: core.All(8)}, ui.Spinner{Label: locales.Loading(cx)})
		}},
		kit.Trouble(cx, func() error {
			for _, f := range feeds {
				if err := f.failure(); err != nil {
					return err
				}
			}
			return nil
		}, func() {
			for _, f := range feeds {
				f.again()
			}
		}),
	}
}
