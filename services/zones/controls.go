package zones

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// saveTimeout bounds a change that goes on after its page is gone.
const saveTimeout = 30 * time.Second

// stackKey holds the scope of the pages' stack, which is there to show a refusal after the page it came from is gone.
var stackKey = core.NewKey[*core.Scope]("nsgo-cloudflare website pages", nil)

// settings are a page's controls over zone settings. A control changes at once, and goes back with Cloudflare's reason when the change is refused.
type settings struct {
	cx *core.Scope
	// stack outlives cx where the page is one of a stack, and is cx otherwise.
	stack    *core.Scope
	client   *Client
	zoneID   string
	ids      []string
	resource *core.Resource[map[string]Setting]
	// drafts are the values shown before Cloudflare confirmed them.
	drafts *core.Signal[map[string]string]
	// wanted are the values to send, of the settings with a change on its way. A setting's changes go one after the other, off the graph's goroutine, so that they all arrive after the page is gone too.
	mu     sync.Mutex
	wanted map[string]string
	// noticed is set where a notice says why none can be read, so that the rows need not.
	noticed bool
}

func newSettings(cx *core.Scope, client *Client, zoneID string, ids ...string) *settings {
	s := &settings{cx: cx, client: client, zoneID: zoneID, ids: ids, drafts: core.NewSignalFunc(cx, map[string]string{}, nil), wanted: map[string]string{}, stack: stackKey.Use(cx)}
	if s.stack == nil {
		s.stack = cx
	}
	s.resource = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (map[string]Setting, error) {
		return client.Settings(ctx, zoneID, ids...)
	})
	return s
}

// busy holds a reload back while a change is on its way, which would show the value from before it.
func (s *settings) busy() bool { return s.resource.Loading() || len(s.drafts.Get()) > 0 }

// setting is the setting id as last read; ok is false before that.
func (s *settings) setting(id string) (Setting, bool) {
	all, ok := s.resource.Get()
	return all[id], ok
}

// value is what the setting's control shows.
func (s *settings) value(id string) string {
	if v, ok := s.drafts.Get()[id]; ok {
		return v
	}
	v, _ := s.setting(id)
	return v.Value
}

func (s *settings) locked(id string) bool {
	v, ok := s.setting(id)
	return !ok || !v.Editable
}

// refused reports whether Cloudflare let none of the settings be read, which a notice says once rather than every row.
func (s *settings) refused() bool {
	all, ok := s.resource.Get()
	return ok && !slices.ContainsFunc(slices.Collect(maps.Values(all)), func(v Setting) bool { return v.Err == nil })
}

// reason is why the setting cannot be changed, empty when it can or a notice says it.
func (s *settings) reason(id string) string {
	if err := s.resource.Err(); err != nil {
		return kit.Explain(s.cx, err)
	}
	v, ok := s.setting(id)
	switch {
	case !ok || v.Editable || s.noticed && s.refused():
		return ""
	case v.Err != nil:
		return kit.Explain(s.cx, v.Err)
	}
	return locales.Locked(s.cx)
}

// change shows value and sends it. What the user picks while a change is on its way goes after it, only the last of it.
func (s *settings) change(id, value string) {
	if value == core.Untracked(s.cx, func() string { return s.value(id) }) {
		return
	}
	s.draft(id, &value)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, going := s.wanted[id]
	s.wanted[id] = value
	if !going {
		// Leaving the page must not take back a change it already shows.
		go s.send(context.WithoutCancel(s.cx.Context()), id)
	}
}

// draft shows value in place of the setting's own, which nil shows again.
func (s *settings) draft(id string, value *string) {
	drafts := maps.Clone(s.drafts.GetUntracked())
	delete(drafts, id)
	if value != nil {
		drafts[id] = *value
	}
	s.drafts.Set(drafts)
}

// send sends what is wanted of the setting id until Cloudflare answered the last of it.
func (s *settings) send(ctx context.Context, id string) {
	for last := false; !last; {
		s.mu.Lock()
		value := s.wanted[id]
		s.mu.Unlock()
		request, cancel := context.WithTimeout(ctx, saveTimeout)
		saved, err := s.client.Set(request, s.zoneID, id, value)
		cancel()
		s.mu.Lock()
		if last = s.wanted[id] == value; last {
			delete(s.wanted, id)
		}
		s.mu.Unlock()
		s.stack.Post(func() { s.answered(id, saved, err, last) })
	}
}

// settle shows saved, which a change answered with.
func (s *settings) settle(saved Setting) {
	all, _ := s.resource.Get()
	all = maps.Clone(all)
	all[saved.ID] = saved
	kit.Settle(s.cx, s.resource, all)
}

// answered shows what Cloudflare said to a change: its new value, or why the last one was refused.
func (s *settings) answered(id string, saved Setting, failed error, last bool) {
	if s.cx.Disposed() {
		if last {
			kit.Fail(s.stack, failed)
		}
		return
	}
	if failed == nil {
		s.settle(saved)
	}
	s.mu.Lock()
	_, going := s.wanted[id]
	s.mu.Unlock()
	if !going {
		s.draft(id, nil)
	}
	if last {
		kit.Fail(s.cx, failed)
	}
}

// toggle is a row with a switch over a setting that is on or off.
func (s *settings) toggle(title, id string) core.Node {
	shown := func() string { return s.value(id) }
	// A setting can be on in more ways than one: TLS 1.3 is with 0-RTT, which "on" would turn off.
	last := On
	return s.switchRow(title, id, func() bool { v := shown(); return v != "" && v != Off }, func(on bool) {
		if on {
			s.change(id, last)
			return
		}
		if v := core.Untracked(s.cx, shown); v != "" && v != Off {
			last = v
		}
		s.change(id, Off)
	})
}

func (s *settings) switchRow(title, id string, on func() bool, set func(bool)) core.Node {
	return ui.FormRow{Title: title, DetailFunc: func() string { return s.reason(id) }, TestID: id + "-row",
		Control: ui.Switch{Label: title, Checked: on, OnChange: set, Disabled: func() bool { return s.locked(id) }, TestID: id}}
}

// choice is a row with a menu of a setting's values. A value that is none of options, set by the API, shows as it is.
func (s *settings) choice(title, id string, options []ui.Option[string]) core.Node {
	shown := func() []ui.Option[string] {
		v := s.value(id)
		if v == "" || slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == v }) {
			return options
		}
		return append(slices.Clone(options), ui.Option[string]{Value: v, Label: v})
	}
	return ui.FormRow{Title: title, DetailFunc: func() string { return s.reason(id) }, TestID: id + "-row",
		Control: ui.Select[string]{OptionsFunc: shown, Value: func() string { return s.value(id) }, OnChange: func(v string) { s.change(id, v) }, Label: title, Placeholder: "—",
			Disabled: func() bool { return s.locked(id) }, Style: core.Style{Width: core.Pt(190)}, TestID: id}}
}

// notice says once that none of the settings can be read.
func (s *settings) notice() core.Node {
	return core.Show{When: s.refused, Then: func(cx *core.Scope) core.Node {
		why := func() string {
			all, _ := s.resource.Get()
			if v := all[s.ids[0]]; v.Err != nil {
				return kit.Explain(cx, v.Err)
			}
			return ""
		}
		return warning(lucide.LockKeyhole, "refused", why)
	}}
}

// warning is what to know before the controls beside it, in a frame.
func warning(icon func() *core.SVG, testID string, text func() string) core.Node {
	return core.View{TestID: testID, Role: core.RoleAlert, Style: core.Style{Direction: core.Row, Gap: 10, Padding: core.Symmetric(10, 12), CornerRadius: ui.RadiusCard, BorderWidth: 1, BorderColor: ui.ColorLine}, Children: []core.Node{
		core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Margin: core.Edges{Top: 1}, FlexShrink: core.NoShrink, Color: core.ColorWarning}},
		core.Text{ContentFunc: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorText, FlexShrink: core.Shrink(1)})},
	}}
}

// page is a sub-page whose settings fill it: a header with Refresh and the way to dash, its address in Cloudflare's dashboard, over the sections, which build after the first load.
func (s *settings) page(cx *core.Scope, title, testID, dash string, back func(), refresh func(), sections func(cx *core.Scope) []core.Node) core.Node {
	s.noticed = true
	return kit.Single(cx, kit.Page{Title: title, Back: back, TestID: testID,
		Actions: []core.Node{kit.Refresh(cx, s.busy, func() {
			s.resource.Refetch()
			if refresh != nil {
				refresh()
			}
		}), kit.DashboardMenu(cx, dash)},
		Body: kit.Async[map[string]Setting]{Resource: s.resource, Then: func(cx *core.Scope, _ func() map[string]Setting) core.Node {
			return kit.Scroll(append([]core.Node{s.notice()}, sections(cx)...)...)
		}}})
}
