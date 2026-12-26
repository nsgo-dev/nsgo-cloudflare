package tunnels

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// watchEvery is how often the tunnels are asked for while the user is elsewhere and wants to hear of one that goes down.
const watchEvery = time.Minute

// watch tells of a tunnel that shows, in the list or on its page, and goes down while nobody looks.
func (p *page) watch() {
	task := kit.NewTask(p.cx)
	kit.WhileAway(p.cx, watchEvery, func() {
		var now []Tunnel
		task.RunQuiet(func(ctx context.Context) (err error) {
			now, err = p.client.List(ctx, p.AccountID)
			return err
		}, func() {
			before := core.Untracked(p.cx, func() []Tunnel { list, _ := p.tunnels.Get(); return list })
			for _, t := range now {
				if t.Status == Down && p.showsUp(before, t.ID) {
					kit.Tell(p.cx, kit.Ended{ID: "tunnel/" + t.ID, Title: core.Untracked(p.cx, func() string { return locales.WentDown(p.cx, t.Name) }), Failed: true})
				}
			}
			kit.Settle(p.cx, p.tunnels, now)
			if d := p.detail; d != nil {
				d.tunnel.Refetch()
				d.connectors.Refetch()
			}
		})
	})
}

// showsUp reports whether the user left the tunnel called id in sight and connected.
func (p *page) showsUp(before []Tunnel, id string) bool {
	if routes := core.Untracked(p.cx, p.nav.Routes); len(routes) > 0 {
		if top := routes[len(routes)-1]; top.networks || top.tunnel.ID != "" && top.tunnel.ID != id {
			return false
		}
	}
	for _, t := range before {
		if t.ID == id {
			return t.Status.Connected()
		}
	}
	return false
}
