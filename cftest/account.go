package cftest

import (
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func init() { services = append(services, accountData) }

// accountData answers the accounts with their settings, the signed-in user, and which accounts they are in or invited to. An invitation is a membership that waits for its answer and an invite at once.
func accountData(s *Server) {
	account := func(id, name string) map[string]any {
		return map[string]any{"id": id, "name": name, "type": "standard", "created_on": demoTime.AddDate(-2, 0, 0), "managed_by": map[string]any{}, "settings": map[string]any{"enforce_twofactor": false}}
	}
	accounts := []map[string]any{account(AccountID, "Acme Labs"), account("f037e56e89293a057740de681ac9abbe", "Side Projects")}
	accounts[0]["settings"] = map[string]any{"enforce_twofactor": false, "abuse_contact_email": "abuse@example.com"}
	studio := account(s.ID(), "Northwind Studio")
	studio["settings"] = map[string]any{"enforce_twofactor": true}

	s.Handle("GET /accounts", func(r *Request) Response { return Page(r, accounts) })
	index := func(r *Request) int {
		return slices.IndexFunc(accounts, func(a map[string]any) bool { return a["id"] == r.PathValue("account") })
	}
	unauthorized := func() Response {
		return Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	}
	s.Handle("GET /accounts/{account}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return unauthorized()
		}
		return Result(accounts[i])
	})
	s.Handle("PUT /accounts/{account}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return unauthorized()
		}
		var in struct {
			Name     string
			Settings map[string]any
		}
		r.Decode(&in)
		abuse, _ := in.Settings["abuse_contact_email"].(string)
		switch {
		case strings.TrimSpace(in.Name) == "" || len(in.Name) > 65:
			return Refuse(http.StatusBadRequest, 1001, "Invalid account name")
		case abuse != "" && !strings.Contains(abuse, "@"):
			return Refuse(http.StatusBadRequest, 1001, "Invalid abuse contact email")
		}
		accounts[i]["name"] = in.Name
		accounts[i]["settings"] = in.Settings
		return Result(accounts[i])
	})

	user := map[string]any{"id": UserID, "email": "dana@example.com", "first_name": "Dana", "last_name": "Reyes", "country": "US", "telephone": nil, "zipcode": "10001", "two_factor_authentication_enabled": true, "two_factor_authentication_locked": false}
	s.Handle("GET /user", func(*Request) Response { return Result(user) })
	s.Handle("PATCH /user", func(r *Request) Response {
		in := map[string]any{}
		r.Decode(&in)
		for field, most := range map[string]int{"first_name": 60, "last_name": 60, "country": 30, "telephone": 20, "zipcode": 20} {
			if text, _ := in[field].(string); utf8.RuneCountInString(text) > most {
				return Refuse(http.StatusBadRequest, 1001, "Invalid "+field)
			}
		}
		for field, value := range in {
			if field == "email" || field == "id" {
				return Refuse(http.StatusBadRequest, 1001, "Invalid field "+field)
			}
			user[field] = value
		}
		return Result(user)
	})

	member := func(of map[string]any, status string, roles ...string) map[string]any {
		return map[string]any{"id": s.ID(), "account": of, "status": status, "roles": roles, "api_access_enabled": nil, "permissions": map[string]any{}}
	}
	memberships := []map[string]any{member(accounts[0], "accepted", "Super Administrator - All Privileges"), member(accounts[1], "accepted", "Administrator"), member(studio, "pending", "Analytics", "Cache Purge")}
	now := time.Now().UTC().Truncate(time.Second)
	invites := []map[string]any{{"id": s.ID(), "organization_id": studio["id"], "organization_name": studio["name"], "organization_is_enforcing_twofactor": true, "invited_member_id": UserID, "invited_member_email": "dana@example.com",
		"invited_by": "noor@example.net", "invited_on": now.AddDate(0, 0, -2), "expires_on": now.AddDate(0, 0, 5), "roles": []string{"Analytics", "Cache Purge"}, "status": "pending"}}
	at := func(list []map[string]any, id string) int {
		return slices.IndexFunc(list, func(m map[string]any) bool { return m["id"] == id })
	}
	// answer is what the user says to an invitation, wherever it is told of.
	answer := func(r *Request, organization any) *Response {
		var in struct{ Status string }
		r.Decode(&in)
		if in.Status != "accepted" && in.Status != "rejected" {
			resp := Refuse(http.StatusBadRequest, 1001, "Invalid status")
			return &resp
		}
		if user["two_factor_authentication_enabled"] != true && in.Status == "accepted" {
			resp := Refuse(http.StatusForbidden, 1001, "This account requires two-factor authentication")
			return &resp
		}
		for _, m := range memberships {
			if m["account"].(map[string]any)["id"] == organization {
				m["status"] = in.Status
			}
		}
		for _, i := range invites {
			if i["organization_id"] == organization {
				i["status"] = in.Status
			}
		}
		if in.Status == "accepted" && !slices.ContainsFunc(accounts, func(a map[string]any) bool { return a["id"] == organization }) {
			accounts = append(accounts, studio)
		}
		return nil
	}
	s.Handle("GET /memberships", func(r *Request) Response { return Page(r, memberships) })
	s.Handle("PUT /memberships/{membership}", func(r *Request) Response {
		i := at(memberships, r.PathValue("membership"))
		if i < 0 {
			return Refuse(http.StatusNotFound, 1003, "Membership not found")
		}
		if no := answer(r, memberships[i]["account"].(map[string]any)["id"]); no != nil {
			return *no
		}
		return Result(memberships[i])
	})
	s.Handle("DELETE /memberships/{membership}", func(r *Request) Response {
		i := at(memberships, r.PathValue("membership"))
		if i < 0 {
			return Refuse(http.StatusNotFound, 1003, "Membership not found")
		}
		left := memberships[i]
		memberships = slices.Delete(memberships, i, i+1)
		accounts = slices.DeleteFunc(slices.Clone(accounts), func(a map[string]any) bool { return a["id"] == left["account"].(map[string]any)["id"] })
		return Result(map[string]any{"id": left["id"]})
	})
	s.Handle("GET /user/invites", func(*Request) Response { return Result(invites) })
	s.Handle("PATCH /user/invites/{invite}", func(r *Request) Response {
		i := at(invites, r.PathValue("invite"))
		if i < 0 {
			return Refuse(http.StatusNotFound, 1003, "Invite not found")
		}
		if no := answer(r, invites[i]["organization_id"]); no != nil {
			return *no
		}
		return Result(invites[i])
	})
}
