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
	"github.com/nsgo-dev/nsgo-cloudflare/session"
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
	var list []User
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page struct {
			sdk.Status
			Result []struct {
				ID          string `json:"id"`
				Email       string `json:"email"`
				Name        string `json:"name"`
				AccessSeat  bool   `json:"access_seat"`
				GatewaySeat bool   `json:"gateway_seat"`
				SeatID      string `json:"seat_uid"`
				Devices     int    `json:"active_device_count"`
				LastLogin   string `json:"last_successful_login"`
				Created     string `json:"created_at"`
			} `json:"result"`
			Info struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.users.List(ctx, zero_trust.AccessUserListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(userPage)), Page: sdk.Int(pageNum)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]User, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			r := &page.Result[i]
			if seen != nil {
				if _, dup := seen[r.ID]; dup {
					continue
				}
				seen[r.ID] = struct{}{}
			}
			u := User{ID: r.ID, Email: r.Email, Name: r.Name, AccessSeat: r.AccessSeat, GatewaySeat: r.GatewaySeat, SeatID: r.SeatID, Devices: r.Devices}
			if r.LastLogin != "" {
				u.LastLogin, _ = time.Parse(time.RFC3339, r.LastLogin)
			}
			if r.Created != "" {
				u.Created, _ = time.Parse(time.RFC3339, r.Created)
			}
			list = append(list, u)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []User{}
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
