package workers

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"

	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// GuardScope is what of a script an application of Access guards.
type GuardScope uint8

const (
	// GuardAll is every address that leads to the script: workers.dev, custom domains, routes and the URLs of its versions.
	GuardAll GuardScope = iota
	// GuardVersions is the URLs of its versions alone.
	GuardVersions
	// GuardHost is a hostname on workers.dev, or a pattern of them.
	GuardHost
)

// Guard is an application of Access that people have to pass before they reach a script. Where there are several, Cloudflare goes by the one of a hostname, then by the script's own, then by that of the whole account.
type Guard struct {
	App   access.App
	Scope GuardScope
	// Own is whether it names this script, unlike one of all the account's scripts and one of a hostname. Only such a one is Unguard's to change.
	Own bool
	// Host is what a GuardHost guards.
	Host string
	// Shared is whether the application guards more than this script, for which Unguard leaves it.
	Shared bool
}

// Opens reports whether the application asks nobody to sign in, as one that makes an exception of a script when all of the account's are guarded.
func (g Guard) Opens() bool {
	return len(g.App.Policies) > 0 && !slices.ContainsFunc(g.App.Policies, func(p access.Policy) bool { return p.Action != access.Bypass })
}

// owns reports whether d is the script with the ID tag, or its versions.
func owns(d access.Destination, tag string) bool {
	return (d.Type == access.Worker || d.Type == access.WorkerPreviews) && d.Address == tag
}

// Guards returns the applications of Access in front of the script. Those on a custom domain or a route's hostname are not among them.
func (c *Client) Guards(ctx context.Context, accountID, script string) ([]Guard, error) {
	tag, err := c.identity(ctx, accountID, script)
	if err != nil {
		return nil, err
	}
	apps, err := c.access.Apps(ctx, accountID)
	if err != nil {
		return nil, err
	}
	host, err := c.devHost(ctx, accountID, script)
	if err != nil {
		return nil, err
	}
	var list []Guard
	for _, app := range apps {
		if app.Type != access.SelfHosted {
			continue
		}
		shared := slices.ContainsFunc(app.Destinations, func(d access.Destination) bool { return !owns(d, tag) })
		for _, d := range app.Destinations {
			g := Guard{App: app, Own: owns(d, tag), Shared: shared}
			switch {
			case g.Own && d.Type == access.Worker, d.Type == access.AllWorkers:
			case g.Own, d.Type == access.AllWorkerPreviews:
				g.Scope = GuardVersions
			case d.Type == access.Public && coversHost(d.Address, host):
				g.Scope, g.Host = GuardHost, d.Address
			default:
				continue
			}
			list = append(list, g)
		}
	}
	return list, nil
}

// identity is tag, read anew: an application with the ID of a script that was deleted and made again would guard nothing.
func (c *Client) identity(ctx context.Context, accountID, script string) (string, error) {
	if _, err := c.List(ctx, accountID); err != nil {
		return "", err
	}
	tag, err := c.tag(ctx, accountID, script)
	if errors.Is(err, ErrNoBuilds) {
		return "", errors.New("the account has no Worker called " + script)
	}
	return tag, err
}

// devHost is the script's address on workers.dev, empty while the account has no subdomain.
func (c *Client) devHost(ctx context.Context, accountID, script string) (string, error) {
	account, err := c.subdomain.Get(ctx, cfworkers.SubdomainGetParams{AccountID: cloudflare.F(accountID)})
	if session.KindOf(err) == session.KindNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return WorkersDev{Subdomain: account.Subdomain}.Host(script), nil
}

// coversHost reports whether address, a hostname with a path or without one in which a * stands for any text, is about host or the address of a version there.
func coversHost(address, host string) bool {
	if host == "" {
		return false
	}
	pattern, _, _ := strings.Cut(address, "/")
	for _, name := range []string{host, "01234567-" + host} {
		if ok, _ := path.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

// Guard puts an application of Access in front of the script, or of its versions' URLs alone, so that only those policy lets in reach it. policy is a reusable one of the account, or a new one of the application's own when it has no ID. Access refuses WebSocket connections to a script guarded this way.
func (c *Client) Guard(ctx context.Context, accountID, script string, versionsOnly bool, policy access.Policy) (Guard, error) {
	tag, err := c.identity(ctx, accountID, script)
	if err != nil {
		return Guard{}, err
	}
	g := Guard{Own: true}
	to := access.Destination{Type: access.Worker, Address: tag}
	if versionsOnly {
		g.Scope, to.Type = GuardVersions, access.WorkerPreviews
	}
	g.App, err = c.access.CreateApp(ctx, accountID, access.App{Name: "Access for " + script, Launcher: true, Destinations: []access.Destination{to}, Policies: []access.Policy{policy}})
	return g, err
}

// Unguard takes the script out of the application id, and deletes that when it guards nothing else. One that does not name the script stays as it is.
func (c *Client) Unguard(ctx context.Context, accountID, script, id string) error {
	tag, err := c.identity(ctx, accountID, script)
	if err != nil {
		return err
	}
	app, err := c.access.App(ctx, accountID, id)
	if err != nil {
		return session.Gone(err)
	}
	mine := func(d access.Destination) bool { return owns(d, tag) }
	if !slices.ContainsFunc(app.Destinations, mine) {
		return nil
	}
	if !slices.ContainsFunc(app.Destinations, func(d access.Destination) bool { return !mine(d) }) {
		return c.access.DeleteApp(ctx, accountID, id)
	}
	_, err = c.access.UpdateApp(ctx, accountID, id, func(a *access.App) error {
		a.Destinations = slices.DeleteFunc(a.Destinations, mine)
		return nil
	})
	return err
}
