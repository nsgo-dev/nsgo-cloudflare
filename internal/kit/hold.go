package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
)

// Holds is what the views inside would lose by going away, such as text not saved or a file on its way.
type Holds struct{ held []*func() bool }

// HoldsKey is provided by what replaces views, such as the console, to ask first.
var HoldsKey = core.NewKey[*Holds]("nsgo-cloudflare holds", nil)

// Any reports whether something would be lost now.
func (h *Holds) Any() bool {
	return slices.ContainsFunc(h.held, func(lost *func() bool) bool { return (*lost)() })
}

// Hold says that cx's view loses something by going away while lost holds. Where nothing asks, it only keeps the view as Steady does.
func Hold(cx *core.Scope, lost func() bool) {
	Steady(cx, lost)
	h := HoldsKey.Use(cx)
	if h == nil {
		return
	}
	one := &lost
	h.held = append(h.held, one)
	cx.Cleanup(func() { h.held = slices.DeleteFunc(h.held, func(o *func() bool) bool { return o == one }) })
}
