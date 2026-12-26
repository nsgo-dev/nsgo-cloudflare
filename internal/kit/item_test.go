package kit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// shelf is a view of books whose list comes when load answers.
type shelf struct {
	item  string
	load  func() ([]string, error)
	nav   *base.Nav[string]
	books *core.Resource[[]string]
}

func (s *shelf) build(cx *core.Scope) core.Node {
	s.nav = base.NewNav(cx, "")
	s.books = core.NewResource(cx, nil, func(context.Context, struct{}, core.ResourceInfo) ([]string, error) { return s.load() })
	kit.Follow(cx, kit.Arrive(cx, s.item), s.nav, kit.Listed(s.books, func(b string) string { return b }), func(b string) kit.Item { return kit.Item{ID: b, Name: "Book " + b} })
	return s.nav.Stack(core.Style{FlexGrow: 1}, func(cx *core.Scope, b string, _ func() int) base.NavPage {
		title := "Shelf"
		if b != "" {
			title = "Book " + b
		}
		return kit.Page{Title: title}.Screen(cx)
	})
}

// visited starts s as something that shows it at item does, and gives what it hears.
func visited(t *testing.T, s *shelf, item string) (*nsgotest.App, *[]kit.Item) {
	var heard []kit.Item
	app := start(t, func(cx *core.Scope) core.Node {
		kit.VisitKey.Provide(cx, &kit.Visit{Item: item, Shows: func(i kit.Item) { heard = append(heard, i) }})
		return kit.Root(cx, s.build)
	})
	return app, &heard
}

func TestFollow(t *testing.T) {
	answer := make(chan []string)
	s := &shelf{item: "a", load: func() ([]string, error) { return <-answer, nil }}
	app, heard := visited(t, s, "b")
	app.WaitFor("text:Shelf", 5*time.Second)
	if len(*heard) != 0 {
		t.Errorf("before the list is there it tells %v", *heard)
	}
	answer <- []string{"a", "b"}
	app.WaitFor("text:Book b", 5*time.Second)
	app.Back()
	app.WaitUntil(5*time.Second, func() bool { return len(*heard) == 2 })
	if (*heard)[0] != (kit.Item{ID: "b", Name: "Book b"}) || (*heard)[1] != (kit.Item{}) {
		t.Errorf("it tells %v", *heard)
	}
	// Loading the list again leads nowhere.
	app.Post(s.books.Refetch)
	app.Settle()
	answer <- []string{"b"}
	app.WaitUntil(5*time.Second, func() bool { return !s.books.Loading() })
	if app.Exists("text:Book b") || len(*heard) != 2 {
		t.Error("the item opens again")
	}
}

// TestFollowElsewhere leaves a user alone who opened something else while the list was on its way.
func TestFollowElsewhere(t *testing.T) {
	answer := make(chan []string)
	s := &shelf{load: func() ([]string, error) { return <-answer, nil }}
	app, _ := visited(t, s, "b")
	app.WaitFor("text:Shelf", 5*time.Second)
	app.Post(func() { s.nav.Push("c") })
	app.WaitFor("text:Book c", 5*time.Second)
	answer <- []string{"b", "c"}
	app.WaitUntil(5*time.Second, func() bool { return !s.books.Loading() })
	app.Advance(time.Second)
	if !app.Exists("text:Book c") || app.Exists("text:Book b") {
		t.Error("the item stands over what the user opened")
	}
}

// TestFollowLater opens the item once a list that failed is there after all.
func TestFollowLater(t *testing.T) {
	fail := true
	s := &shelf{load: func() ([]string, error) {
		if fail {
			return nil, errors.New("no network")
		}
		return []string{"b"}, nil
	}}
	app, _ := visited(t, s, "b")
	app.WaitUntil(5*time.Second, func() bool { return s.books.State() == core.ResourceErrored })
	if app.Exists("text:Not found") {
		t.Error("a list that failed says that the item is gone")
	}
	fail = false
	app.Post(s.books.Refetch)
	app.WaitFor("text:Book b", 5*time.Second)
}

// TestFollowName opens an item by its name, which people know, and tells its ID.
func TestFollowName(t *testing.T) {
	app, heard := visited(t, &shelf{load: func() ([]string, error) { return []string{"a", "b"}, nil }}, "Book b")
	app.WaitFor("text:Book b", 5*time.Second)
	if last := (*heard)[len(*heard)-1]; last.ID != "b" {
		t.Errorf("it tells %v", *heard)
	}
}

func TestFollowGone(t *testing.T) {
	app, heard := visited(t, &shelf{load: func() ([]string, error) { return []string{"a"}, nil }}, "b")
	app.WaitFor("text:Not found", 5*time.Second)
	if len(*heard) != 1 || (*heard)[0] != (kit.Item{}) {
		t.Errorf("it tells %v", *heard)
	}
}

// TestFollowLanguage builds the view again for another language where the user is, and not at the item it started with.
func TestFollowLanguage(t *testing.T) {
	loads := 0
	s := &shelf{item: "a", load: func() ([]string, error) { loads++; return []string{"a", "b"}, nil }}
	app := start(t, s.build)
	built := func(n int) {
		app.WaitUntil(wait, func() bool { return loads == n && s.books.State() == core.ResourceReady })
		app.Settle()
	}
	app.WaitFor("text:Book a", wait)
	app.Back()
	app.WaitForGone("text:Book a", wait)
	speak(app, "zh-CN")
	built(2)
	if app.Exists("text:Book a") {
		t.Error("the item that the user left is open again")
	}
	app.Post(func() { s.nav.Push("b") })
	app.WaitFor("text:Book b", wait)
	speak(app, "en-US")
	built(3)
	app.WaitFor("text:Book b", wait)
}

// TestFollowQuiet passes over an item that may well not be there.
func TestFollowQuiet(t *testing.T) {
	s, gone := &shelf{load: func() ([]string, error) { return []string{"a"}, nil }}, false
	app := start(t, func(cx *core.Scope) core.Node {
		kit.VisitKey.Provide(cx, &kit.Visit{Item: "b", Quiet: true, Gone: func() { gone = true }})
		return kit.Root(cx, s.build)
	})
	app.WaitUntil(wait, func() bool { return s.books.State() == core.ResourceReady })
	app.Settle()
	if gone || app.Exists("text:Not found") {
		t.Error("the item is said to be gone")
	}
}
