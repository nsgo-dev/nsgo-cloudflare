package main

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// addresses is the service for console.View.
func addresses() console.Service {
	word := func(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }
	return console.Service{
		ID: "addresses", Section: word("Origin"), Title: word("Cloudflare IPs"), Icon: lucide.Network,
		// Anyone may read these. A service whose requests need a permission names it in Permissions, for console.SignIn to ask for.
		View: func(s *session.Session, _ session.Account) core.Node { return View{Session: s} },
	}
}

// View lists the addresses, for the firewall of an origin that Cloudflare alone should reach.
type View struct{ Session *session.Session }

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node {
	ranges := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]string, error) {
		r, err := Client{v.Session}.Ranges(ctx)
		return slices.Concat(r.IPv4, r.IPv6), err
	})
	all := func() []string { list, _ := ranges.Get(); return list }
	// The page is built anew as these change, and a refresh keeps the list where it is.
	loaded := core.NewMemo(cx, func() bool { _, ok := ranges.Get(); return ok })
	failed := core.NewMemo(cx, func() bool { return ranges.State() == core.ResourceErrored })
	return console.Page{
		Title: "Cloudflare IPs",
		Actions: []core.Node{
			ui.IconButton{Icon: lucide.Copy, Label: "Copy all", TestID: "copy", Disabled: func() bool { return len(all()) == 0 }, OnPress: func() { cx.SetClipboard(strings.Join(core.Untracked(cx, all), "\n")) }},
			ui.IconButton{Icon: lucide.RefreshCw, Label: "Refresh", OnPress: ranges.Refetch},
		},
		Body: core.Dynamic(func(*core.Scope) core.Node {
			switch {
			case failed.Get():
				return core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(16), Gap: 12},
					core.Text{ContentFunc: func() string { return console.Explain(cx, ranges.Err()) }, Role: core.RoleAlert, TestID: "failure"},
					ui.Button{Text: "Try again", OnPress: ranges.Refetch, TestID: "retry"})
			case loaded.Get():
				return ui.List{Label: "Cloudflare IPs", Count: func() int { return len(all()) }, Style: ui.FillRest, TestID: "ranges",
					Row: func(_ *core.Scope, row core.ListRow) core.Node {
						return core.Text{ContentFunc: func() string { return all()[row.Index()] }, Style: ui.TypeBody}
					}}
			}
			return core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, ui.Spinner{Label: "Loading"})
		}),
	}
}
