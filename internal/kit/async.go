package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Async shows a Resource: a placeholder while it first loads, why it failed with a Retry button, Empty when there is nothing in it, and Then otherwise. A refresh keeps what shows until its answer comes.
type Async[T any] struct {
	Resource *core.Resource[T]
	// IsEmpty and Empty replace Then for a value with nothing to show.
	IsEmpty func(T) bool
	Empty   core.Node
	// Then builds the content once; get follows later loads.
	Then func(cx *core.Scope, get func() T) core.Node
	// Style is the box's of the placeholder and the failure, which fill the page unless it says otherwise.
	Style core.Style
}

type asyncState uint8

const (
	asyncLoading asyncState = iota
	asyncFailed
	asyncEmpty
	asyncReady
)

// Render implements core.Node.
func (a Async[T]) Render(cx *core.Scope) core.Node {
	return loader{
		state: func() asyncState {
			// A failed load keeps the last value, which is out of date by an unknown amount: the failure shows instead.
			if a.Resource.State() == core.ResourceErrored {
				return asyncFailed
			}
			v, ok := a.Resource.Get()
			switch {
			case !ok:
				return asyncLoading
			case a.IsEmpty != nil && a.IsEmpty(v):
				return asyncEmpty
			}
			return asyncReady
		},
		then: func(cx *core.Scope) core.Node {
			return a.Then(cx, func() T { v, _ := a.Resource.Get(); return v })
		},
		err: a.Resource.Err, retry: a.Resource.Refetch, empty: a.Empty, style: a.Style,
	}.render(cx)
}

// loader is an Async without the type of what it loads, so that a program has it once, as it has table.
type loader struct {
	state func() asyncState
	then  func(cx *core.Scope) core.Node
	err   func() error
	retry func()
	empty core.Node
	style core.Style
}

func (l loader) render(cx *core.Scope) core.Node {
	state := core.NewMemo(cx, l.state)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch state.Get() {
		case asyncFailed:
			return core.VStack(core.Style{Padding: core.All(Gutter), FlexGrow: 1}.Merge(l.style), Failure(cx, l.err, l.retry))
		case asyncEmpty:
			return l.empty
		case asyncReady:
			return l.then(cx)
		}
		return core.VStack(core.Style{Padding: core.All(Gutter), FlexGrow: 1}.Merge(l.style), ui.Skeleton{Lines: 5, Label: locales.Loading(cx), TestID: "loading"})
	})
}

// Settle shows v, which a change answered with, in r. What r loads meanwhile may have been answered before the change and would take it back, so it is asked for anew.
func Settle[T any](cx *core.Scope, r *core.Resource[T], v T) {
	loading := core.Untracked(cx, r.Loading)
	r.Mutate(v)
	if loading {
		r.Refetch()
	}
}

// Put shows v, which a change answered with, in the place of what r has under the same key, and does nothing when r has none. The caller then loads r again: who opens v before that answer comes would otherwise start from what it was, and be told that somebody else changed it.
func Put[T any, K comparable](cx *core.Scope, r *core.Resource[[]T], v T, key func(T) K) {
	list := core.Untracked(cx, func() []T { list, _ := r.Get(); return list })
	i := slices.IndexFunc(list, func(o T) bool { return key(o) == key(v) })
	if i < 0 {
		return
	}
	list = slices.Clone(list)
	list[i] = v
	r.Mutate(list)
}

// Failure says why a load failed, with a button to try again.
func Failure(cx *core.Scope, err func() error, retry func()) core.Node {
	return core.View{TestID: "failure", Role: core.RoleAlert, Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12},
		Children: []core.Node{
			core.Icon{SVGFunc: errorIcon, Style: core.Style{Width: core.Pt(24), Height: core.Pt(24), Color: core.ColorDanger}},
			core.Text{ContentFunc: func() string {
				if e := err(); e != nil {
					return Explain(cx, e)
				}
				return ""
			}, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(420)}), TestID: "failure-text"},
			ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, OnPress: retry, TestID: "retry"},
		}}
}

// Trouble is a line that says what failed beside the content that is still there, with a button to try again.
func Trouble(cx *core.Scope, err func() error, retry func()) core.Node {
	return core.Show{When: func() bool { return err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.View{Role: core.RoleAlert, TestID: "trouble", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.NoShrink, Padding: core.Symmetric(6, Gutter), Background: core.ColorDanger.Faded(0.08)},
			Children: []core.Node{
				core.Text{ContentFunc: func() string {
					if e := err(); e != nil {
						return Explain(cx, e)
					}
					return ""
				}, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: core.ColorDanger})},
				ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, OnPress: retry, TestID: "try-again"},
			}}
	}}
}

// Blank is a page with nothing in it yet: an icon and a title, with the action that adds the first item.
type Blank struct {
	Icon   func() *core.SVG
	Title  string
	Action core.Node
	TestID string
}

// Render implements core.Node.
func (b Blank) Render(cx *core.Scope) core.Node {
	// It takes the place of rows after a search or an answer, while the focus is elsewhere.
	cx.Announce(b.Title)
	children := []core.Node{
		core.Icon{SVGFunc: b.Icon, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), Color: ui.ColorFaint}},
		core.Text{Content: b.Title, Style: ui.TypeTitle.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter})},
	}
	if b.Action != nil {
		children = append(children, b.Action)
	}
	return core.View{TestID: b.TestID, Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12, Padding: core.All(Gutter)}, Children: children}
}
