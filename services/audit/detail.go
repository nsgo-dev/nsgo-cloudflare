package audit

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit/locales"
)

const (
	// shortValue is how many letters fit beside a row's title on a phone.
	shortValue = 26
	// longValue and longBody are how much of a value shows; the copy button has the rest.
	longValue = 500
	longBody  = 8000
	// maxChanges is how many changes show; the entry's JSON has the rest.
	maxChanges = 100
)

// previous is the last change before an entry, if Cloudflare knows of one.
type previous struct {
	entry Entry
	known bool
}

// detail is all there is to an entry.
func (p *page) detail(cx *core.Scope, e Entry) base.NavPage {
	what, on, who, how := &section{cx: cx}, &section{cx: cx, title: locales.Resource(cx)}, &section{cx: cx, title: locales.Actor(cx)}, &section{cx: cx, title: locales.Request(cx)}
	what.rows = append(what.rows, ui.FormRow{Title: locales.Result(cx), Control: resultBadge(cx, func() bool { return e.Failed })})
	what.add(locales.Action(cx), actionText(cx, e.Action))
	what.rows = append(what.rows, ui.FormRow{Title: locales.Time(cx), Value: func() string { return kit.Time(cx, e.Time) }, Control: kit.CopyButton(cx, locales.Time(cx), func() string { return e.Time.UTC().Format(time.RFC3339) })})
	what.add(locales.Id(cx), e.ID)

	who.add(locales.Email(cx), e.Actor.Email)
	who.add(locales.Ip(cx), e.Actor.IP)
	who.add(locales.Via(cx), contextText(cx, e.Actor.Context))
	who.add(locales.TokenName(cx), e.Actor.TokenName)
	who.add(locales.TokenId(cx), e.Actor.TokenID)
	who.add(locales.Type(cx), typeText(cx, e.Actor.Type))
	who.add(locales.Id(cx), e.Actor.ID)

	on.add(locales.Zone(cx), e.ZoneName)
	on.add(locales.Type(cx), e.Resource.Type)
	on.add(locales.Product(cx), e.Resource.Product)
	on.add(locales.Scope(cx), e.Resource.Scope)
	on.add(locales.Id(cx), e.Resource.ID)
	on.add(locales.ZoneId(cx), e.ZoneID)

	how.add(locales.Method(cx), e.Request.Method)
	how.add(locales.Address(cx), e.Request.URI)
	if e.Request.Status != 0 {
		how.add(locales.Status(cx), strconv.Itoa(e.Request.Status))
	}
	how.add(locales.Ray(cx), e.Request.Ray)
	how.add(locales.Agent(cx), e.Request.Agent)

	parts := []core.Node{what.node()}
	if e.Legacy {
		if list := Changes(e.Old, e.New); len(list) > 0 {
			parts = append(parts, changes(cx, locales.Changes(cx), list))
		}
	} else if !e.Failed && (e.Action == Updated || e.Action == Deleted) {
		parts = append(parts, p.compared(cx, e))
	}
	parts = append(parts, who.node(), on.node(), how.node(),
		body(cx, locales.RequestBody(cx), e.Request.Body, "request-body"), body(cx, locales.Answer(cx), e.Request.Answer, "answer"), body(cx, locales.Metadata(cx), e.Metadata, "metadata"))
	raw := ui.Button{Text: locales.CopyJson(cx), Variant: ui.ButtonSecondary, TestID: "copy-json", OnPress: func() {
		cx.SetClipboard(e.Raw)
		kit.Notify(cx, locales.CopiedJson(cx))
	}}
	return kit.Page{Title: whatText(cx, e), TestID: "entry-page", Back: func() { p.nav.Pop(1) }, Actions: []core.Node{raw}, Body: kit.Scroll(parts...)}.Screen(cx)
}

// section gathers the rows there is something to say in.
type section struct {
	cx    *core.Scope
	title string
	rows  []core.Node
}

func (s *section) add(title, text string) {
	if text == "" {
		return
	}
	value := func() string { return text }
	// The actor and the resource both have a type and an ID.
	name := strings.TrimSpace(s.title + " " + title)
	if utf8.RuneCountInString(text) <= shortValue {
		s.rows = append(s.rows, ui.FormRow{Title: title, Value: value, Control: kit.CopyButton(s.cx, name, value)})
		return
	}
	s.rows = append(s.rows, ui.FormRow{Title: title, Detail: clip(text, longValue), Control: kit.CopyButton(s.cx, name, value)})
}

func (s *section) node() core.Node {
	if len(s.rows) == 0 {
		return core.Group{}
	}
	return ui.FormSection{Title: s.title, Children: s.rows}
}

func clip(s string, most int) string {
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most]) + "…"
}

// body is JSON the entry holds, or nothing.
func body(cx *core.Scope, title, text, testID string) core.Node {
	if text == "" {
		return core.Group{}
	}
	return core.VStack(core.Style{Gap: 6},
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(0, kit.Gutter)},
			core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), Role: core.RoleHeader}, kit.CopyButton(cx, title, func() string { return text })),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(8, kit.Gutter)}, Children: []core.Node{
			core.Text{Content: clip(text, longBody), Label: title, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: testID}}})
}

// compared shows what e made of the resource as the last change before it left it, which takes another request.
func (p *page) compared(cx *core.Scope, e Entry) core.Node {
	earlier := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (previous, error) {
		old, err := p.client.Before(ctx, p.AccountID, e)
		if errors.Is(err, ErrNoBefore) {
			return previous{}, nil
		}
		return previous{old, err == nil}, err
	})
	note := func(text string) core.Node {
		return ui.FormSection{Title: locales.Changes(cx), Children: []core.Node{ui.FormRow{Title: text, TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "no-changes"}}}
	}
	return kit.Async[previous]{Resource: earlier, Style: core.Style{Padding: core.All(0), FlexGrow: 0}, Then: func(cx *core.Scope, get func() previous) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			old := get()
			if !old.known {
				return note(locales.NoBefore(cx))
			}
			list, told := ChangesSince(old.entry, e)
			if !told {
				return note(locales.NotLogged(cx))
			}
			if len(list) == 0 {
				return note(locales.NoDifference(cx, kit.Time(cx, old.entry.Time)))
			}
			return changes(cx, locales.ChangesSince(cx, kit.Time(cx, old.entry.Time)), list)
		})
	}}
}

// changes are old values with the new ones that took their place.
func changes(cx *core.Scope, title string, list []Change) core.Node {
	value := func(path, name, text string, faint bool) core.Node {
		style := ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
		if faint {
			style.Color = core.ColorTextMuted
		}
		line := []core.Node{core.Text{Content: name, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Width: core.Pt(36), FlexShrink: core.NoShrink})}}
		if text == "" {
			line = append(line, core.Text{Content: "—", Label: locales.Nothing(cx), Style: style})
		} else {
			line = append(line, core.Text{Content: clip(text, longValue), Selectable: core.SelectableOn, Style: style}, kit.CopyButton(cx, path+", "+name, func() string { return text }))
		}
		return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, MinHeight: core.Pt(28)}, line...)
	}
	var rows []core.Node
	for i, c := range list {
		if i == maxChanges {
			rows = append(rows, ui.FormRow{Title: locales.MoreChanges(cx, len(list)-i), TitleStyle: core.Style{Color: core.ColorTextMuted}})
			break
		}
		both := core.VStack(core.Style{Gap: 0, Width: core.Pct(100)}, value(c.Path, locales.Old(cx), c.Old, true), value(c.Path, locales.New(cx), c.New, false))
		rows = append(rows, ui.FormRow{Title: c.Path, Below: both, TestID: "change"})
	}
	return ui.FormSection{Title: title, Children: rows}
}
