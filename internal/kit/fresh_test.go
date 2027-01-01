package kit_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// reading is a stack of pages that read their numbered answers: a list, paged when so set, and a page of sections over it.
type reading struct {
	paged bool
	// rows is how many the list has, and asked how often each page asked, which the test answers one by one unless free.
	rows  int
	asked map[string]int
	free  bool
	let   chan struct{}
	nav   *base.Nav[string]
	form  *core.Signal[bool]
	held  *core.Signal[bool]
	query *core.Signal[string]
}

func (r *reading) Render(cx *core.Scope) core.Node {
	r.asked, r.let = map[string]int{}, make(chan struct{})
	r.nav, r.form, r.held, r.query = base.NewNav(cx, "list"), core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, "")
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		return r.nav.Stack(ui.FillRest, func(cx *core.Scope, name string, _ func() int) base.NavPage {
			answer := core.NewResource(cx, func() (int, bool) { r.asked[name]++; return r.asked[name], true }, func(ctx context.Context, n int, _ core.ResourceInfo) (int, error) {
				if r.free {
					return n, nil
				}
				select {
				case <-r.let:
				case <-ctx.Done():
				}
				return n, ctx.Err()
			})
			again := func() { answer.Refetch() }
			p := kit.Page{Title: name, Back: func() { r.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, answer.Loading, again)}}
			if name == "list" {
				p.Back = nil
				kit.Steady(cx, r.held.Get)
				keys := make([]string, r.rows)
				for i := range keys {
					keys[i] = strconv.Itoa(i)
				}
				p.Body = core.Group{kit.Search(cx, r.query, ""), kit.Async[int]{Resource: answer, Then: func(cx *core.Scope, get func() int) core.Node {
					return kit.Table[string]{TestID: "row", Paged: r.paged, Rows: func() []string { get(); return keys }, Key: func(s string) string { return s }, Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return fmt.Sprintf("row %s of answer %d", s, get()) }}}}
				}}, kit.Form{Open: r.form, Title: "Form", TestID: "form", Submit: func() func(context.Context) error { return func(context.Context) error { return nil } }}}
			} else {
				p.Body = kit.Async[int]{Resource: answer, Then: func(cx *core.Scope, get func() int) core.Node {
					return kit.Scroll(core.Text{ContentFunc: func() string { return fmt.Sprintf("sections of answer %d", get()) }})
				}}
			}
			return p.Screen(cx)
		})
	})
}

// scroller selects the scroll view around what selector finds.
func scroller(t *testing.T, app *nsgotest.App, selector string) string {
	t.Helper()
	for v := app.WaitFor(selector, wait); v != nil; v = v.Parent {
		if v.Kind == nsgotest.KindScroll {
			return fmt.Sprintf("view:%d", v.ID)
		}
	}
	t.Fatalf("nothing scrolls %s", selector)
	return ""
}

func lifecycle(app *nsgotest.App, l core.Lifecycle) {
	app.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US", Lifecycle: l})
}

// away leaves the app for d and comes back.
func away(app *nsgotest.App, d time.Duration) {
	lifecycle(app, core.LifecycleInactive)
	app.Advance(d)
	lifecycle(app, core.LifecycleActive)
}

// TestPull loads a page's data again when a finger pulls its list or its sections down, with a spinner until the answer is there.
func TestPull(t *testing.T) {
	r := &reading{rows: 3}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r }, nsgotest.Size(360, 640), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
	// what is a text of the page, before the number of its answer.
	pull := func(name, what string) {
		t.Helper()
		list := scroller(t, app, "text:"+what+" of answer 1")
		if app.Find(list).Scroll.Refreshing {
			t.Errorf("the %s spins before a pull", name)
		}
		app.PullToRefresh(list)
		app.WaitUntil(wait, func() bool { return r.asked[name] == 2 && app.Find(list).Scroll.Refreshing })
		if app.Exists("id:loading") {
			t.Errorf("the placeholder takes the place of the %s", name)
		}
		r.let <- struct{}{}
		app.WaitFor("text:"+what+" of answer 2", wait)
		if app.Find(list).Scroll.Refreshing {
			t.Errorf("the %s spins on", name)
		}
		// The button's own load is no pull.
		app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
		app.Press("id:refresh")
		app.WaitUntil(wait, func() bool { return r.asked[name] == 3 })
		if app.Find(list).Scroll.Refreshing {
			t.Errorf("the %s spins for the button", name)
		}
		r.let <- struct{}{}
		app.WaitFor("text:"+what+" of answer 3", wait)
	}
	r.let <- struct{}{}
	pull("list", "row 1")
	do(app, func() { r.nav.Push("sections") })
	r.let <- struct{}{}
	pull("sections", "sections")
}

// TestNoPull leaves a list alone where there is a mouse and no finger.
func TestNoPull(t *testing.T) {
	r := &reading{rows: 3, free: true}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r }, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	if app.Find(scroller(t, app, "text:row 1 of answer 1")).Scroll.Refreshable {
		t.Error("the list can be pulled")
	}
}

// TestReturn reads the page in front again when the user was away for a while, and one under it once it shows, but not while something would be lost by it.
func TestReturn(t *testing.T) {
	r := &reading{rows: 60, free: true}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r }, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	answers := func(name string, n int) {
		t.Helper()
		app.Settle()
		if got := r.asked[name]; got != n {
			t.Errorf("the %s was read %d times, not %d", name, got, n)
		}
	}
	list := scroller(t, app, "text:row 1 of answer 1")
	away(app, time.Minute)
	answers("list", 1)

	// The place in the list and what is typed stay.
	app.Scroll(list, 400)
	app.Type("id:search", "row")
	at := app.Find(list).Offset
	away(app, 10*time.Minute)
	app.WaitFor("text:row 15 of answer 2", wait)
	answers("list", 2)
	if now := app.Find(list).Offset; now != at || app.Find("id:search").Text != "row" {
		t.Errorf("the list is at %v, not %v, and the field has %q", now, at, app.Find("id:search").Text)
	}

	for name, open := range map[string]*core.Signal[bool]{"form": r.form, "selection": r.held} {
		before := r.asked["list"]
		do(app, func() { open.Set(true) })
		away(app, 10*time.Minute)
		answers("list", before)
		do(app, func() { open.Set(false) })
		app.WaitUntil(wait, func() bool { return r.asked["list"] == before+1 })
		app.WaitFor(fmt.Sprintf("text:row 15 of answer %d", before+1), wait)
		if t.Failed() {
			t.Fatal(name)
		}
	}

	do(app, func() { r.nav.Push("sections") })
	app.WaitFor("text:sections of answer 1", wait)
	before := r.asked["list"]
	away(app, 10*time.Minute)
	app.WaitFor("text:sections of answer 2", wait)
	answers("list", before)
	do(app, func() { r.nav.Pop(1) })
	app.WaitFor(fmt.Sprintf("text:row 15 of answer %d", before+1), wait)
}

// TestReturnPaged leaves a list that would start over alone while the user is further down in it.
func TestReturnPaged(t *testing.T) {
	r := &reading{rows: 60, free: true, paged: true}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r }, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	list := scroller(t, app, "text:row 1 of answer 1")
	app.Scroll(list, 400)
	away(app, 10*time.Minute)
	app.Settle()
	if r.asked["list"] != 1 {
		t.Error("the list started over under the user")
	}
	// What holds the list has nothing to do with a page over it.
	do(app, func() { r.held.Set(true); r.nav.Push("sections") })
	app.WaitFor("text:sections of answer 1", wait)
	away(app, 10*time.Minute)
	app.WaitFor("text:sections of answer 2", wait)
	do(app, func() { r.held.Set(false); r.nav.Pop(1) })
	app.WaitForGone("text:sections of answer 2", wait)
	if r.asked["list"] != 1 {
		t.Error("the list started over under the page over it")
	}
	app.Scroll(list, -400)
	app.WaitFor("text:row 1 of answer 2", wait)
}
