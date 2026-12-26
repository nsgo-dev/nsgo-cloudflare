package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, flagshipData) }

// FlagshipAppID is the demo's Flagship app storefront, which has flags of every type.
const FlagshipAppID = "0192d6a4-3b1c-7f0e-a5d2-6c8e9f0a1b2c"

// flagshipData answers the account's Flagship apps with their flags, history and evaluations. The guides say what Cloudflare takes and not with which words it refuses the rest, so those are the demo's own.
func flagshipData(s *Server) {
	type object = map[string]any
	type application struct {
		fields object
		flags  map[string]object
		// past is every flag's history, the newest first.
		past map[string][]object
	}
	const someone, day = "sam@example.com", 24 * time.Hour
	clone := func(o object) object {
		var c object
		data, _ := json.Marshal(o)
		_ = json.Unmarshal(data, &c)
		return c
	}
	apps := map[string]*application{}
	addApp := func(id, name string, age time.Duration) *application {
		a := &application{fields: object{"id": id, "name": name, "created_at": demoTime.Add(-age), "updated_at": demoTime.Add(-age / 2), "updated_by": someone}, flags: map[string]object{}, past: map[string][]object{}}
		apps[id] = a
		return a
	}
	// put stores the flag, says of which type its values are, and notes the change.
	put := func(a *application, event string, flag object, by string, at time.Time) object {
		flag = clone(flag)
		key := flag["key"].(string)
		variations, _ := flag["variations"].(object)
		flag["type"] = flagType(variations)
		flag["updated_at"], flag["updated_by"] = at.UTC(), by
		a.flags[key] = flag
		a.past[key] = append([]object{{"event": event, "flag_key": key, "after": clone(flag)}}, a.past[key]...)
		return flag
	}
	with := func(flag object, fields object) object {
		flag = clone(flag)
		maps.Copy(flag, fields)
		return flag
	}
	shop := addApp(FlagshipAppID, "storefront", 90*day)
	addApp("0192d6a4-4c2d-7a1f-b6e3-7d9f0a1b2c3d", "mobile-app", 12*day)
	onOff := object{"on": true, "off": false}
	is := func(attribute, operator string, value any) object {
		return object{"attribute": attribute, "operator": operator, "value": value}
	}
	checkout := object{"key": "new-checkout", "description": "The checkout on one page", "enabled": false, "default_variation": "off", "variations": onOff, "rules": []object{}}
	put(shop, "create", checkout, someone, demoTime.Add(-20*day))
	enterprise := object{"priority": 1, "conditions": []object{is("plan", "equals", "enterprise")}, "serve_variation": "on"}
	checkout = with(checkout, object{"enabled": true, "rules": []object{enterprise}})
	put(shop, "update", checkout, someone, demoTime.Add(-9*day))
	checkout = with(checkout, object{"rules": []object{enterprise, {"priority": 2, "conditions": []object{}, "serve_variation": "on", "rollout": object{"percentage": 20, "attribute": "userId"}}}})
	put(shop, "update", checkout, "ci@example.com", demoTime.Add(-26*time.Hour))
	put(shop, "create", object{"key": "banner", "description": "", "enabled": true, "default_variation": "summer", "variations": object{"none": "", "summer": "Summer sale: 20% off"}, "rules": []object{}}, someone, demoTime.Add(-6*day))
	put(shop, "create", object{"key": "results-per-page", "description": "How many products a search shows", "enabled": false, "default_variation": "few", "variations": object{"few": 24, "many": 60}, "rules": []object{
		{"priority": 1, "conditions": []object{is("country", "in", []string{"JP", "DE"}), is("appVersion", "greater_than_or_equals", 12)}, "serve_variation": "many"}}}, someone, demoTime.Add(-33*day))
	put(shop, "create", object{"key": "layout", "description": "The product page", "enabled": true, "default_variation": "classic", "variations": object{"classic": object{"columns": 3, "zoom": false}, "wide": object{"columns": 2, "zoom": true}}, "rules": []object{
		{"priority": 1, "conditions": []object{is("plan", "not_equals", "free"), {"logical_operator": "OR", "clauses": []object{is("country", "equals", "JP"), is("groups", "has", "beta")}}}, "serve_variation": "wide"}}}, someone, demoTime.Add(-3*day))

	refuse := func(status int, message string) *Response {
		r := Refuse(status, 1000, message)
		return &r
	}
	valid := func(name string) bool {
		return name != "" && len(name) <= 64 && strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == ""
	}
	// check reads a whole flag, and says what is wrong with it.
	check := func(r *Request) (object, *Response) {
		var flag object
		if json.Unmarshal(r.Body, &flag) != nil {
			return nil, refuse(http.StatusBadRequest, "Invalid JSON body")
		}
		key, _ := flag["key"].(string)
		variations, _ := flag["variations"].(object)
		fallback, _ := flag["default_variation"].(string)
		rules, listed := flag["rules"].([]any)
		if _, ok := flag["enabled"].(bool); !ok || !listed || !valid(key) || len(variations) == 0 {
			return nil, refuse(http.StatusBadRequest, "A flag needs key, enabled, default_variation, variations and rules")
		}
		if _, ok := variations[fallback]; !ok {
			return nil, refuse(http.StatusBadRequest, "default_variation is not one of the variations")
		}
		if flagType(variations) == "" {
			return nil, refuse(http.StatusBadRequest, "All variations must have values of the same type")
		}
		for _, one := range rules {
			rule, _ := one.(object)
			serve, _ := rule["serve_variation"].(string)
			if _, ok := variations[serve]; !ok {
				return nil, refuse(http.StatusBadRequest, "serve_variation is not one of the variations")
			}
			if rollout, ok := rule["rollout"].(object); ok {
				if n, ok := rollout["percentage"].(float64); !ok || n < 0 || n > 100 {
					return nil, refuse(http.StatusBadRequest, "percentage must be from 0 to 100")
				}
			}
		}
		for name := range variations {
			if !valid(name) {
				return nil, refuse(http.StatusBadRequest, "Invalid variation name")
			}
		}
		return flag, nil
	}
	list := func(r *Request, all []object) Response {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		from = min(from, len(all))
		end := min(from+cmp.Or(limit, 50), len(all))
		cursors := object{}
		if end < len(all) {
			cursors["after"] = strconv.Itoa(end)
		}
		return envelope(http.StatusOK, object{"result": append([]object{}, all[from:end]...), "result_info": object{"count": end - from, "cursors": cursors}})
	}
	const every, one = "/accounts/{account}/flagship/apps", "/accounts/{account}/flagship/apps/{app}"
	missing, noFlag := Refuse(http.StatusNotFound, 1001, "App not found"), Refuse(http.StatusNotFound, 1002, "Flag not found")
	// inApp handles a request about an app there is, and inFlag one about a flag.
	inApp := func(pattern string, h func(r *Request, a *application) Response) {
		s.Handle(pattern, func(r *Request) Response {
			if a := apps[r.PathValue("app")]; a != nil && r.PathValue("account") == AccountID {
				return h(r, a)
			}
			return missing
		})
	}
	inFlag := func(method, rest string, h func(r *Request, a *application, flag object) Response) {
		inApp(method+" "+one+"/flags/{flag}"+rest, func(r *Request, a *application) Response {
			if flag := a.flags[r.PathValue("flag")]; flag != nil {
				return h(r, a, flag)
			}
			return noFlag
		})
	}
	name := func(r *Request) (string, bool) {
		var in struct{ Name string }
		r.Decode(&in)
		return in.Name, valid(in.Name)
	}
	s.Handle("GET "+every, func(r *Request) Response {
		found := []object{}
		if r.PathValue("account") == AccountID {
			for _, id := range slices.Sorted(maps.Keys(apps)) {
				found = append(found, apps[id].fields)
			}
		}
		return Result(found)
	})
	s.Handle("POST "+every, func(r *Request) Response {
		called, ok := name(r)
		if !ok {
			return *refuse(http.StatusBadRequest, "Invalid app name")
		}
		id := s.ID()
		a := addApp(id[:8]+"-"+id[8:12]+"-7"+id[13:16]+"-9"+id[17:20]+"-"+id[20:], called, 0)
		return Result(a.fields)
	})
	inApp("PUT "+one, func(r *Request, a *application) Response {
		called, ok := name(r)
		if !ok {
			return *refuse(http.StatusBadRequest, "Invalid app name")
		}
		a.fields["name"], a.fields["updated_at"] = called, time.Now().UTC()
		return Result(a.fields)
	})
	inApp("DELETE "+one, func(r *Request, a *application) Response {
		// A Worker of the demo is bound to storefront.
		if r.PathValue("app") == FlagshipAppID {
			return Refuse(http.StatusConflict, 1003, "App is still referenced by a Worker")
		}
		delete(apps, r.PathValue("app"))
		return Result(object{"id": r.PathValue("app")})
	})
	inApp("GET "+one+"/flags", func(r *Request, a *application) Response {
		var all []object
		for _, key := range slices.Sorted(maps.Keys(a.flags)) {
			all = append(all, a.flags[key])
		}
		return list(r, all)
	})
	inApp("POST "+one+"/flags", func(r *Request, a *application) Response {
		flag, no := check(r)
		if no != nil {
			return *no
		}
		if a.flags[flag["key"].(string)] != nil {
			return Refuse(http.StatusConflict, 1004, "A flag with this key already exists")
		}
		return Result(put(a, "create", flag, someone, time.Now()))
	})
	inFlag("GET", "", func(_ *Request, _ *application, flag object) Response { return Result(flag) })
	inFlag("PUT", "", func(r *Request, a *application, _ object) Response {
		flag, no := check(r)
		if no != nil {
			return *no
		}
		return Result(put(a, "update", flag, someone, time.Now()))
	})
	inFlag("PATCH", "", func(r *Request, a *application, flag object) Response {
		var in object
		r.Decode(&in)
		return Result(put(a, "update", with(flag, in), someone, time.Now()))
	})
	inFlag("DELETE", "", func(r *Request, a *application, flag object) Response {
		delete(a.flags, r.PathValue("flag"))
		return Result(object{"key": r.PathValue("flag")})
	})
	inFlag("GET", "/changelog", func(r *Request, a *application, _ object) Response { return list(r, a.past[r.PathValue("flag")]) })
	inApp("POST "+one+"/evaluate", func(r *Request, a *application) Response {
		var in struct {
			Key     string `json:"flagKey"`
			Context object
		}
		r.Decode(&in)
		flag := a.flags[in.Key]
		if flag == nil {
			return noFlag
		}
		served, reason := evaluateFlag(flag, in.Context)
		data, _ := json.Marshal(object{"flagKey": in.Key, "value": flag["variations"].(object)[served], "variant": served, "reason": reason})
		return Raw("application/json", data)
	})
}

// flagType is what Cloudflare calls the type of all of the values, or empty when they differ.
func flagType(variations map[string]any) string {
	kind := ""
	for _, v := range variations {
		one := "json"
		switch v.(type) {
		case bool:
			one = "boolean"
		case string:
			one = "string"
		case float64:
			one = "number"
		}
		if kind != "" && kind != one {
			return ""
		}
		kind = one
	}
	return kind
}

// evaluateFlag is the variation a flag comes to in a context, and why.
func evaluateFlag(flag, context map[string]any) (served, reason string) {
	fallback := flag["default_variation"].(string)
	rules, _ := flag["rules"].([]any)
	switch {
	case flag["enabled"] != true:
		return fallback, "DISABLED"
	case len(rules) == 0:
		return fallback, "STATIC"
	}
	for _, one := range rules {
		rule := one.(map[string]any)
		conditions, _ := rule["conditions"].([]any)
		if !holdsAll(conditions, context) {
			continue
		}
		rollout, ok := rule["rollout"].(map[string]any)
		if !ok {
			return rule["serve_variation"].(string), "TARGETING_MATCH"
		}
		attribute, _ := rollout["attribute"].(string)
		value, ok := context[cmp.Or(attribute, "targetingKey")]
		if !ok {
			continue
		}
		h := fnv.New32a()
		fmt.Fprint(h, flag["key"], value)
		if float64(h.Sum32()%100) < rollout["percentage"].(float64) {
			return rule["serve_variation"].(string), "SPLIT"
		}
	}
	return fallback, "DEFAULT"
}

func holdsAll(conditions []any, context map[string]any) bool {
	return !slices.ContainsFunc(conditions, func(c any) bool { return !holds(c.(map[string]any), context) })
}

// holds reports whether the context fits a condition or a group of them.
func holds(c, context map[string]any) bool {
	if clauses, ok := c["clauses"].([]any); ok {
		if c["logical_operator"] == "OR" {
			return slices.ContainsFunc(clauses, func(c any) bool { return holds(c.(map[string]any), context) })
		}
		return holdsAll(clauses, context)
	}
	attribute, _ := c["attribute"].(string)
	got, ok := context[attribute]
	if !ok {
		return false
	}
	want := c["value"]
	among := func(list, v any) bool {
		all, _ := list.([]any)
		return slices.ContainsFunc(all, func(one any) bool { return reflect.DeepEqual(one, v) })
	}
	order := func() int {
		if a, ok := got.(float64); ok {
			b, _ := want.(float64)
			return cmp.Compare(a, b)
		}
		return strings.Compare(fmt.Sprint(got), fmt.Sprint(want))
	}
	a, b := fmt.Sprint(got), fmt.Sprint(want)
	switch c["operator"] {
	case "equals":
		return reflect.DeepEqual(got, want)
	case "not_equals":
		return !reflect.DeepEqual(got, want)
	case "in":
		return among(want, got)
	case "not_in":
		return !among(want, got)
	case "has":
		return among(got, want)
	case "not_has":
		return !among(got, want)
	case "contains":
		return strings.Contains(a, b)
	case "starts_with":
		return strings.HasPrefix(a, b)
	case "ends_with":
		return strings.HasSuffix(a, b)
	case "greater_than":
		return order() > 0
	case "greater_than_or_equals":
		return order() >= 0
	case "less_than":
		return order() < 0
	case "less_than_or_equals":
		return order() <= 0
	}
	return false
}
