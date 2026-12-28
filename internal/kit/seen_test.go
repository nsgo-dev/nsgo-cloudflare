package kit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// books is one page at a time, each a list that the test answers.
type books struct {
	session *session.Session
	id      *core.Signal[string]
	// shelf is a part of the list to ask for.
	shelf   *core.Signal[string]
	list    *core.Resource[[]string]
	answers chan func() ([]string, error)
	// asked is how many loads began.
	asked atomic.Int32
}

func (b *books) Render(cx *core.Scope) core.Node {
	b.answers = make(chan func() ([]string, error))
	b.id, b.shelf = core.NewSignal(cx, "a"), core.NewSignal(cx, "")
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			id := b.id.Get()
			if id == "" {
				return core.Text{Content: "Closed"}
			}
			b.list = kit.NewResource(cx, b.session, id, func() (string, bool) { return b.shelf.Get(), true }, func(ctx context.Context, _ string, _ core.ResourceInfo) ([]string, error) {
				b.asked.Add(1)
				select {
				case answer := <-b.answers:
					if ctx.Err() != nil {
						// The user left this list before the answer came, which is for the one that is open now.
						b.answers <- answer
						return nil, ctx.Err()
					}
					return answer()
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			return core.VStack(core.Style{FlexGrow: 1}, core.Text{ContentFunc: func() string { return fmt.Sprint("loading ", b.list.Loading()) }},
				kit.Async[[]string]{Resource: b.list, Then: func(_ *core.Scope, get func() []string) core.Node {
					return core.Text{ContentFunc: func() string { return fmt.Sprint(get()) }}
				}})
		})
	})
}

func (b *books) opens(app *nsgotest.App, id string) { do(app, func() { b.id.Set(id) }) }

// answer lets the load that goes on end.
func (b *books) answer(t *testing.T, app *nsgotest.App, err error, words ...string) {
	t.Helper()
	b.answers <- func() ([]string, error) { return words, err }
	app.WaitFor("text:loading false", wait)
}

// write sends a request that may have changed something.
func (b *books) write(t *testing.T) {
	t.Helper()
	_ = b.session.JSON(t.Context(), http.MethodDelete, "nothing", nil, nil, nil)
}

var unreachable = &url.Error{Op: "Get", URL: "https://cloudflare.invalid", Err: errors.New("no such host")}

func openBooks(t *testing.T) (*books, *nsgotest.App) {
	t.Helper()
	b := &books{session: cftest.New().Session()}
	return b, nsgotest.Start(t, func(*core.Scope) core.Node { return b }, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestSeenBefore shows what a list had when it was open the last time until the new answer is there, and only that list's.
func TestSeenBefore(t *testing.T) {
	b, app := openBooks(t)
	app.WaitFor("id:loading", wait)
	b.answer(t, app, nil, "one", "two")
	b.opens(app, "b")
	if !app.Exists("id:loading") {
		t.Error("another list starts with something")
	}
	b.opens(app, "a")
	if !app.Exists("text:[one two]") || !app.Exists("text:loading true") {
		t.Error("the list opened again does not show at once")
	}
	b.answer(t, app, nil, "three")
	app.WaitFor("text:[three]", wait)
	b.opens(app, "")
	b.opens(app, "a")
	if !app.Exists("text:[three]") {
		t.Error("the list does not have the latest answer")
	}
}

// TestSeenBeforeWrite never shows what is from before a write again.
func TestSeenBeforeWrite(t *testing.T) {
	b, app := openBooks(t)
	b.answer(t, app, nil, "one")
	b.opens(app, "")
	b.write(t)
	asked := b.asked.Load()
	b.opens(app, "a")
	if !app.Exists("id:loading") {
		t.Fatal("the list shows what a write may have changed")
	}
	// What is asked before a write and answered after it may be of either time.
	app.WaitUntil(wait, func() bool { return b.asked.Load() > asked })
	b.write(t)
	b.answer(t, app, nil, "one")
	b.opens(app, "")
	b.opens(app, "a")
	if !app.Exists("id:loading") {
		t.Fatal("the list shows an answer that a write overtook")
	}
	b.answer(t, app, nil, "two")
	b.write(t)
	do(app, b.list.Refetch)
	b.answer(t, app, unreachable)
	if !app.Exists("id:failure") || app.Exists("text:[two]") {
		t.Error("a list that a write may have changed stays without a new answer")
	}
}

// TestOutdated keeps a list that cannot be read again, with its age, and gives it up once Cloudflare says that it is not there for this user.
func TestOutdated(t *testing.T) {
	b, app := openBooks(t)
	b.answer(t, app, nil, "one")
	for _, again := range []func(){func() { do(app, b.list.Refetch) }, func() { b.opens(app, ""); b.opens(app, "a") }} {
		again()
		b.answer(t, app, unreachable)
		app.WaitFor("id:outdated >> text:/Could not reach Cloudflare.* What you see is from /", wait)
		if !app.Exists("text:[one]") {
			t.Error("the list is gone")
		}
	}
	app.Press("id:outdated >> role:button")
	b.answer(t, app, nil, "two")
	app.WaitForGone("id:outdated", wait)
	app.WaitFor("text:[two]", wait)

	do(app, b.list.Refetch)
	b.answer(t, app, &session.APIError{Status: http.StatusForbidden})
	app.WaitFor("id:failure", wait)
	if app.Exists("text:[two]") {
		t.Error("a list that this user may not see stays")
	}
	b.opens(app, "")
	b.opens(app, "a")
	if !app.Exists("id:loading") {
		t.Error("a list that was refused shows again")
	}
}

// TestOutdatedOther keeps nothing of one part of a list as if it were another that cannot be read, and has the first again on the way back.
func TestOutdatedOther(t *testing.T) {
	b, app := openBooks(t)
	b.answer(t, app, nil, "one")
	do(app, func() { b.shelf.Set("poems") })
	b.answer(t, app, unreachable)
	app.WaitFor("id:failure", wait)
	if app.Exists("text:[one]") || app.Exists("id:outdated") {
		t.Error("the books of another shelf stay")
	}
	do(app, func() { b.shelf.Set("") })
	b.answer(t, app, unreachable)
	app.WaitFor("id:outdated", wait)
	if !app.Exists("text:[one]") {
		t.Error("the shelf's own books are gone")
	}
}

// TestSeenBounds forgets the list that was not open for longest.
func TestSeenBounds(t *testing.T) {
	b, app := openBooks(t)
	b.answer(t, app, nil, "first")
	for i := range 100 {
		b.opens(app, strconv.Itoa(i))
		b.answer(t, app, nil, "some")
	}
	b.opens(app, "a")
	if !app.Exists("id:loading") {
		t.Error("a hundred and one lists are kept")
	}
	b.opens(app, "50")
	if app.Exists("id:loading") {
		t.Error("a recent list is not kept")
	}
	b.answer(t, app, nil, make([]string, 20001)...)
	b.opens(app, "51")
	if app.Exists("id:loading") {
		t.Error("a list too long to keep takes the others with it")
	}
}
