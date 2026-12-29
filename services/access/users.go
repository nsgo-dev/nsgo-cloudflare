package access

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// User is someone who signed in to the account's applications or devices. Names and addresses are personal data: nothing here logs or keeps them.
type User struct {
	ID, Email, Name string
	// AccessSeat and GatewaySeat are whether the user takes one of the seats the account pays for, by signing in or with a device, and SeatID is what FreeSeat takes.
	AccessSeat, GatewaySeat bool
	SeatID                  string
	// Devices is how many devices are registered to the user.
	Devices int
	// LastLogin is zero for someone who only has a device.
	LastLogin, Created time.Time
}

// Label is the user's address, or without one the name or ID.
func (u User) Label() string { return cmp.Or(u.Email, u.Name, u.ID) }

// userPage is how many users a request asks for, the most there are.
const userPage = 1000

// Users returns everyone who signed in to the account, by address, with those who take no seat any more.
func (c *Client) Users(ctx context.Context, accountID string) ([]User, error) {
	found, err := allFields(ctx, func(page int64) (*http.Response, error) {
		var resp *http.Response
		_, err := c.users.List(ctx, zero_trust.AccessUserListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(userPage)), Page: sdk.Int(page)}, option.WithResponseBodyInto(&resp))
		return resp, err
	})
	if err != nil {
		return nil, err
	}
	list := make([]User, len(found))
	for i, f := range found {
		u := User{LastLogin: f.time("last_successful_login"), Created: f.time("created_at")}
		f.get("id", &u.ID)
		f.get("email", &u.Email)
		f.get("name", &u.Name)
		f.get("access_seat", &u.AccessSeat)
		f.get("gateway_seat", &u.GatewaySeat)
		f.get("seat_uid", &u.SeatID)
		f.get("active_device_count", &u.Devices)
		list[i] = u
	}
	return byName(list, User.Label), nil
}

// UserSession is a sign-in of a user that still lasts.
type UserSession struct {
	// ID tells it from the user's others.
	ID string
	// Apps are the names of the applications it reached.
	Apps          []string
	Started, Ends time.Time
}

// UserSessions returns the sessions of the user id that still last, the newest first.
func (c *Client) UserSessions(ctx context.Context, accountID, id string) ([]UserSession, error) {
	var found []struct {
		Name       string `json:"name"`
		Expiration int64  `json:"expiration"`
		Metadata   struct {
			Apps map[string]struct {
				Name     string `json:"name"`
				Hostname string `json:"hostname"`
			} `json:"apps"`
			Issued int64 `json:"iat"`
		} `json:"metadata"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "users", id, "active_sessions"), nil, nil, &found); err != nil {
		return nil, err
	}
	at := func(seconds int64) time.Time {
		if seconds == 0 {
			return time.Time{}
		}
		return time.Unix(seconds, 0)
	}
	list := make([]UserSession, len(found))
	for i, s := range found {
		list[i] = UserSession{ID: s.Name, Started: at(s.Metadata.Issued), Ends: at(s.Expiration)}
		for _, app := range s.Metadata.Apps {
			if name := cmp.Or(app.Name, app.Hostname); name != "" && !slices.Contains(list[i].Apps, name) {
				list[i].Apps = append(list[i].Apps, name)
			}
		}
		slices.Sort(list[i].Apps)
	}
	slices.SortStableFunc(list, func(a, b UserSession) int { return b.Started.Compare(a.Started) })
	return list, nil
}

// ErrNotRevoked is Cloudflare answering that it did not end a user's sessions, without saying why.
var ErrNotRevoked = errors.New("access: Cloudflare did not end the sessions")

// RevokeUser ends every session of the user with this address, in all applications. Who a policy lets in can sign in again, and keeps the seat; devices stay connected.
func (c *Client) RevokeUser(ctx context.Context, accountID, email string) error {
	var done *bool
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "organizations", "revoke_user"), nil, map[string]string{"email": email}, &done); err != nil {
		return err
	}
	if done != nil && !*done {
		return ErrNotRevoked
	}
	return nil
}

// FreeSeat gives back the seat User.SeatID names, for Access and Gateway both, and removes the registrations of the user's devices. The user stays listed, and takes a seat again by signing in.
func (c *Client) FreeSeat(ctx context.Context, accountID, seatID string) error {
	return c.session.JSON(ctx, http.MethodPatch, path(accountID, "seats"), nil, []map[string]any{{"seat_uid": seatID, "access_seat": false, "gateway_seat": false}}, nil)
}
