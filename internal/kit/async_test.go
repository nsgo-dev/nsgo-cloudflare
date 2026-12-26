package kit_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestAsyncStates goes through all that a load can come to, and builds the content once for as long as it shows.
func TestAsyncStates(t *testing.T) {
	type answer struct {
		words []string
		err   error
	}
	answers, built := make(chan answer), 0
	var words *core.Resource[[]string]
	app := start(t, func(cx *core.Scope) core.Node {
		words = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]string, error) {
			select {
			case a := <-answers:
				return a.words, a.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		return kit.Async[[]string]{Resource: words, IsEmpty: func(w []string) bool { return len(w) == 0 }, Empty: kit.Blank{Title: "Nothing here"}, Style: core.Style{Padding: core.All(40)},
			Then: func(_ *core.Scope, get func() []string) core.Node {
				built++
				return core.Text{ContentFunc: func() string { return strings.Join(get(), " ") }}
			}}
	})
	again := func() {
		app.Post(words.Refetch)
		app.Settle()
	}
	shows := func(text string, times int) {
		t.Helper()
		app.WaitFor("text:"+text, wait)
		if built != times {
			t.Errorf("the content was built %d times to show %q, not %d", built, text, times)
		}
	}
	fails := func(why string) {
		t.Helper()
		answers <- answer{err: errors.New(why)}
		app.WaitFor("text:"+why, wait)
	}

	if x := app.WaitFor("id:loading", wait).Bounds().Origin.X; x != 40 {
		t.Errorf("the placeholder starts at %v, not where its style says", x)
	}
	fails("no luck")
	if x := app.Find("id:failure").Bounds().Origin.X; x != 40 {
		t.Errorf("the failure starts at %v, not where its style says", x)
	}
	app.Press("id:retry")
	app.WaitFor("id:loading", wait)
	answers <- answer{words: []string{"a"}}
	shows("a", 1)

	again()
	shows("a", 1)
	answers <- answer{words: []string{"a", "b"}}
	shows("a b", 1)

	// What it had is out of date by an unknown amount after a failure, until the user asks again.
	again()
	fails("not now")
	if app.Exists("text:a b") {
		t.Error("the content stays beside the failure")
	}
	app.Press("id:retry")
	shows("a b", 2)
	answers <- answer{}
	app.WaitFor("text:Nothing here", wait)
	app.Post(func() { words.Mutate([]string{"c"}) })
	shows("c", 3)
}
