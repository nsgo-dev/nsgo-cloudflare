package access_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
)

func user(t *testing.T, s *cftest.Server, email string) access.User {
	t.Helper()
	list, err := client(s).Users(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(u access.User) bool { return u.Email == email })
	if i < 0 {
		t.Fatalf("no user %q", email)
	}
	return list[i]
}

func TestUsers(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	maya := user(t, s, "maya@example.com")
	if maya.Name != "Maya Okafor" || !maya.AccessSeat || !maya.GatewaySeat || maya.SeatID == "" || maya.Devices != 2 || maya.LastLogin.IsZero() || maya.Created.IsZero() {
		t.Fatalf("the user is %+v", maya)
	}
	sessions, err := c.UserSessions(ctx, cftest.AccountID, maya.ID)
	if err != nil || len(sessions) != 2 || !slices.Equal(sessions[0].Apps, []string{"Grafana"}) || !sessions[0].Started.After(sessions[1].Started) || !sessions[0].Ends.After(sessions[0].Started) || sessions[0].ID == sessions[1].ID {
		t.Fatalf("UserSessions = %+v, %v", sessions, err)
	}
	if err := c.RevokeUser(ctx, cftest.AccountID, maya.Email); err != nil {
		t.Fatal(err)
	}
	if sessions, err = c.UserSessions(ctx, cftest.AccountID, maya.ID); err != nil || len(sessions) != 0 {
		t.Fatalf("UserSessions = %+v, %v", sessions, err)
	}
	if err := c.RevokeUser(ctx, cftest.AccountID, "nobody@example.com"); !errors.Is(err, access.ErrNotRevoked) {
		t.Fatalf("RevokeUser = %v", err)
	}
	if err := c.FreeSeat(ctx, cftest.AccountID, maya.SeatID); err != nil {
		t.Fatal(err)
	}
	if now := user(t, s, maya.Email); now.AccessSeat || now.GatewaySeat || now.Devices != 0 {
		t.Fatalf("the user is %+v", now)
	}

	// An answer without a result is not a refusal.
	s.Handle("POST /accounts/{account}/access/organizations/revoke_user", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if err := c.RevokeUser(ctx, cftest.AccountID, maya.Email); err != nil {
		t.Fatalf("RevokeUser = %v", err)
	}
	// Nobody signs in with half of what there is to know.
	s.Handle("GET /accounts/{account}/access/users/{id}/active_sessions", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[{"name":"x","metadata":null},{"name":"y","expiration":null,"metadata":{"apps":null}}]}`))
	})
	if sessions, err = c.UserSessions(ctx, cftest.AccountID, maya.ID); err != nil || len(sessions) != 2 || !sessions[0].Ends.IsZero() || len(sessions[0].Apps) != 0 {
		t.Fatalf("UserSessions = %+v, %v", sessions, err)
	}
}

// TestManyUsers reads the list to its end.
func TestManyUsers(t *testing.T) {
	s := cftest.New()
	many := make([]map[string]any, 2300)
	for i := range many {
		many[i] = map[string]any{"id": strconv.Itoa(i), "email": nil, "last_successful_login": nil}
	}
	s.Handle("GET /accounts/{account}/access/users", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	list, err := client(s).Users(t.Context(), "a")
	if err != nil || len(list) != 2300 || len(s.Requests()) > 4 {
		t.Fatalf("%d users with %d requests, %v", len(list), len(s.Requests()), err)
	}
}

// TestUserSentOnce asks for a revocation and a seat one time each, with nothing more than they need.
func TestUserSentOnce(t *testing.T) {
	s := cftest.Demo()
	var sent []string
	for _, pattern := range []string{"POST /accounts/{account}/access/organizations/revoke_user", "PATCH /accounts/{account}/access/seats"} {
		s.Handle(pattern, func(r *cftest.Request) cftest.Response {
			sent = append(sent, string(r.Body))
			return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
		})
	}
	c, ctx := client(s), t.Context()
	err, err2 := c.RevokeUser(ctx, "a", "ana@example.net"), c.FreeSeat(ctx, "a", "seat")
	if err == nil || err2 == nil || !slices.Equal(sent, []string{`{"email":"ana@example.net"}`, `[{"access_seat":false,"gateway_seat":false,"seat_uid":"seat"}]`}) {
		t.Fatalf("sent %q; %v, %v", sent, err, err2)
	}
}

func TestUserPage(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-users")
	ui.WaitFor("text:maya@example.com", wait)
	ui.Type("id:search", "okafor")
	ui.WaitForGone("text:leo@example.com", wait)
	ui.Press("text:maya@example.com")
	ui.WaitFor("id:user-session >> nth=1", wait)
	ui.WaitFor("text:Access, Gateway", wait)
	choose(ui, "id:more", "id:revoke")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitFor("id:no-sessions", wait)
	choose(ui, "id:more", "id:free-seat")
	ui.WaitFor("text:/removes the registrations/", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:confirm-action", wait)
	ui.WaitForGone("text:Access, Gateway", wait)
	ui.WaitFor("id:user-about >> text:None", wait)
	if user(t, s, "maya@example.com").AccessSeat {
		t.Fatal("the seat is still taken")
	}
	ui.Press("id:more")
	ui.WaitFor("id:revoke", wait)
	if ui.Exists("id:free-seat") {
		t.Fatal("there is no seat to free")
	}
}

func TestRefusedUser(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/users/{id}/active_sessions", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	s.Handle("POST /accounts/{account}/access/organizations/revoke_user", func(*cftest.Request) cftest.Response { return cftest.Result(false) })
	ui := desktop(t, s)
	open(ui, "users", "ben@example.org", "user-page")
	ui.WaitFor("id:user-page >> id:retry", wait)
	choose(ui, "id:more", "id:revoke")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	text(ui, "id:confirm-error", "did not end the sessions")
}

func TestNarrowUser(t *testing.T) {
	ui := start(t, cftest.Demo(), 360, core.Environment{})
	ui.WaitFor("text:Grafana", wait)
	ui.Press("id:tab-users")
	ui.WaitFor("text:maya@example.com", wait)
	row := ui.Find("id:user-" + user(t, cftest.Demo(), "maya@example.com").ID)
	if !strings.HasPrefix(row.Props.Label, "maya@example.com, Maya Okafor") {
		t.Errorf("the row is called %q", row.Props.Label)
	}
	ui.Press("text:maya@example.com")
	ui.WaitFor("id:user-session >> nth=0", wait)
	inside(t, ui, 360, "user-about", "user-session >> nth=0", "more")
	if len(ui.Query("label:Copy Email")) == 0 {
		raw, _ := json.Marshal(ui.Texts())
		t.Errorf("nothing copies the address: %s", raw)
	}
}
