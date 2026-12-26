package cftest

import (
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
)

func init() { services = append(services, membersData) }

// membersData answers the account's members with their policies, and the roles and the parts of the account a policy can have, which Cloudflare calls permission and resource groups.
func membersData(s *Server) {
	const account, zone = "com.cloudflare.api.account", "com.cloudflare.api.account.zone"
	var roles []map[string]any
	role := func(scope, label, name, description string) {
		roles = append(roles, map[string]any{"id": s.ID(), "name": name, "meta": map[string]any{"label": label, "scopes": scope, "description": description}})
	}
	role(account, "all_privileges", "Super Administrator - All Privileges", "Can edit any Cloudflare setting, make purchases, update billing, and manage memberships.")
	role(account, "admin", "Administrator", "Can access the full account and edit subscriptions. Cannot manage memberships nor billing profile.")
	role(account, "admin_readonly", "Administrator Read Only", "Can access the full account in read only mode.")
	role(account, "analytics", "Analytics", "Can read Analytics.")
	role(account, "audit_logs", "Audit Logs Viewer", "Can view Audit Logs.")
	role(account, "billing", "Billing", "Can edit the account's billing profile and subscriptions.")
	role(account, "cache_purge", "Cache Purge", "Can purge the edge cache.")
	role(account, "r2_admin", "Cloudflare R2 Admin", "Can edit Cloudflare R2 buckets, objects, and associated configurations.")
	role(account, "r2_readonly", "Cloudflare R2 Read", "Can read Cloudflare R2 buckets, objects, and associated configurations.")
	role(account, "dns", "DNS", "Can edit DNS records.")
	role(account, "firewall", "Firewall", "Can edit WAF, IP Access rules, and Zone Lockdown settings.")
	role(account, "minimal", "Minimal Account Access", "Can view account, and nothing else.")
	role(account, "workers_platform_admin", "Workers Platform Admin", "Can create, read, update, and delete all resources in the Workers Platform.")
	role(account, "workers_platform_readonly", "Workers Platform (Read-only)", "Can read all resources in the Workers Platform.")
	role(account, "old_dns", "DNS Editor (Legacy)", "Replaced by DNS.")
	roles[len(roles)-1]["meta"].(map[string]any)["deprecated"] = "true"
	role(zone, "domain_admin", "Domain Administrator", "Grants full access to domains in an account.")
	role(zone, "domain_dns", "Domain DNS", "Grants access to edit DNS settings for domains in an account.")
	// The key of the roles for a single resource is not documented, only that they do not apply to the whole account.
	role(account+".access.app", "access_app_admin", "Cloudflare Access App Admin", "Can edit a specific Access application in an account.")

	scope := func(name string, objects ...string) map[string]any {
		keys := make([]map[string]any, len(objects))
		for i, o := range objects {
			keys[i] = map[string]any{"key": o}
		}
		return map[string]any{"id": s.ID(), "name": name, "scope": map[string]any{"key": account + "." + AccountID, "objects": keys}}
	}
	whole := scope(account+"."+AccountID, "*")
	shop := scope("Storefront", zone+"."+ZoneID)
	scopes := []map[string]any{whole, shop}

	policy := func(access string, on map[string]any, labels ...string) map[string]any {
		given := []map[string]any{}
		for _, l := range labels {
			given = append(given, roles[slices.IndexFunc(roles, func(r map[string]any) bool { return r["meta"].(map[string]any)["label"] == l })])
		}
		return map[string]any{"id": s.ID(), "access": access, "permission_groups": given, "resource_groups": []map[string]any{on}}
	}
	person := func(id, email, first, last string, twoFactor bool) map[string]any {
		return map[string]any{"id": id, "email": email, "first_name": first, "last_name": last, "two_factor_authentication_enabled": twoFactor}
	}
	member := func(status string, who map[string]any, policies ...map[string]any) map[string]any {
		// The roles of the older answer mirror the policies.
		mirrored := []map[string]any{}
		for _, p := range policies {
			for _, r := range p["permission_groups"].([]map[string]any) {
				mirrored = append(mirrored, map[string]any{"id": r["id"], "name": r["name"], "description": r["meta"].(map[string]any)["description"], "permissions": map[string]any{}})
			}
		}
		return map[string]any{"id": s.ID(), "email": who["email"], "status": status, "user": who, "roles": mirrored, "policies": policies}
	}
	members := []map[string]any{
		member("accepted", person(UserID, "dana@example.com", "Dana", "Reyes", true), policy("allow", whole, "all_privileges")),
		member("accepted", person(s.ID(), "lee@example.com", "Lee", "Park", false), policy("allow", whole, "admin", "billing")),
		member("accepted", person(s.ID(), "sam@example.com", "Sam", "Ortiz", true), policy("allow", whole, "admin_readonly"), policy("allow", shop, "domain_admin"), policy("deny", whole, "billing")),
		member("accepted", person(s.ID(), "noor@example.net", "Noor", "Haddad", true), policy("allow", shop, "domain_dns")),
		member("pending", person(s.ID(), "kim@example.org", "", "", false), policy("allow", whole, "workers_platform_admin")),
	}
	index := func(r *Request) int {
		if r.PathValue("account") != AccountID {
			return -1
		}
		return slices.IndexFunc(members, func(m map[string]any) bool { return m["id"] == r.PathValue("member") })
	}
	missing := func() Response { return Refuse(http.StatusNotFound, 1003, "Member not found") }
	refuse := func(message string) *Response {
		resp := Refuse(http.StatusBadRequest, 1001, message)
		return &resp
	}

	// given are the policies a request asks for, by its policies or by its roles on the whole account, or why Cloudflare would refuse them.
	given := func(r *Request) ([]map[string]any, *Response) {
		type ref struct{ ID string }
		var in struct {
			Roles    []any
			Policies []struct {
				Access      string
				Permissions []ref `json:"permission_groups"`
				Resources   []ref `json:"resource_groups"`
			}
		}
		r.Decode(&in)
		if (len(in.Roles) > 0) == (len(in.Policies) > 0) {
			return nil, refuse("A member needs either roles or policies")
		}
		find := func(in []map[string]any, id string) map[string]any {
			if i := slices.IndexFunc(in, func(g map[string]any) bool { return g["id"] == id }); i >= 0 {
				return in[i]
			}
			return nil
		}
		if len(in.Roles) > 0 {
			p := policy("allow", whole)
			for _, one := range in.Roles {
				id, _ := one.(string)
				if o, ok := one.(map[string]any); ok {
					id, _ = o["id"].(string)
				}
				g := find(roles, id)
				if g == nil {
					return nil, refuse(fmt.Sprintf("Role %v not found", id))
				}
				p["permission_groups"] = append(p["permission_groups"].([]map[string]any), g)
			}
			return []map[string]any{p}, nil
		}
		var list []map[string]any
		for _, one := range in.Policies {
			p := map[string]any{"id": s.ID(), "access": one.Access}
			if one.Access != "allow" && one.Access != "deny" {
				return nil, refuse("A policy either allows or denies")
			}
			if len(one.Permissions) == 0 || len(one.Resources) == 0 {
				return nil, refuse("A policy needs permission groups and resource groups")
			}
			var groups, on []map[string]any
			for _, ref := range one.Permissions {
				g := find(roles, ref.ID)
				if g == nil {
					return nil, refuse(fmt.Sprintf("Permission group %v not found", ref.ID))
				}
				groups = append(groups, g)
			}
			for _, ref := range one.Resources {
				g := find(scopes, ref.ID)
				if g == nil {
					return nil, refuse(fmt.Sprintf("Resource group %v not found", ref.ID))
				}
				for _, role := range groups {
					if want := map[bool]string{true: account, false: zone}[g["id"] == whole["id"]]; role["meta"].(map[string]any)["scopes"] != want {
						return nil, refuse(fmt.Sprintf("Permission group %v does not apply to this resource group", role["name"]))
					}
				}
				on = append(on, g)
			}
			p["permission_groups"], p["resource_groups"] = groups, on
			list = append(list, p)
		}
		return list, nil
	}

	page := func(r *Request, list []map[string]any) Response {
		if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && (n < 5 || n > 50) {
			return Refuse(http.StatusBadRequest, 1001, "per_page must be between 5 and 50")
		}
		if r.PathValue("account") != AccountID {
			list = nil
		}
		return Page(r, list)
	}
	named := func(r *Request, list []map[string]any) []map[string]any {
		name := r.URL.Query().Get("name")
		return slices.DeleteFunc(slices.Clone(list), func(g map[string]any) bool { return name != "" && g["name"] != name })
	}
	s.Handle("GET /accounts/{account}/iam/permission_groups", func(r *Request) Response { return page(r, named(r, roles)) })
	s.Handle("GET /accounts/{account}/iam/resource_groups", func(r *Request) Response { return page(r, named(r, scopes)) })

	s.Handle("GET /accounts/{account}/members", func(r *Request) Response { return page(r, members) })
	s.Handle("POST /accounts/{account}/members", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
		}
		var in struct{ Email, Status string }
		r.Decode(&in)
		if a, err := mail.ParseAddress(in.Email); err != nil || a.Address != in.Email || len(in.Email) > 90 {
			return *refuse("Invalid email address")
		}
		if in.Status == "accepted" {
			return Refuse(http.StatusForbidden, 1001, "Skipping the invitation needs an Enterprise plan")
		}
		if slices.ContainsFunc(members, func(m map[string]any) bool { return strings.EqualFold(m["email"].(string), in.Email) }) {
			return *refuse("User is already a member of this account")
		}
		policies, no := given(r)
		if no != nil {
			return *no
		}
		m := member("pending", person(s.ID(), in.Email, "", "", false), policies...)
		members = append(members, m)
		return Result(m)
	})
	s.Handle("GET /accounts/{account}/members/{member}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing()
		}
		return Result(members[i])
	})
	s.Handle("PUT /accounts/{account}/members/{member}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing()
		}
		policies, no := given(r)
		if no != nil {
			return *no
		}
		m := member(members[i]["status"].(string), members[i]["user"].(map[string]any), policies...)
		m["id"] = members[i]["id"]
		members[i] = m
		return Result(m)
	})
	s.Handle("DELETE /accounts/{account}/members/{member}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing()
		}
		id := members[i]["id"]
		members = slices.Delete(members, i, i+1)
		return Result(map[string]any{"id": id})
	})
}
