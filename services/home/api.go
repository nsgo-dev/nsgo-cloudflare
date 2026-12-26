// Package home sums up an account: what its Workers and websites were asked for in the last day and what failed, and which websites, tunnels and Pages deployments need a look. Client is for a program's own use, View for an app's screen.
package home

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Numbers are requests, and how many of them failed: a Worker's that threw or ran out of what it may use, a website's that were answered with a status of 500 or above.
type Numbers struct{ Requests, Errors int64 }

// Part is what one Worker or website has of a Load. ID opens it: a Worker's name, a website's ID.
type Part struct {
	ID, Name string
	Numbers
}

// Load is what an account was asked for in the last 24 hours. Cloudflare samples busy Workers, so their numbers are close rather than exact.
type Load struct {
	Total Numbers
	// Failing are the parts with errors, the most first.
	Failing []Part
}

// Website is a website of the account.
type Website struct {
	ID, Name string
	// Status is Cloudflare's, such as "active", "pending" or "moved". A website can be active and Paused at once: Cloudflare then answers its DNS alone.
	Status string
	Paused bool
}

// Active reports whether visitors reach the website through Cloudflare.
func (w Website) Active() bool { return w.Status == zones.StatusActive && !w.Paused }

// Tunnel is a tunnel of the account.
type Tunnel struct {
	ID, Name string
	// Status is Cloudflare's: "healthy", "degraded", "down", or "inactive" for one that never ran.
	Status string
}

// Troubled reports whether a tunnel that ran has lost connections.
func (t Tunnel) Troubled() bool {
	return t.Status == string(tunnels.Down) || t.Status == string(tunnels.Degraded)
}

// Project is a Pages project of the account.
type Project struct {
	Name string
	// Failed says that the newest deployment did not work out, and Deployed when that was made, zero without one.
	Failed   bool
	Deployed time.Time
}

// Client reads what the page sums up. Each method asks as little as it can: one request, and for a list one more for each further page of it.
type Client struct {
	session *session.Session
}

// NewClient returns a Client that sends its requests with s.
func NewClient(s *session.Session) *Client { return &Client{session: s} }

// Workers returns the load of the account's Workers.
func (c *Client) Workers(ctx context.Context, accountID string) (Load, error) {
	usage, err := workers.NewClient(c.session).Usage(ctx, accountID)
	if err != nil {
		return Load{}, err
	}
	var l Load
	for name, t := range usage.Scripts {
		l.add(Part{ID: name, Name: name, Numbers: Numbers{int64(t.Requests), int64(t.Errors)}})
	}
	l.sort()
	return l, nil
}

func (l *Load) add(p Part) {
	l.Total.Requests += p.Requests
	l.Total.Errors += p.Errors
	if p.Errors > 0 {
		l.Failing = append(l.Failing, p)
	}
}

func (l *Load) sort() {
	slices.SortFunc(l.Failing, func(a, b Part) int {
		return cmp.Or(cmp.Compare(b.Errors, a.Errors), strings.Compare(a.Name, b.Name))
	})
}

// Websites returns the account's websites by name.
func (c *Client) Websites(ctx context.Context, accountID string) ([]Website, error) {
	found, err := zones.NewClient(c.session).List(ctx, accountID)
	if err != nil {
		return nil, err
	}
	list := make([]Website, 0, len(found))
	for _, z := range found {
		list = append(list, Website{ID: z.ID, Name: z.Name, Status: z.Status, Paused: z.Paused})
	}
	return list, nil
}

// zonesPerQuery is how many websites Cloudflare lets a query of its analytics be about.
const zonesPerQuery = 10

// trafficQuery asks for the day of the zones whose IDs stand in it.
const trafficQuery = `query HomeTraffic($since: Time, $until: Time) {
  viewer {
    zones(filter: {zoneTag_in: [%s]}) {
      zoneTag
      hours: httpRequests1hGroups(limit: 1, filter: {datetime_geq: $since, datetime_lt: $until}) {
        sum { requests responseStatusMap { status: edgeResponseStatus count: requests } }
      }
    }
  }
}`

// Traffic returns the load of websites, which takes a request for every ten.
func (c *Client) Traffic(ctx context.Context, websites []Website) (Load, error) {
	return c.traffic(ctx, websites, time.Now().UTC())
}

func (c *Client) traffic(ctx context.Context, websites []Website, now time.Time) (Load, error) {
	var l Load
	until := now.Truncate(time.Hour).Add(time.Hour)
	for some := range slices.Chunk(websites, zonesPerQuery) {
		variables := map[string]any{"since": until.Add(-24 * time.Hour).Format(time.RFC3339), "until": until.Format(time.RFC3339)}
		ids := make([]string, len(some))
		for i, w := range some {
			ids[i] = strconv.Quote(w.ID)
		}
		var data struct {
			Viewer struct {
				Zones []struct {
					ZoneTag string
					Hours   []struct {
						Sum struct {
							Requests          int64
							ResponseStatusMap []struct {
								Status int
								Count  int64
							}
						}
					}
				}
			}
		}
		if err := c.session.GraphQL(ctx, fmt.Sprintf(trafficQuery, strings.Join(ids, ", ")), variables, &data); err != nil {
			return Load{}, err
		}
		if len(data.Viewer.Zones) == 0 {
			return Load{}, errors.New("Cloudflare has no analytics for these websites")
		}
		for _, w := range some {
			one := Part{ID: w.ID, Name: w.Name}
			for _, z := range data.Viewer.Zones {
				if z.ZoneTag != w.ID {
					continue
				}
				for _, h := range z.Hours {
					one.Requests += h.Sum.Requests
					for _, s := range h.Sum.ResponseStatusMap {
						if s.Status >= 500 {
							one.Errors += s.Count
						}
					}
				}
			}
			l.add(one)
		}
	}
	l.sort()
	return l, nil
}

// Tunnels returns the account's tunnels by name.
func (c *Client) Tunnels(ctx context.Context, accountID string) ([]Tunnel, error) {
	found, err := tunnels.NewClient(c.session).List(ctx, accountID)
	if err != nil {
		return nil, err
	}
	list := make([]Tunnel, 0, len(found))
	for _, t := range found {
		list = append(list, Tunnel{ID: t.ID, Name: t.Name, Status: string(t.Status)})
	}
	return list, nil
}

// Projects returns the account's Pages projects by name.
func (c *Client) Projects(ctx context.Context, accountID string) ([]Project, error) {
	found, err := pages.NewClient(c.session).Projects(ctx, accountID)
	if err != nil {
		return nil, err
	}
	list := make([]Project, 0, len(found))
	for _, p := range found {
		one := Project{Name: p.Name}
		if p.Latest != nil {
			one.Failed, one.Deployed = p.Latest.State == pages.Failed, p.Latest.Created
		}
		list = append(list, one)
	}
	return list, nil
}
