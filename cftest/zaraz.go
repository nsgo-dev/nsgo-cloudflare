package cftest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func init() { services = append(services, zarazData) }

// zarazData answers Zaraz: the first zone loads its tools through it and publishes its changes by hand, the others have none.
func zarazData(s *Server) {
	type object = map[string]any
	list := func(ids ...string) []string { return ids }
	tool := func(name, component string, enabled bool, actions ...string) object {
		does := object{}
		for i, name := range actions {
			does[strconv.Itoa(i+1)] = object{"actionType": "event", "blockingTriggers": list(), "firingTriggers": list("Pageview"), "data": object{"name": name}}
		}
		return object{"name": name, "component": component, "type": "component", "enabled": enabled, "blockingTriggers": list(), "defaultFields": object{}, "permissions": list("access_client_kv", "server_network_requests"), "settings": object{}, "actions": does}
	}
	trigger := func(name, description, match string) object {
		return object{"name": name, "description": description, "excludeRules": list(), "loadRules": []object{{"id": "load", "match": match, "op": "EQUALS", "value": "true"}}}
	}
	settings := func(tools object) object {
		return object{"dataLayer": true, "debugKey": "demo-debug-key", "zarazVersion": 44, "settings": object{"autoInjectScript": true}, "consent": object{"enabled": false}, "tools": tools,
			"triggers": object{
				"Pageview": trigger("Pageview", "All pages loads", "{{ client.__zarazTrack }}"),
				"kLqA":     trigger("Order placed", "The thank-you page of the shop", "{{ client.order }}"),
				"xWbd":     trigger("Newsletter form", "", "{{ client.newsletter }}"),
			},
			"variables": object{
				"cRnc": object{"name": "currency", "type": "string", "value": "EUR"},
				"vSgm": object{"name": "segment", "type": "worker", "value": object{"escapedWorkerName": "visitor-segments", "workerTag": "8d2f6ab0c5d84c7e9e0b3f3a7a1c4e55"}},
			}}
	}
	analytics := tool("Google Analytics 4", "google-analytics_v4", true, "page_view", "purchase", "sign_up")
	now := settings(object{"hTgR": analytics, "mPxL": tool("Facebook Pixel", "facebook-pixel", true, "PageView", "Purchase"), "bNgA": tool("Bing Ads", "bing", false, "pageLoad"),
		"cSrv": object{"name": "Server events", "type": "custom-mc", "component": "", "worker": object{"escapedWorkerName": "server-events", "workerTag": "1f0e7c22f5bb4b0fa1f7c5a2a6f2b7d3", "mutableId": "3"}, "enabled": true, "blockingTriggers": list(), "defaultFields": object{}, "permissions": list(), "settings": object{}, "actions": object{"1": object{"actionType": "event"}}}})
	before := settings(object{"hTgR": analytics})

	type version struct {
		ID          int64     `json:"id"`
		Created     time.Time `json:"createdAt"`
		Updated     time.Time `json:"updatedAt"`
		Description string    `json:"description"`
		User        string    `json:"userId"`
		config      object
	}
	type zone struct {
		config, live object
		preview      bool
		history      []version
	}
	publish := func(z *zone, description string, at time.Time) {
		z.live = z.config
		z.history = slices.Insert(z.history, 0, version{ID: int64(4100 + len(z.history)), Created: at, Updated: at, Description: description, User: "7c5dae5552338874e5053f2534d2767a", config: z.live})
	}
	first := &zone{config: before, preview: true}
	for i, description := range []string{"Google Analytics 4", "Count sign-ups", "", "Currency for purchases", "Fire purchases once", "Newsletter form", "Pageview on every page", "", "Track the shop's orders", "Segment visitors"} {
		publish(first, description, demoTime.Add(time.Duration(i-40)*24*time.Hour))
	}
	first.config = now
	publish(first, "Facebook Pixel for the autumn sale", demoTime.Add(-6*24*time.Hour))
	publish(first, "Server events, Bing off", demoTime.Add(-2*24*time.Hour))
	zones := map[string]*zone{ZoneID: first}
	of := func(r *Request) *zone {
		id := r.PathValue("zone")
		if zones[id] == nil {
			zones[id] = &zone{config: object{"dataLayer": true, "debugKey": "demo-debug-key", "zarazVersion": 44, "settings": object{"autoInjectScript": true}, "tools": object{}, "triggers": object{}, "variables": object{}}}
			zones[id].live = zones[id].config
		}
		return zones[id]
	}
	// masked is a config without the values of its secrets.
	masked := func(config object) object {
		var c object
		data, _ := json.Marshal(config)
		_ = json.Unmarshal(data, &c)
		variables, _ := c["variables"].(object)
		for _, v := range variables {
			if v, _ := v.(object); v["type"] == "secret" {
				delete(v, "value")
			}
		}
		return c
	}
	no := func(message string) Response { return Refuse(http.StatusBadRequest, 10000, message) }

	s.Handle("GET /zones/{zone}/settings/zaraz/config", func(r *Request) Response { return Result(masked(of(r).config)) })
	s.Handle("PUT /zones/{zone}/settings/zaraz/config", func(r *Request) Response {
		var config object
		r.Decode(&config)
		for _, key := range []string{"dataLayer", "debugKey", "settings", "tools", "triggers", "variables", "zarazVersion"} {
			if config[key] == nil {
				return no("Invalid config: " + key + " is required")
			}
		}
		z := of(r)
		z.config = config
		if !z.preview {
			z.live = config
		}
		return Result(masked(config))
	})
	s.Handle("GET /zones/{zone}/settings/zaraz/workflow", func(r *Request) Response {
		if of(r).preview {
			return Result("preview")
		}
		return Result("realtime")
	})
	s.Handle("PUT /zones/{zone}/settings/zaraz/workflow", func(r *Request) Response {
		var workflow string
		r.Decode(&workflow)
		of(r).preview = workflow == "preview"
		return Result(workflow)
	})
	s.Handle("POST /zones/{zone}/settings/zaraz/publish", func(r *Request) Response {
		z, description := of(r), ""
		r.Decode(&description)
		if !z.preview {
			return no("Preview & Publish workflow is not enabled")
		}
		publish(z, description, time.Now())
		return Result("Config has been published successfully")
	})
	s.Handle("GET /zones/{zone}/settings/zaraz/history", func(r *Request) Response {
		q := r.URL.Query()
		skip, _ := strconv.Atoi(q.Get("offset"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 10
		}
		history := of(r).history
		history = history[min(max(skip, 0), len(history)):]
		return Result(history[:min(limit, len(history))])
	})
	s.Handle("PUT /zones/{zone}/settings/zaraz/history", func(r *Request) Response {
		var id int64
		r.Decode(&id)
		z := of(r)
		i := slices.IndexFunc(z.history, func(v version) bool { return v.ID == id })
		if i < 0 {
			return Refuse(http.StatusNotFound, 10000, "Config not found")
		}
		z.config = z.history[i].config
		return Result(masked(z.config))
	})
	// What it exports comes without the envelope.
	s.Handle("GET /zones/{zone}/settings/zaraz/export", func(r *Request) Response {
		data, err := json.Marshal(of(r).live)
		if err != nil {
			return no(err.Error())
		}
		return Raw("application/json", data)
	})
}
