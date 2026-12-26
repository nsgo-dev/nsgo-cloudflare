// Package waitingrooms shows and changes a zone's waiting rooms, where visitors queue while a page has as many as it can take. Client is for a program's own use, View for an app's screen.
package waitingrooms

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Room is a waiting room, which stands before a path of a host and all under it.
type Room struct {
	ID string
	// Name is unique in the zone, of letters, digits, hyphens and underscores.
	Name, Description string
	// Host is a name of the zone, without wildcards, and Path begins with "/".
	Host, Path string
	// ActiveUsers is how many visitors the pages take at once, and NewPerMinute, no more than that, about how many come in each minute. Both are 200 or more.
	ActiveUsers, NewPerMinute int
	// Session is for how many minutes a visitor who left comes back without queueing, 1 to 30.
	Session int
	// QueueAll keeps every new visitor waiting, however few there are.
	QueueAll bool
	// Suspended lets everybody through.
	Suspended bool
	Modified  time.Time
}

// Least is the smallest number Cloudflare takes for ActiveUsers and NewPerMinute, and most is the largest.
const (
	Least = 200
	most  = 1<<31 - 1
)

// room is a Room as Cloudflare writes it.
type room struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Host         string    `json:"host"`
	Path         string    `json:"path"`
	ActiveUsers  int       `json:"total_active_users"`
	NewPerMinute int       `json:"new_users_per_minute"`
	Session      int       `json:"session_duration"`
	QueueAll     bool      `json:"queue_all"`
	Suspended    bool      `json:"suspended"`
	Modified     time.Time `json:"modified_on"`
}

func (r room) shown() Room {
	return Room{ID: r.ID, Name: r.Name, Description: r.Description, Host: r.Host, Path: cmp.Or(r.Path, "/"), ActiveUsers: r.ActiveUsers, NewPerMinute: r.NewPerMinute, Session: cmp.Or(r.Session, 5), QueueAll: r.QueueAll, Suspended: r.Suspended, Modified: r.Modified}
}

func (r Room) body() map[string]any {
	return map[string]any{"name": r.Name, "description": r.Description, "host": r.Host, "path": r.Path, "total_active_users": r.ActiveUsers, "new_users_per_minute": r.NewPerMinute, "session_duration": r.Session, "queue_all": r.QueueAll, "suspended": r.Suspended}
}

// Client reads and changes the waiting rooms of the zones a session may see.
type Client struct {
	session *session.Session
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client { return &Client{session: s} }

func path(zoneID string, id ...string) string {
	p := "zones/" + url.PathEscape(zoneID) + "/waiting_rooms"
	for _, one := range id {
		p += "/" + url.PathEscape(one)
	}
	return p
}

// roomsPage is how many rooms Cloudflare is asked for at once.
const roomsPage = 100

// Rooms returns the zone's waiting rooms by name.
func (c *Client) Rooms(ctx context.Context, zoneID string) ([]Room, error) {
	var list []Room
	for page := 1; ; page++ {
		var some []room
		if err := c.session.JSON(ctx, http.MethodGet, path(zoneID), url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(roomsPage)}}, nil, &some); err != nil {
			return nil, err
		}
		for _, r := range some {
			// One added meanwhile moves the others to the next page.
			if !slices.ContainsFunc(list, func(o Room) bool { return o.ID == r.ID }) {
				list = append(list, r.shown())
			}
		}
		if len(some) < roomsPage {
			break
		}
	}
	slices.SortStableFunc(list, func(a, b Room) int { return cmp.Compare(a.Name, b.Name) })
	return list, nil
}

// Create adds a waiting room, whose ID and Modified are ignored, and returns it as Cloudflare keeps it.
func (c *Client) Create(ctx context.Context, zoneID string, r Room) (Room, error) {
	// The session never sends this again by itself: the second one would be another room.
	var made room
	if err := c.session.JSON(ctx, http.MethodPost, path(zoneID), nil, r.body(), &made); err != nil {
		return Room{}, err
	}
	return made.shown(), nil
}

// Edit reads the room id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Room does not hold, such as its page, its events and its queueing method. An error of change saves nothing.
func (c *Client) Edit(ctx context.Context, zoneID, id string, change func(*Room) error) (Room, error) {
	var now room
	if err := c.session.JSON(ctx, http.MethodGet, path(zoneID, id), nil, nil, &now); err != nil {
		return Room{}, err
	}
	next := now.shown()
	if err := change(&next); err != nil {
		return Room{}, err
	}
	// A PUT would set all that is not sent to its default.
	var saved room
	if err := c.session.JSON(ctx, http.MethodPatch, path(zoneID, id), nil, next.body(), &saved); err != nil {
		return Room{}, err
	}
	return saved.shown(), nil
}

// Delete removes the room id. One that is gone already is no failure.
func (c *Client) Delete(ctx context.Context, zoneID, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(zoneID, id), nil, nil, nil))
}
