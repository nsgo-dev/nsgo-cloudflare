package cftest

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, secretsStoreData) }

// secretsStoreData answers the account's Secrets Store: the one store an account can have, with secrets whose values no answer has and the fake forgets.
func secretsStoreData(s *Server) {
	const quota = 100
	var stores, secrets []map[string]any
	s.secrets = &secrets
	addStore := func(name string, at time.Time) map[string]any {
		store := map[string]any{"id": s.ID(), "account_id": AccountID, "name": name, "created": at, "modified": at}
		stores = append(stores, store)
		return store
	}
	add := func(store, name, comment string, scopes any, at time.Time) map[string]any {
		secret := map[string]any{"id": s.ID(), "store_id": store, "name": name, "comment": comment, "scopes": scopes, "status": "active", "created": at, "modified": at}
		secrets = append(secrets, secret)
		return secret
	}
	ago := func(days int) time.Time { return demoTime.Add(-time.Duration(days) * 24 * time.Hour) }
	first := addStore("default_secrets_store", ago(200))["id"].(string)
	add(first, "STRIPE_API_KEY", "Payments, live mode", []string{"workers"}, ago(12))["created"] = ago(180)
	add(first, "OPENAI_API_KEY", "Support assistant", []string{"workers", "ai_gateway"}, ago(40))
	add(first, "ANTHROPIC_API_KEY", "", []string{"ai_gateway"}, ago(75))
	add(first, "ORDERS_WEBHOOK_SECRET", "Shared with the warehouse", nil, ago(3))
	add(first, "TLS_CLIENT_KEY", "", []string{"containers"}, demoTime)["status"] = "pending"

	invalid := func(why string) Response { return Refuse(http.StatusBadRequest, 1001, why) }
	taken := func(name string) bool {
		return slices.ContainsFunc(secrets, func(m map[string]any) bool { return m["name"] == name })
	}
	// refused is why a new secret cannot be this, nil when it can.
	refused := func(name string, scopes *[]string) *Response {
		known := []string{"workers", "ai_gateway", "dex", "access", "containers", "websearch", "agents"}
		var no Response
		switch {
		case name == "":
			no = invalid("secret_name_empty")
		case strings.ContainsAny(name, " \t\n"):
			no = invalid("invalid_json_body")
		case scopes != nil && len(*scopes) == 0:
			no = invalid("secret_scopes_empty")
		case scopes != nil && slices.ContainsFunc(*scopes, func(o string) bool { return !slices.Contains(known, o) }):
			no = invalid("secret_scope_invalid")
		case taken(name):
			no = Refuse(http.StatusBadRequest, 1003, "secret_name_already_exists")
		case len(secrets) >= quota:
			no = Refuse(http.StatusBadRequest, 1003, "maximum_secrets_exceeded")
		default:
			return nil
		}
		return &no
	}
	// given is scopes as an answer has them: null for the store's own.
	given := func(scopes *[]string) any {
		if scopes == nil {
			return nil
		}
		return *scopes
	}

	const root = "/accounts/{account}/secrets_store"
	inStore := func(pattern string, do func(r *Request, store map[string]any) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" "+root+"/stores/{store}"+path, func(r *Request) Response {
			i := slices.IndexFunc(stores, func(m map[string]any) bool { return m["id"] == r.PathValue("store") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 1001, "store_not_found")
			}
			return do(r, stores[i])
		})
	}
	on := func(pattern string, do func(r *Request, secret map[string]any) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		inStore(method+" /secrets/{secret}"+path, func(r *Request, store map[string]any) Response {
			i := slices.IndexFunc(secrets, func(m map[string]any) bool { return m["id"] == r.PathValue("secret") && m["store_id"] == store["id"] })
			if i < 0 {
				return Refuse(http.StatusNotFound, 1001, "secret_not_found")
			}
			return do(r, secrets[i])
		})
	}
	s.Handle("GET "+root+"/quota", func(r *Request) Response {
		used := 0
		if r.PathValue("account") == AccountID {
			used = len(secrets)
		}
		return Result(map[string]any{"secrets": map[string]any{"quota": quota, "usage": used}})
	})
	s.Handle("GET "+root+"/stores", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []map[string]any{})
		}
		return Page(r, stores)
	})
	s.Handle("POST "+root+"/stores", func(r *Request) Response {
		var in struct{ Name string }
		r.Decode(&in)
		if in.Name == "" {
			return invalid("invalid_json_body")
		}
		if len(stores) > 0 {
			return Refuse(http.StatusBadRequest, 1003, "maximum_stores_exceeded")
		}
		return Result(addStore(in.Name, time.Now().UTC()))
	})
	inStore("DELETE ", func(r *Request, store map[string]any) Response {
		held := func(m map[string]any) bool { return m["store_id"] == store["id"] }
		if slices.ContainsFunc(secrets, held) && r.URL.Query().Get("force") != "true" {
			return Refuse(http.StatusConflict, 1003, "store_not_empty")
		}
		secrets = slices.DeleteFunc(secrets, held)
		stores = slices.DeleteFunc(stores, func(m map[string]any) bool { return m["id"] == store["id"] })
		return Result(store)
	})
	inStore("GET /secrets", func(r *Request, store map[string]any) Response {
		return Page(r, slices.DeleteFunc(slices.Clone(secrets), func(m map[string]any) bool { return m["store_id"] != store["id"] }))
	})
	inStore("POST /secrets", func(r *Request, store map[string]any) Response {
		var in []struct {
			Name, Value, Comment string
			Scopes               *[]string
		}
		r.Decode(&in)
		if len(in) == 0 {
			return invalid("invalid_json_body")
		}
		made := []map[string]any{}
		for _, one := range in {
			if one.Value == "" || len(one.Value) > 64<<10 {
				return invalid("invalid_json_body")
			}
			if no := refused(one.Name, one.Scopes); no != nil {
				return *no
			}
			secret := add(store["id"].(string), one.Name, one.Comment, given(one.Scopes), time.Now().UTC())
			secret["status"] = "pending"
			made = append(made, secret)
		}
		return Page(r, made)
	})
	on("GET ", func(_ *Request, secret map[string]any) Response { return Result(secret) })
	on("PATCH ", func(r *Request, secret map[string]any) Response {
		var in map[string]any
		r.Decode(&in)
		if value, ok := in["value"]; ok {
			if text, _ := value.(string); text == "" || len(text) > 64<<10 {
				return invalid("invalid_json_body")
			}
		}
		if scopes, ok := in["scopes"]; ok {
			if list, _ := scopes.([]any); list != nil && len(list) == 0 {
				return invalid("secret_scopes_empty")
			}
			secret["scopes"] = scopes
		}
		if comment, ok := in["comment"]; ok {
			secret["comment"] = comment
		}
		secret["modified"] = time.Now().UTC()
		return Result(secret)
	})
	on("DELETE ", func(_ *Request, secret map[string]any) Response {
		secrets = slices.DeleteFunc(secrets, func(m map[string]any) bool { return m["id"] == secret["id"] })
		return Result(secret)
	})
	on("POST /duplicate", func(r *Request, secret map[string]any) Response {
		var in struct {
			Name, Comment string
			Scopes        *[]string
		}
		r.Decode(&in)
		if no := refused(in.Name, in.Scopes); no != nil {
			return *no
		}
		made := add(secret["store_id"].(string), in.Name, in.Comment, given(in.Scopes), time.Now().UTC())
		made["status"] = "pending"
		return Result(made)
	})
}
