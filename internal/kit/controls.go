package kit

import (
	"math/bits"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Search is a filter field over a table, kept in query.
func Search(cx *core.Scope, query *core.Signal[string], placeholder string) core.Node {
	if placeholder == "" {
		placeholder = locales.Search(cx)
	}
	field := new(core.Ref)
	in := ui.Input{Ref: field, Value: query.Get, OnChange: query.Set, Placeholder: placeholder, Label: placeholder, Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch,
		NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "search", StyleFunc: func() core.Style {
			s := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
			if cx.Env().Window().Width >= CompactWidth {
				s.MaxWidth = core.Pt(320)
			}
			return s
		}}
	return offered{Node: in, command: CommandFind, title: func() string { return placeholder }, run: func() {
		field.Focus()
		field.SelectAll()
	}}
}

// Bar is the row of a page's filters, between its title and its table.
func Bar(children ...core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, Padding: core.Edges{Top: 10, Right: Gutter, Bottom: 8, Left: Gutter}}, children...)
}

// Matcher holds a normalized search query for repeated matching across many rows.
type Matcher struct {
	query     string
	ascii     bool
	anchorPos int
}

type cachedMatcher struct {
	raw string
	m   Matcher
}

var lastMatcher atomic.Pointer[cachedMatcher]

// NewMatcher prepares query once for matching against many rows.
func NewMatcher(query string) Matcher {
	if query == "" {
		return Matcher{anchorPos: -1}
	}
	if c := lastMatcher.Load(); c != nil && c.raw == query {
		return c.m
	}
	q := strings.ToLower(strings.TrimSpace(input.Narrow(query)))
	ascii := isASCII(q)
	anchor := -1
	if ascii {
		for i := len(q) - 1; i >= 0; i-- {
			if q[i] < 'a' || q[i] > 'z' {
				anchor = i
				break
			}
		}
	}
	m := Matcher{query: q, ascii: ascii, anchorPos: anchor}
	lastMatcher.Store(&cachedMatcher{raw: query, m: m})
	return m
}

// Empty reports whether m matches every row.
func (m Matcher) Empty() bool { return m.query == "" }

// Match reports whether any of fields holds m's query, whatever its case.
func (m Matcher) Match(fields ...string) bool {
	if m.query == "" {
		return true
	}
	for _, f := range fields {
		if m.MatchOne(f) {
			return true
		}
	}
	return false
}

// MatchSlice reports whether any element of fields holds m's query, whatever its case.
func (m Matcher) MatchSlice(fields []string) bool {
	if m.query == "" {
		return true
	}
	for _, f := range fields {
		if m.MatchOne(f) {
			return true
		}
	}
	return false
}

// MatchOne reports whether field holds m's query, whatever its case.
func (m Matcher) MatchOne(field string) bool {
	if m.query == "" {
		return true
	}
	if m.ascii {
		// ASCII bytes never appear inside multi-byte UTF-8 sequences, so a direct ASCII match is valid without checking isASCII first.
		if containsFoldASCII(field, m.query, m.anchorPos) {
			return true
		}
		if isASCII(field) {
			return false
		}
	}
	return strings.Contains(strings.ToLower(input.Narrow(field)), m.query)
}

// Filter returns the elements of items that match query according to keep, or items itself when query is empty or every item matches.
func Filter[T any](items []T, query string, keep func(Matcher, T) bool) []T {
	m := NewMatcher(query)
	if m.Empty() {
		return items
	}
	return FilterFunc(items, func(item T) bool { return keep(m, item) })
}

// FilterFunc returns the elements of items for which keep reports true, reusing items with zero allocations when every element matches and allocating an exact-sized slice otherwise.
func FilterFunc[T any](items []T, keep func(T) bool) []T {
	n := len(items)
	if n == 0 {
		return items
	}
	words := (n + 63) >> 6
	var stackBits [64]uint64
	var mask []uint64
	if words <= len(stackBits) {
		mask = stackBits[:words]
	} else {
		mask = make([]uint64, words)
	}
	matched := 0
	for i := range items {
		if keep(items[i]) {
			mask[i>>6] |= 1 << (uint(i) & 63)
			matched++
		}
	}
	if matched == 0 {
		return nil
	}
	if matched == n {
		return items
	}
	out := make([]T, 0, matched)
	for w, word := range mask {
		base := w << 6
		for word != 0 {
			tz := bits.TrailingZeros64(word)
			out = append(out, items[base+tz])
			word &= word - 1
		}
	}
	return out
}

// Matches reports whether any of fields holds query, whatever its case; an empty query matches all.
func Matches(query string, fields ...string) bool {
	if query == "" {
		return true
	}
	return NewMatcher(query).Match(fields...)
}

func isASCII(s string) bool {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if (s[i] | s[i+1] | s[i+2] | s[i+3] | s[i+4] | s[i+5] | s[i+6] | s[i+7]) >= 0x80 {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// containsFoldASCII reports whether pure-ASCII s contains lowercase pure-ASCII sub, ignoring ASCII letter case.
func containsFoldASCII(s, sub string, anchorPos int) bool {
	n := len(sub)
	if n == 0 {
		return true
	}
	if n > len(s) {
		return false
	}
	limit := len(s) - n
	if anchorPos >= 0 {
		c := sub[anchorPos]
		if n == 1 {
			return strings.IndexByte(s, c) >= 0
		}
		for i := 0; i <= limit; {
			off := strings.IndexByte(s[i+anchorPos:limit+anchorPos+1], c)
			if off < 0 {
				return false
			}
			i += off
			if matchFoldTailASCII(s[i:i+n], sub) {
				return true
			}
			i++
		}
		return false
	}
	c0 := sub[0]
	for i := 0; i <= limit; i++ {
		if (s[i] | 0x20) != c0 {
			continue
		}
		if matchFoldTailASCII(s[i+1:i+n], sub[1:]) {
			return true
		}
	}
	return false
}

func matchFoldTailASCII(s, sub string) bool {
	for i := 0; i < len(sub); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != sub[i] {
			return false
		}
	}
	return true
}

// CopyButton copies what text returns now, and says so. name is what it copies, to tell it from the others of its page.
func CopyButton(cx *core.Scope, name string, text func() string) core.Node {
	return CopyCell(cx, func() string { return name }, text)
}

// CopyCell is a CopyButton in a table's row, which follows its cell to other items.
func CopyCell(cx *core.Scope, name, text func() string) core.Node {
	return ui.IconButton{Icon: copyIcon, LabelFunc: func() string { return locales.Copy(cx, name()) }, OnPress: func() { copyText(cx, core.Untracked(cx, text)) }}
}

// Shared is what copies something meant for others, such as a link or a host's address, with a button on phones and tablets that hands it to another app. It is not for a secret, nor for what means something to Cloudflare alone, such as an ID.
func Shared(cx *core.Scope, name string, text func() string) core.Node {
	if os := core.Untracked(cx, func() core.OS { return cx.Env().OS() }); os != core.OSIOS && os != core.OSAndroid {
		return CopyButton(cx, name, text)
	}
	button := new(core.Ref)
	return core.HStack(core.Style{Gap: 2, FlexShrink: core.NoShrink}, CopyButton(cx, name, text), core.View{Ref: button, Children: []core.Node{
		ui.IconButton{Icon: shareIcon, Label: locales.Share(cx, name), TestID: "share", OnPress: func() {
			cx.Share(core.ShareOptions{Text: core.Untracked(cx, text), Anchor: button}, func(_ bool, err error) { Fail(cx, err) })
		}}}})
}

func copyText(cx *core.Scope, text string) {
	cx.SetClipboard(text)
	Notify(cx, locales.Copied(cx))
}

// Value is a FormSection's row of something to read and copy, such as an ID.
func Value(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Value: text, Control: CopyButton(cx, title, text)}
}

// Aside is a word or a number, such as a share, for a FormRow's Control that has more in it or a width of its own.
func Aside(text func() string) core.Node {
	return core.Text{ContentFunc: text, MaxLines: 1, Style: core.Style{FontSize: 13, Color: core.ColorTextMuted}}
}

// DeleteLabel, SaveLabel and CancelLabel are the words of actions the views draw themselves.
func DeleteLabel(cx *core.Scope) string { return locales.Delete(cx) }

func SaveLabel(cx *core.Scope) string { return locales.Save(cx) }

func CancelLabel(cx *core.Scope) string { return locales.Cancel(cx) }

// More is a page's menu of the actions too rare for a button, open while open holds.
func More(open *core.Signal[bool], label string, items ...core.Node) ui.Menu {
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "more",
		Trigger: ui.Button{Icon: moreIcon, Label: label, Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items}
}

// Choice is an action of a MoreWhile menu, there while When holds.
type Choice struct {
	When func() bool
	Item core.Node
}

// MoreWhile is More for something whose actions change with its state. The menu shows while any of them applies, and stays in place when one comes or goes while it is open: built anew, it would lose a press on it and the item the keys are on.
func MoreWhile(label string, choices ...Choice) core.Node {
	items := make([]core.Node, len(choices))
	for i, c := range choices {
		items[i] = core.Show{When: c.When, Then: func(*core.Scope) core.Node { return c.Item }}
	}
	return core.Show{When: func() bool { return slices.ContainsFunc(choices, func(c Choice) bool { return c.When() }) },
		Then: func(cx *core.Scope) core.Node { return More(core.NewSignal(cx, false), label, items...) }}
}

// Row is a row that opens something, called by all it shows, with more for what its Control says: ui.FormRow is called by its title alone.
func Row(r ui.FormRow, more ...func() string) ui.FormRow {
	r.LabelFunc = func() string {
		var said []string
		add := func(text string, now func() string) {
			if now != nil {
				text = now()
			}
			if text != "" {
				said = append(said, text)
			}
		}
		add(r.Title, r.TitleFunc)
		add(r.Detail, r.DetailFunc)
		add("", r.Value)
		for _, now := range more {
			add("", now)
		}
		return strings.Join(said, ", ")
	}
	return r
}
