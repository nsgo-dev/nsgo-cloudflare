package console

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// Leaver asks before an app takes away a view of this module that would lose something by it, such as text not saved or a file on its way: before the app signs out, closes the page the view stands in, or quits. It is a node of its own, the question, which the app renders once beside the view.
type Leaver struct {
	cx      *core.Scope
	holds   *kit.Holds
	confirm *kit.Confirm
}

// NewLeaver returns the leaver of the views built under cx, the console or a service's own.
func NewLeaver(cx *core.Scope) *Leaver {
	l := &Leaver{cx: cx, holds: &kit.Holds{}, confirm: kit.NewConfirm(cx)}
	// What one inside holds, such as the console's, holds those around it.
	kit.Hold(cx, l.holds.Any)
	kit.HoldsKey.Provide(cx, l.holds)
	return l
}

// Unsaved reports whether the views would lose something now.
func (l *Leaver) Unsaved() bool { return core.Untracked(l.cx, l.holds.Any) }

// Ask runs leave, at once when nothing would be lost, and otherwise once the user agrees.
func (l *Leaver) Ask(leave func()) {
	if !l.Unsaved() {
		leave()
		return
	}
	l.confirm.Ask(locales.LeaveTitle(l.cx), locales.LeaveText(l.cx), locales.Leave(l.cx), func(context.Context) error { return nil }, leave)
}

// Render implements core.Node.
func (l *Leaver) Render(*core.Scope) core.Node { return l.confirm }
